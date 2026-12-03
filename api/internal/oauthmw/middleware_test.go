package oauthmw_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthmw"
	"mcp-relay/api/internal/oauthserver"
	"mcp-relay/api/internal/testutil"
)

type mwEnv struct {
	*testutil.Env
	server *httptest.Server
	engine *oauthserver.Service
}

func newMWEnv(t *testing.T) *mwEnv {
	t.Helper()
	base := testutil.New(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine, err := oauthserver.New(base.DB, base.Config, log)
	if err != nil {
		t.Fatal(err)
	}
	mw := oauthmw.New(base.DB, base.Config, base.App.Auth, engine, log)
	r := chi.NewRouter()
	r.Use(base.App.Session.Middleware)
	r.With(mw.RequireProfileToken("profileId")).Post("/api/profiles/{profileId}/mcp",
		func(w http.ResponseWriter, r *http.Request) {
			user := auth.UserFrom(r.Context())
			oauthCtx := oauthmw.From(r.Context())
			payload := map[string]any{}
			if user != nil {
				payload["user_id"] = user.ID
				payload["name"] = user.Name
			}
			if oauthCtx != nil {
				payload["client_id"] = oauthCtx.ClientID
				payload["scope"] = oauthCtx.Scope
				payload["profile_id"] = oauthCtx.ProfileID
				payload["token_type"] = oauthCtx.TokenType
				payload["ownership_verified"] = oauthCtx.ProfileOwnershipVerified
			}
			httpx.JSON(w, http.StatusOK, payload)
		})
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	return &mwEnv{Env: base, server: server, engine: engine}
}

func (e *mwEnv) do(t *testing.T, path string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.server.URL+path, bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func (e *mwEnv) issueToken(t *testing.T, userID, resource string) (clientID, accessToken string) {
	t.Helper()
	ctx := t.Context()
	var err error
	clientID, err = e.engine.GenerateKey(oauthserver.PrefixClientID)
	if err != nil {
		t.Fatal(err)
	}
	clientSecret, err := e.engine.GenerateKey(oauthserver.PrefixClientSecret)
	if err != nil {
		t.Fatal(err)
	}
	prepped, err := e.engine.PrepKeyForStorage(clientSecret, oauthserver.PrefixClientSecret)
	if err != nil {
		t.Fatal(err)
	}
	secrets, _ := json.Marshal([]oauthserver.StoredSecret{*prepped})
	meta, _ := json.Marshal(map[string]any{
		"client_name":   "Test Client",
		"redirect_uris": []string{"http://localhost/cb"},
		"grant_types":   []string{"authorization_code", "refresh_token"},
	})
	var internalID string
	err = e.DB.QueryRow(ctx, `
		INSERT INTO oauth_clients (client_id, meta, secrets) VALUES ($1, $2::jsonb, $3::jsonb)
		RETURNING id`, clientID, string(meta), string(secrets)).Scan(&internalID)
	if err != nil {
		t.Fatalf("insert client: %v", err)
	}
	if err := e.engine.UpsertAuthorization(ctx, userID, internalID, resource, ""); err != nil {
		t.Fatalf("upsert authorization: %v", err)
	}
	accessToken, err = e.engine.GenerateKey(oauthserver.PrefixAccessToken)
	if err != nil {
		t.Fatal(err)
	}
	refreshToken, err := e.engine.GenerateKey(oauthserver.PrefixRefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := e.engine.SaveToken(ctx,
		&oauthserver.Client{ID: clientID, InternalID: internalID, Grants: []string{"authorization_code", "refresh_token"}},
		&oauthserver.User{ID: userID},
		oauthserver.SaveTokenInput{
			AccessToken:           accessToken,
			RefreshToken:          refreshToken,
			UserID:                userID,
			ClientInternalID:      internalID,
			AccessTokenExpiresAt:  now.Add(time.Hour),
			RefreshTokenExpiresAt: now.Add(7 * 24 * time.Hour),
		}); err != nil {
		t.Fatalf("save token: %v", err)
	}
	return clientID, accessToken
}

func seedProfile(t *testing.T, e *mwEnv, userID, name string) string {
	t.Helper()
	var id string
	if err := e.DB.QueryRow(t.Context(),
		`INSERT INTO profiles (name, user_id) VALUES ($1, $2) RETURNING id`, name, userID).Scan(&id); err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	return id
}

func TestRequireProfileTokenChallenge(t *testing.T) {
	e := newMWEnv(t)
	userID := e.SeedUser("11111111-1111-1111-1111-111111111111", "alice@example.com", "alice", "Alice")
	profileID := seedProfile(t, e, userID, "My Profile")

	resp, body := e.do(t, "/api/profiles/"+profileID+"/mcp", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	wantChallenge := `Bearer realm="MCP Relay", resource="` + e.Config.CORSOrigin + `/api/profiles/` + profileID +
		`/mcp", resource_metadata="` + e.Config.CORSOrigin + `/api/profiles/` + profileID +
		`/.well-known/oauth-protected-resource"`
	if got := resp.Header.Get("WWW-Authenticate"); got != wantChallenge {
		t.Fatalf("WWW-Authenticate = %q\nwant %q", got, wantChallenge)
	}
	payload := map[string]any{}
	_ = json.Unmarshal(body, &payload)
	if payload["error"] != "authorization_required" {
		t.Fatalf("body = %s", body)
	}
	if payload["resource"] != e.Config.CORSOrigin+"/api/profiles/"+profileID+"/mcp" {
		t.Fatalf("resource = %v", payload["resource"])
	}
	if !strings.Contains(string(body), "OAuth token required for profile MCP access") {
		t.Fatalf("body = %s", body)
	}
}

func TestRequireProfileTokenValidAndInvalid(t *testing.T) {
	e := newMWEnv(t)
	userID := e.SeedUser("22222222-2222-2222-2222-222222222222", "alice@example.com", "alice", "Alice")
	profileID := seedProfile(t, e, userID, "My Profile")
	resource := e.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"
	clientID, accessToken := e.issueToken(t, userID, resource)

	resp, body := e.do(t, "/api/profiles/"+profileID+"/mcp",
		map[string]string{"Authorization": "Bearer " + accessToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	payload := map[string]any{}
	_ = json.Unmarshal(body, &payload)
	if payload["user_id"] != userID || payload["client_id"] != clientID {
		t.Fatalf("context = %s", body)
	}
	if payload["token_type"] != "oauth_access_token" || payload["ownership_verified"] != true {
		t.Fatalf("context = %s", body)
	}
	if payload["name"] != "alice" {
		t.Fatalf("name fallback = %v", payload["name"])
	}

	// Unknown-but-well-formed token.
	unknown, _ := e.engine.GenerateKey(oauthserver.PrefixAccessToken)
	resp, body = e.do(t, "/api/profiles/"+profileID+"/mcp",
		map[string]string{"Authorization": "Bearer " + unknown})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown token status = %d body=%s", resp.StatusCode, body)
	}
	if resp.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("unexpected challenge: %q", resp.Header.Get("WWW-Authenticate"))
	}
	if !strings.Contains(string(body), `"invalid_token"`) {
		t.Fatalf("body = %s", body)
	}

	// Malformed token (deviation: 401 instead of 500).
	resp, body = e.do(t, "/api/profiles/"+profileID+"/mcp",
		map[string]string{"Authorization": "Bearer mcprelay_at_bogus"})
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), `"invalid_token"`) {
		t.Fatalf("malformed token = %d %s", resp.StatusCode, body)
	}
}

func TestRequireProfileTokenResourceAndOwnership(t *testing.T) {
	e := newMWEnv(t)
	ownerID := e.SeedUser("33333333-3333-3333-3333-333333333333", "owner@example.com", "owner", "Owner")
	otherID := e.SeedUser("44444444-4444-4444-4444-444444444444", "other@example.com", "other", "Other")
	profileID := seedProfile(t, e, ownerID, "Owned")
	_, ownerToken := e.issueToken(t, ownerID, e.Config.CORSOrigin+"/api/profiles/"+profileID+"/mcp")

	// Token bound to a different resource → 403 with a challenge.
	otherProfile := seedProfile(t, e, ownerID, "Other")
	_, wrongResourceToken := e.issueToken(t, ownerID, e.Config.CORSOrigin+"/api/profiles/"+otherProfile+"/mcp")
	resp, body := e.do(t, "/api/profiles/"+profileID+"/mcp",
		map[string]string{"Authorization": "Bearer " + wrongResourceToken})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("resource mismatch = %d %s", resp.StatusCode, body)
	}
	challenge := resp.Header.Get("WWW-Authenticate")
	if !strings.Contains(challenge, `error="insufficient_scope"`) ||
		!strings.Contains(challenge, "Token not valid for this profile resource") {
		t.Fatalf("challenge = %q", challenge)
	}
	if !strings.Contains(string(body), `"insufficient_scope"`) {
		t.Fatalf("body = %s", body)
	}

	// A token issued to a user who does not own the profile → 403.
	_, otherToken := e.issueToken(t, otherID, e.Config.CORSOrigin+"/api/profiles/"+profileID+"/mcp")
	resp, body = e.do(t, "/api/profiles/"+profileID+"/mcp",
		map[string]string{"Authorization": "Bearer " + otherToken})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("ownership = %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "Access denied: profile ownership required") {
		t.Fatalf("body = %s", body)
	}
	if resp.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("unexpected challenge on ownership failure")
	}

	// Missing profile → 404.
	missing := "99999999-9999-9999-9999-999999999999"
	_, missingToken := e.issueToken(t, ownerID, e.Config.CORSOrigin+"/api/profiles/"+missing+"/mcp")
	resp, body = e.do(t, "/api/profiles/"+missing+"/mcp",
		map[string]string{"Authorization": "Bearer " + missingToken})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing profile = %d %s", resp.StatusCode, body)
	}

	// Invalid profile id format → 400 before any DB lookup.
	resp, body = e.do(t, "/api/profiles/short/mcp",
		map[string]string{"Authorization": "Bearer " + ownerToken})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "Valid profile ID required") {
		t.Fatalf("bad profile id = %d %s", resp.StatusCode, body)
	}
}

func TestRequireProfileTokenExpiryAndRevocation(t *testing.T) {
	e := newMWEnv(t)
	userID := e.SeedUser("55555555-5555-5555-5555-555555555555", "alice@example.com", "alice", "Alice")
	profileID := seedProfile(t, e, userID, "My Profile")
	resource := e.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"
	_, accessToken := e.issueToken(t, userID, resource)

	// Expired access tokens are still accepted (documented Node.js quirk).
	if _, err := e.DB.Exec(t.Context(),
		`UPDATE oauth_tokens SET access_token_expires_at = NOW() - INTERVAL '1 hour' WHERE access_token = $1`,
		accessToken); err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(t, "/api/profiles/"+profileID+"/mcp",
		map[string]string{"Authorization": "Bearer " + accessToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expired token = %d %s", resp.StatusCode, body)
	}

	// Revoking the row invalidates the token.
	if _, err := e.DB.Exec(t.Context(),
		`UPDATE oauth_tokens SET revoked_at = NOW() WHERE access_token = $1`, accessToken); err != nil {
		t.Fatal(err)
	}
	resp, body = e.do(t, "/api/profiles/"+profileID+"/mcp",
		map[string]string{"Authorization": "Bearer " + accessToken})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token = %d %s", resp.StatusCode, body)
	}
}

func TestRequireProfileTokenFallback(t *testing.T) {
	e := newMWEnv(t)
	userID := e.SeedUser("66666666-6666-6666-6666-666666666666", "alice@example.com", "alice", "Alice")
	profileID := seedProfile(t, e, userID, "My Profile")

	// API keys are rejected (no mcpr_ key exists) via the fallback path.
	resp, body := e.do(t, "/api/profiles/"+profileID+"/mcp",
		map[string]string{"Authorization": "Bearer mcpr_not-a-key"})
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "Invalid or expired API key") {
		t.Fatalf("api key fallback = %d %s", resp.StatusCode, body)
	}
	if resp.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("unexpected challenge on fallback")
	}

	// A non-Bearer Authorization header falls back to session authentication.
	e.LoginAs(userID)
	resp, body = e.do(t, "/api/profiles/"+profileID+"/mcp",
		map[string]string{"Authorization": "Basic dXNlcjpwYXNz"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session fallback = %d %s", resp.StatusCode, body)
	}
	payload := map[string]any{}
	_ = json.Unmarshal(body, &payload)
	if payload["user_id"] != userID {
		t.Fatalf("session fallback user = %s", body)
	}
}
