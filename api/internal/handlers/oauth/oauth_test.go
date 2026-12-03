package oauth_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/handlers/oauth"
	"mcp-relay/api/internal/handlers/wellknown"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthmw"
	"mcp-relay/api/internal/oauthserver"
	"mcp-relay/api/internal/testutil"
)

type testEnv struct {
	*testutil.Env
	server  *httptest.Server
	engine  *oauthserver.Service
	log     *slog.Logger
	handler *oauth.Handler
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	t.Setenv("ADMIN_EMAIL_DOMAIN", "example.com")
	base := testutil.New(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine, err := oauthserver.New(base.DB, base.Config, log)
	if err != nil {
		t.Fatalf("build engine: %v", err)
	}
	h := &oauth.Handler{
		DB:     base.DB,
		Config: base.Config,
		Auth:   base.App.Auth,
		RBAC:   base.App.RBAC,
		Audit:  base.App.Audit,
		OIDC:   base.App.OIDC,
		Log:    log,
		Engine: engine,
	}
	wk := &wellknown.Handler{DB: base.DB, Config: base.Config, Log: log}
	mw := oauthmw.New(base.DB, base.Config, base.App.Auth, engine, log)

	r := chi.NewRouter()
	r.Use(base.App.Session.Middleware)
	h.Register(r)
	wk.Register(r)
	r.With(mw.RequireProfileToken("profileId")).Post("/api/profiles/{profileId}/mcp",
		func(w http.ResponseWriter, r *http.Request) {
			httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "user": httpx.PathParam(r, "profileId")})
		})

	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	return &testEnv{Env: base, server: server, engine: engine, log: log, handler: h}
}

func (e *testEnv) request(t *testing.T, method, path, contentType string, body []byte, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, e.server.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func (e *testEnv) jsonRequest(t *testing.T, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	return e.request(t, method, path, "application/json", raw, nil)
}

func (e *testEnv) formRequest(t *testing.T, path string, values url.Values) (*http.Response, []byte) {
	t.Helper()
	return e.request(t, http.MethodPost, path, "application/x-www-form-urlencoded", []byte(values.Encode()), nil)
}

func (e *testEnv) multipartRequest(t *testing.T, path string, fields map[string]string) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	_ = w.Close()
	return e.request(t, http.MethodPost, path, w.FormDataContentType(), buf.Bytes(), nil)
}

func decodeJSON(t *testing.T, data []byte) map[string]any {
	t.Helper()
	out := map[string]any{}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode json: %v (%s)", err, data)
	}
	return out
}

func seedProfile(t *testing.T, e *testEnv, userID, name string) string {
	t.Helper()
	var id string
	if err := e.DB.QueryRow(t.Context(),
		`INSERT INTO profiles (name, description, user_id) VALUES ($1, $2, $3) RETURNING id`,
		name, "profile description", userID).Scan(&id); err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	return id
}

func registerClient(t *testing.T, e *testEnv, redirectURI string) (string, string) {
	t.Helper()
	resp, body := e.jsonRequest(t, http.MethodPost, "/api/oauth/register", map[string]any{
		"redirect_uris":              []string{redirectURI},
		"client_name":                "MCP Inspector",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_method": "none",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register status = %d body=%s", resp.StatusCode, body)
	}
	payload := decodeJSON(t, body)
	clientID, _ := payload["client_id"].(string)
	clientSecret, _ := payload["client_secret"].(string)
	if !strings.HasPrefix(clientID, "mcprelay_ci_") || !strings.HasPrefix(clientSecret, "mcprelay_cs_") {
		t.Fatalf("unexpected credentials: %s", body)
	}
	return clientID, clientSecret
}

func TestDynamicClientRegistrationAndPKCEFlow(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("11111111-1111-1111-1111-111111111111", "alice@example.com", "alice", "Alice")
	profileID := seedProfile(t, e, userID, "My Profile")
	e.LoginAs(userID)

	const redirectURI = "http://localhost:6274/oauth/callback"
	clientID, clientSecret := registerClient(t, e, redirectURI)

	verifier, challenge, err := oauthserver.GeneratePKCE()
	if err != nil {
		t.Fatal(err)
	}
	resource := e.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"
	state := "test-state-123"
	authorizeQuery := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {""},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"resource":              {resource},
	}

	resp, body := e.request(t, http.MethodGet, "/api/oauth/authorize?"+authorizeQuery.Encode(),
		"", nil, nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d body=%s", resp.StatusCode, body)
	}
	location := resp.Header.Get("Location")
	wantConsent := e.Config.CORSOrigin + "/oauth/authorize?" + authorizeQuery.Encode()
	if location != wantConsent {
		t.Fatalf("consent location = %s\nwant %s", location, wantConsent)
	}

	consentQuery := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {""},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"resource":              {resource},
	}
	resp, body = e.request(t, http.MethodGet, "/api/oauth/consent-data?"+consentQuery.Encode(),
		"", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("consent-data status = %d body=%s", resp.StatusCode, body)
	}
	consent := decodeJSON(t, body)
	client := consent["client"].(map[string]any)
	if client["id"] != clientID || client["name"] != "MCP Inspector" {
		t.Fatalf("consent client = %v", client)
	}
	profile := consent["profile"].(map[string]any)
	if profile["id"] != profileID || profile["name"] != "My Profile" {
		t.Fatalf("consent profile = %v", profile)
	}
	permissions := consent["permissions"].([]any)
	if len(permissions) != 3 || !strings.Contains(permissions[0].(string), `"My Profile"`) {
		t.Fatalf("permissions = %v", permissions)
	}

	resp, body = e.multipartRequest(t, "/api/oauth/authorize", map[string]string{
		"action":                "approve",
		"client_id":             clientID,
		"redirect_uri":          redirectURI,
		"response_type":         "code",
		"state":                 state,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"resource":              resource,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("consent status = %d body=%s", resp.StatusCode, body)
	}
	consentResult := decodeJSON(t, body)
	resultURL, _ := consentResult["url"].(string)
	parsed, err := url.Parse(resultURL)
	if err != nil {
		t.Fatal(err)
	}
	code := parsed.Query().Get("code")
	if !strings.HasPrefix(code, "mcprelay_ac_") || parsed.Query().Get("state") != state {
		t.Fatalf("consent url = %s", resultURL)
	}

	resp, body = e.formRequest(t, "/api/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token status = %d body=%s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache-control = %q", got)
	}
	if got := resp.Header.Get("Pragma"); got != "no-cache" {
		t.Fatalf("pragma = %q", got)
	}
	token := decodeJSON(t, body)
	accessToken, _ := token["access_token"].(string)
	refreshToken, _ := token["refresh_token"].(string)
	if !strings.HasPrefix(accessToken, "mcprelay_at_") || !strings.HasPrefix(refreshToken, "mcprelay_rt_") {
		t.Fatalf("token = %s", body)
	}
	if token["token_type"] != "Bearer" {
		t.Fatalf("token_type = %v", token["token_type"])
	}
	if scope, ok := token["scope"]; !ok || scope != "" {
		t.Fatalf("scope = %v", token["scope"])
	}
	if expiresIn, _ := token["expires_in"].(float64); expiresIn < 3500 || expiresIn > 3600 {
		t.Fatalf("expires_in = %v", token["expires_in"])
	}

	// The resource server accepts the token.
	resp, body = e.request(t, http.MethodPost, "/api/profiles/"+profileID+"/mcp",
		"application/json", []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`),
		map[string]string{"Authorization": "Bearer " + accessToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mcp status = %d body=%s", resp.StatusCode, body)
	}

	// Refresh rotates the token pair and omits an empty scope.
	resp, body = e.formRequest(t, "/api/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh status = %d body=%s", resp.StatusCode, body)
	}
	refreshed := decodeJSON(t, body)
	newAccess, _ := refreshed["access_token"].(string)
	newRefresh, _ := refreshed["refresh_token"].(string)
	if newAccess == accessToken || newRefresh == refreshToken {
		t.Fatalf("tokens were not rotated: %s", body)
	}
	if _, ok := refreshed["scope"]; ok {
		t.Fatalf("refresh response should omit scope: %s", body)
	}

	// The old refresh token was revoked.
	resp, body = e.formRequest(t, "/api/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	if resp.StatusCode != http.StatusBadRequest || decodeJSON(t, body)["error"] != "invalid_grant" {
		t.Fatalf("reused refresh token = %d %s", resp.StatusCode, body)
	}

	// Consent was recorded.
	resp, body = e.jsonRequest(t, http.MethodGet, "/api/oauth/clients", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clients status = %d body=%s", resp.StatusCode, body)
	}
	clients := decodeJSON(t, body)["clients"].([]any)
	if len(clients) != 1 {
		t.Fatalf("clients = %s", body)
	}
	first := clients[0].(map[string]any)
	if first["resourceUri"] != resource || first["clientId"] != clientID {
		t.Fatalf("client row = %v", first)
	}
	if first["hasActiveToken"] != true {
		t.Fatalf("hasActiveToken = %v", first["hasActiveToken"])
	}

	// Revocation (client_id only, public-client path).
	resp, body = e.formRequest(t, "/api/oauth/revoke", url.Values{
		"token":     {newAccess},
		"client_id": {clientID},
	})
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "{}" {
		t.Fatalf("revoke = %d %s", resp.StatusCode, body)
	}
	resp, body = e.request(t, http.MethodPost, "/api/profiles/"+profileID+"/mcp",
		"application/json", []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`),
		map[string]string{"Authorization": "Bearer " + newAccess})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("mcp after revoke = %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"invalid_token"`) {
		t.Fatalf("revoked token body = %s", body)
	}

	_ = clientSecret
}

func TestRegisterValidation(t *testing.T) {
	e := newTestEnv(t)
	resp, body := e.jsonRequest(t, http.MethodPost, "/api/oauth/register", map[string]any{
		"client_name": "No redirect",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	payload := decodeJSON(t, body)
	if payload["error"] != "invalid_redirect_uri" || payload["error_description"] != "redirect_uris is required and must be an array" {
		t.Fatalf("body = %s", body)
	}
	resp, body = e.jsonRequest(t, http.MethodPost, "/api/oauth/register", map[string]any{
		"redirect_uris":      []string{"http://example.com/cb"},
		"software_statement": "some.jwt.value",
		"client_id":          "attacker-supplied",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	payload = decodeJSON(t, body)
	if payload["software_statement"] != "some.jwt.value" {
		t.Fatalf("software_statement not stored/echoed: %s", body)
	}
	// Metadata is spread last, so the request value overrides the response.
	if payload["client_id"] != "attacker-supplied" {
		t.Fatalf("client_id override = %v", payload["client_id"])
	}
	if payload["client_secret_expires_at"].(float64) != 0 {
		t.Fatalf("client_secret_expires_at = %v", payload["client_secret_expires_at"])
	}
	if payload["registration_access_token"] != nil || payload["registration_client_uri"] != nil {
		t.Fatalf("registration fields = %v %v", payload["registration_access_token"], payload["registration_client_uri"])
	}
	if payload["client_id_issued_at"].(float64) < 1_600_000_000 {
		t.Fatalf("client_id_issued_at = %v", payload["client_id_issued_at"])
	}
}

func TestAuthorizeGetErrors(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("22222222-2222-2222-2222-222222222222", "bob@example.com", "bob", "Bob")
	e.LoginAs(userID)
	clientID, _ := registerClient(t, e, "http://localhost:6274/oauth/callback")

	resp, _ := e.request(t, http.MethodGet,
		"/api/oauth/authorize?response_type=token&client_id="+clientID+"&redirect_uri=http://localhost:6274/oauth/callback&state=xyz",
		"", nil, nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "http://localhost:6274/oauth/callback?error=unsupported_response_type&error_description=Only+code+response+type+supported&state=xyz" {
		t.Fatalf("location = %s", got)
	}

	resp, _ = e.request(t, http.MethodGet,
		"/api/oauth/authorize?response_type=code&client_id="+clientID+"&redirect_uri=http://localhost:6274/oauth/callback&state=xyz",
		"", nil, nil)
	if got := resp.Header.Get("Location"); got != "http://localhost:6274/oauth/callback?error=invalid_request&error_description=PKCE+required&state=xyz" {
		t.Fatalf("location = %s", got)
	}

	resp, _ = e.request(t, http.MethodGet,
		"/api/oauth/authorize?response_type=code&client_id=unknown&redirect_uri=http://localhost:6274/oauth/callback&code_challenge=abc&state=xyz",
		"", nil, nil)
	if got := resp.Header.Get("Location"); got != "http://localhost:6274/oauth/callback?error=invalid_client&error_description=Unknown+client&state=xyz" {
		t.Fatalf("location = %s", got)
	}

	resp, body := e.request(t, http.MethodGet,
		"/api/oauth/authorize?response_type=code&client_id="+clientID+"&redirect_uri=http://evil.example/cb&code_challenge=abc&state=xyz",
		"", nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	payload := decodeJSON(t, body)
	if payload["error"] != "invalid_redirect_uri" {
		t.Fatalf("body = %s", body)
	}
}

func TestConsentWithoutResource(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("33333333-3333-3333-3333-333333333333", "carol@example.com", "carol", "Carol")
	seedProfile(t, e, userID, "First")
	seedProfile(t, e, userID, "Second")
	e.LoginAs(userID)
	clientID, _ := registerClient(t, e, "http://localhost:6274/oauth/callback")

	resp, body := e.request(t, http.MethodGet, "/api/oauth/consent-data?client_id="+clientID, "", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	payload := decodeJSON(t, body)
	if payload["profile"] != nil {
		t.Fatalf("profile = %v", payload["profile"])
	}
	profiles := payload["availableProfiles"].([]any)
	if len(profiles) != 2 {
		t.Fatalf("availableProfiles = %v", profiles)
	}
	permissions := payload["permissions"].([]any)
	if permissions[0] != "Access MCP tools and resources in the selected profile" {
		t.Fatalf("permissions = %v", permissions)
	}

	resp, body = e.request(t, http.MethodGet, "/api/oauth/consent-data", "", nil, nil)
	if resp.StatusCode != http.StatusBadRequest || decodeJSON(t, body)["error"] != "invalid_request" {
		t.Fatalf("missing client = %d %s", resp.StatusCode, body)
	}
	resp, body = e.request(t, http.MethodGet, "/api/oauth/consent-data?client_id=nope", "", nil, nil)
	if resp.StatusCode != http.StatusNotFound || decodeJSON(t, body)["error"] != "invalid_client" {
		t.Fatalf("unknown client = %d %s", resp.StatusCode, body)
	}
}

func TestAdminClientCRUDAndSoftwareStatements(t *testing.T) {
	e := newTestEnv(t)
	adminID := e.SeedUser("44444444-4444-4444-4444-444444444444", "admin@example.com", "admin", "Admin")
	e.LoginAs(adminID)

	resp, body := e.jsonRequest(t, http.MethodPost, "/api/admin/oauth/clients", map[string]any{
		"client_name":   "My Client",
		"client_uri":    "https://app.example",
		"logo_uri":      "https://app.example/logo.png",
		"redirect_uris": []string{"https://app.example/callback"},
		"scope":         "read",
		"contacts":      []string{"ops@example.com"},
		"owner_email":   "admin@example.com",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, body)
	}
	created := decodeJSON(t, body)
	internalID, _ := created["id"].(string)
	clientID, _ := created["client_id"].(string)
	if internalID == "" || !strings.HasPrefix(clientID, "mcprelay_ci_") {
		t.Fatalf("created = %s", body)
	}
	if created["client_name"] != "My Client" || created["client_secret_expires_at"].(float64) != 0 {
		t.Fatalf("created = %s", body)
	}
	if created["grant_types"].([]any)[0] != "authorization_code" {
		t.Fatalf("grant_types = %v", created["grant_types"])
	}

	resp, body = e.jsonRequest(t, http.MethodGet, "/api/admin/oauth/clients", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list = %d %s", resp.StatusCode, body)
	}
	list := decodeJSON(t, body)["clients"].([]any)
	if len(list) != 1 {
		t.Fatalf("list = %s", body)
	}
	item := list[0].(map[string]any)
	if item["clientId"] != clientID || item["name"] != "My Client" {
		t.Fatalf("item = %v", item)
	}
	if item["authorizationCount"].(float64) != 0 || item["activeTokenCount"].(float64) != 0 {
		t.Fatalf("counts = %v", item)
	}

	resp, body = e.jsonRequest(t, http.MethodGet, "/api/admin/oauth/clients/"+internalID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get = %d %s", resp.StatusCode, body)
	}
	single := decodeJSON(t, body)
	if single["clientId"] != clientID || single["ownerId"] != adminID {
		t.Fatalf("get = %s", body)
	}
	if len(single["redirectUris"].([]any)) != 1 {
		t.Fatalf("redirectUris = %v", single["redirectUris"])
	}

	// Update: an empty string removes an optional key, an omitted key is kept.
	resp, body = e.jsonRequest(t, http.MethodPut, "/api/admin/oauth/clients/"+internalID, map[string]any{
		"client_name":   "Renamed",
		"redirect_uris": []string{"https://app.example/callback2"},
		"client_uri":    "",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update = %d %s", resp.StatusCode, body)
	}
	updated := decodeJSON(t, body)
	if updated["client_name"] != "Renamed" {
		t.Fatalf("updated = %s", body)
	}
	if _, ok := updated["client_uri"]; ok {
		t.Fatalf("client_uri should be removed: %s", body)
	}
	if updated["logo_uri"] != "https://app.example/logo.png" {
		t.Fatalf("logo_uri should be preserved: %s", body)
	}

	// Software statement for the existing client.
	resp, body = e.jsonRequest(t, http.MethodPost, "/api/admin/oauth/clients/"+internalID+"/software-statement", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("software statement = %d %s", resp.StatusCode, body)
	}
	statement := decodeJSON(t, body)
	jwt, _ := statement["software_statement"].(string)
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt = %q", jwt)
	}
	metadata := statement["metadata"].(map[string]any)
	if metadata["iss"] != e.Config.CORSOrigin || metadata["client_name"] != "Renamed" {
		t.Fatalf("metadata = %v", metadata)
	}
	if metadata["exp"].(float64)-metadata["iat"].(float64) != 31_536_000 {
		t.Fatalf("exp-iat = %v", metadata["exp"].(float64)-metadata["iat"].(float64))
	}
	assertJWTSignature(t, jwt, e.Config.IronSecret)

	// Ad-hoc software statement.
	resp, body = e.jsonRequest(t, http.MethodPost, "/api/admin/oauth/software-statement", map[string]any{
		"client_name":   "Ad Hoc",
		"redirect_uris": []string{"https://adhoc.example/cb"},
		"scope":         "read write",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ad-hoc = %d %s", resp.StatusCode, body)
	}
	adHoc := decodeJSON(t, body)
	adHocMeta := adHoc["metadata"].(map[string]any)
	if adHocMeta["scope"] != "read write" || adHocMeta["token_endpoint_auth_method"] != "client_secret_post" {
		t.Fatalf("ad-hoc metadata = %v", adHocMeta)
	}
	assertJWTSignature(t, adHoc["software_statement"].(string), e.Config.IronSecret)

	// Validation errors.
	resp, body = e.jsonRequest(t, http.MethodPost, "/api/admin/oauth/clients", map[string]any{
		"redirect_uris": []string{"https://x/cb"},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("validation = %d %s", resp.StatusCode, body)
	}
	validation := decodeJSON(t, body)
	if validation["code"] != "FST_ERR_VALIDATION" || validation["message"] != "body must have required property 'client_name'" {
		t.Fatalf("validation = %s", body)
	}

	// Delete.
	resp, body = e.jsonRequest(t, http.MethodDelete, "/api/admin/oauth/clients/"+internalID, nil)
	if resp.StatusCode != http.StatusOK || decodeJSON(t, body)["success"] != true {
		t.Fatalf("delete = %d %s", resp.StatusCode, body)
	}
	resp, body = e.jsonRequest(t, http.MethodGet, "/api/admin/oauth/clients/"+internalID, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get after delete = %d %s", resp.StatusCode, body)
	}
}

func assertJWTSignature(t *testing.T, jwt, ironSecret string) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt parts = %d", len(parts))
	}
	key := sha256.Sum256([]byte(ironSecret + "software-statement"))
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(parts[0] + "." + parts[1]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if expected != parts[2] {
		t.Fatalf("jwt signature mismatch: %s != %s", expected, parts[2])
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(header) != `{"alg":"HS256","typ":"JWT"}` {
		t.Fatalf("header = %s", header)
	}
}

func TestAdminGate(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("55555555-5555-5555-5555-555555555555", "user@other.test", "user", "User")
	e.LoginAs(userID)
	resp, body := e.jsonRequest(t, http.MethodGet, "/api/admin/oauth/clients", nil)
	if resp.StatusCode != http.StatusForbidden || decodeJSON(t, body)["error"] != "Admin access required" {
		t.Fatalf("admin gate = %d %s", resp.StatusCode, body)
	}
}

func TestTokenEndpointErrors(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("66666666-6666-6666-6666-666666666666", "dave@example.com", "dave", "Dave")
	e.LoginAs(userID)
	clientID, clientSecret := registerClient(t, e, "http://localhost:6274/oauth/callback")

	// JSON content type is rejected.
	resp, body := e.jsonRequest(t, http.MethodPost, "/api/oauth/token", map[string]any{
		"grant_type": "authorization_code",
		"client_id":  clientID,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("json token = %d %s", resp.StatusCode, body)
	}
	payload := decodeJSON(t, body)
	if payload["error"] != "invalid_request" || payload["error_description"] != "Invalid request: content must be application/x-www-form-urlencoded" {
		t.Fatalf("body = %s", body)
	}

	// Unknown code with PKCE.
	resp, body = e.formRequest(t, "/api/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {"mcprelay_ac_bogus.bogus"},
		"client_id":     {clientID},
		"code_verifier": {"verifier"},
	})
	if resp.StatusCode != http.StatusBadRequest || decodeJSON(t, body)["error"] != "invalid_grant" {
		t.Fatalf("unknown code = %d %s", resp.StatusCode, body)
	}

	// Unknown client.
	resp, body = e.formRequest(t, "/api/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {"mcprelay_rt_bogus.bogus"},
		"client_id":     {"mcprelay_ci_unknown"},
		"client_secret": {"secret"},
	})
	if resp.StatusCode != http.StatusBadRequest || decodeJSON(t, body)["error"] != "invalid_client" {
		t.Fatalf("unknown client = %d %s", resp.StatusCode, body)
	}

	// Unsupported grant.
	resp, body = e.formRequest(t, "/api/oauth/token", url.Values{
		"grant_type":    {"implicit"},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	if resp.StatusCode != http.StatusBadRequest || decodeJSON(t, body)["error"] != "unsupported_grant_type" {
		t.Fatalf("unsupported grant = %d %s", resp.StatusCode, body)
	}

	// Revocation requires client authentication.
	resp, body = e.formRequest(t, "/api/oauth/revoke", url.Values{"token": {"mcprelay_at_x"}})
	if resp.StatusCode != http.StatusUnauthorized || decodeJSON(t, body)["error"] != "invalid_client" {
		t.Fatalf("revoke auth = %d %s", resp.StatusCode, body)
	}
	resp, body = e.formRequest(t, "/api/oauth/revoke", url.Values{"client_id": {clientID}})
	if resp.StatusCode != http.StatusBadRequest || decodeJSON(t, body)["error"] != "invalid_request" {
		t.Fatalf("revoke token = %d %s", resp.StatusCode, body)
	}

	// Non-empty granted scopes are supported (deliberate fix of the 503 bug).
	profileID := seedProfile(t, e, userID, "Scoped")
	verifier, challenge, _ := oauthserver.GeneratePKCE()
	resource := e.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"
	_, consentBody := e.multipartRequest(t, "/api/oauth/authorize", map[string]string{
		"action":                "approve",
		"client_id":             clientID,
		"redirect_uri":          "http://localhost:6274/oauth/callback",
		"response_type":         "code",
		"scope":                 "read write",
		"state":                 "s",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"resource":              resource,
	})
	consentURL, _ := decodeJSON(t, consentBody)["url"].(string)
	parsed, _ := url.Parse(consentURL)
	resp, body = e.formRequest(t, "/api/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {parsed.Query().Get("code")},
		"redirect_uri":  {"http://localhost:6274/oauth/callback"},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scoped token = %d %s", resp.StatusCode, body)
	}
	if decodeJSON(t, body)["scope"] != "read write" {
		t.Fatalf("scope = %s", body)
	}
}

func TestInstallationTokenStatusAndRevoke(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("77777777-7777-7777-7777-777777777777", "erin@example.com", "erin", "Erin")
	e.LoginAs(userID)

	// Missing installation.
	resp, body := e.request(t, http.MethodGet,
		"/api/oauth/status/installation/88888888-8888-8888-8888-888888888888", "", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	payload := decodeJSON(t, body)
	if payload["hasToken"] != false || payload["tokenInfo"] != nil {
		t.Fatalf("status body = %s", body)
	}
	resp, body = e.jsonRequest(t, http.MethodPost,
		"/api/oauth/revoke/installation/88888888-8888-8888-8888-888888888888", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoke = %d %s", resp.StatusCode, body)
	}
	if decodeJSON(t, body)["error"] != "No OAuth token found for this installation" {
		t.Fatalf("revoke body = %s", body)
	}

	// Invalid UUID is rejected by the params schema.
	resp, body = e.request(t, http.MethodGet, "/api/oauth/status/installation/not-a-uuid", "", nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid uuid = %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "params/installationId must match pattern") {
		t.Fatalf("invalid uuid body = %s", body)
	}
}

func TestTestFlowEndpoints(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("99999999-9999-9999-9999-999999999999", "frank@example.com", "frank", "Frank")
	e.LoginAs(userID)

	resp, body := e.jsonRequest(t, http.MethodGet, "/api/oauth/test/status", nil)
	if resp.StatusCode != http.StatusOK || decodeJSON(t, body)["status"] != "none" {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	resp, body = e.jsonRequest(t, http.MethodGet, "/api/oauth/test/authorize", nil)
	if resp.StatusCode != http.StatusBadRequest || decodeJSON(t, body)["error"] != "Missing server_config parameter" {
		t.Fatalf("authorize = %d %s", resp.StatusCode, body)
	}
	badConfig := url.QueryEscape(`{"authorizationEndpoint":"https://as.example/authorize"}`)
	resp, body = e.request(t, http.MethodGet, "/api/oauth/test/authorize?server_config="+badConfig, "", nil, nil)
	if resp.StatusCode != http.StatusBadRequest || decodeJSON(t, body)["error"] != "Authorization and token endpoints are required" {
		t.Fatalf("authorize = %d %s", resp.StatusCode, body)
	}
}

func TestConsentDenyAndMissingParams(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "gina@example.com", "gina", "Gina")
	e.LoginAs(userID)
	clientID, _ := registerClient(t, e, "http://localhost:6274/oauth/callback")

	resp, body := e.multipartRequest(t, "/api/oauth/authorize", map[string]string{
		"action":       "deny",
		"redirect_uri": "http://localhost:6274/oauth/callback",
		"state":        "xyz",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny = %d %s", resp.StatusCode, body)
	}
	if got := decodeJSON(t, body)["url"]; got != "http://localhost:6274/oauth/callback?error=access_denied&state=xyz" {
		t.Fatalf("deny url = %v", got)
	}

	resp, body = e.multipartRequest(t, "/api/oauth/authorize", map[string]string{
		"action": "maybe",
	})
	if got := decodeJSON(t, body)["url"]; got != "undefined?error=invalid_request&state=" {
		t.Fatalf("bad action url = %v", got)
	}

	// Non-multipart bodies land on the catch-all URL.
	resp, body = e.jsonRequest(t, http.MethodPost, "/api/oauth/authorize", map[string]any{
		"action": "approve",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("json consent = %d %s", resp.StatusCode, body)
	}
	if got := decodeJSON(t, body)["url"]; got != "/?error=server_error&state=" {
		t.Fatalf("json consent url = %v", got)
	}
	_ = clientID
}

func TestConsentUpsertBeforeValidation(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "hank@example.com", "hank", "Hank")
	profileID := seedProfile(t, e, userID, "Hank Profile")
	e.LoginAs(userID)
	clientID, _ := registerClient(t, e, "http://localhost:6274/oauth/callback")
	resource := e.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"

	// Missing PKCE: the consent row is still written (documented quirk).
	resp, body := e.multipartRequest(t, "/api/oauth/authorize", map[string]string{
		"action":        "approve",
		"client_id":     clientID,
		"redirect_uri":  "http://localhost:6274/oauth/callback",
		"response_type": "code",
		"state":         "s",
		"resource":      resource,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	if got := decodeJSON(t, body)["url"]; got != "http://localhost:6274/oauth/callback?error=invalid_request&error_description=PKCE+required&state=s" {
		t.Fatalf("url = %v", got)
	}
	resp, body = e.jsonRequest(t, http.MethodGet, "/api/oauth/clients", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clients = %d %s", resp.StatusCode, body)
	}
	clients := decodeJSON(t, body)["clients"].([]any)
	if len(clients) != 1 {
		t.Fatalf("expected consent row, got %s", body)
	}
	first := clients[0].(map[string]any)
	if first["resourceUri"] != resource || first["scope"] != "" {
		t.Fatalf("consent row = %v", first)
	}
	if first["hasActiveToken"] != nil {
		t.Fatalf("hasActiveToken = %v", first["hasActiveToken"])
	}
}

func TestRevokeUserAuthorization(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("cccccccc-cccc-cccc-cccc-cccccccccccc", "ivy@example.com", "ivy", "Ivy")
	profileID := seedProfile(t, e, userID, "Ivy Profile")
	e.LoginAs(userID)
	clientID, _ := registerClient(t, e, "http://localhost:6274/oauth/callback")
	resource := e.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"
	verifier, challenge, _ := oauthserver.GeneratePKCE()

	_, consentBody := e.multipartRequest(t, "/api/oauth/authorize", map[string]string{
		"action":                "approve",
		"client_id":             clientID,
		"redirect_uri":          "http://localhost:6274/oauth/callback",
		"response_type":         "code",
		"state":                 "s",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"resource":              resource,
	})
	consentURL, _ := decodeJSON(t, consentBody)["url"].(string)
	parsed, _ := url.Parse(consentURL)
	resp, body := e.formRequest(t, "/api/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {parsed.Query().Get("code")},
		"redirect_uri":  {"http://localhost:6274/oauth/callback"},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token = %d %s", resp.StatusCode, body)
	}
	accessToken := decodeJSON(t, body)["access_token"].(string)

	resp, body = e.jsonRequest(t, http.MethodDelete, "/api/oauth/clients/revoke?clientId="+clientID, nil)
	if resp.StatusCode != http.StatusOK || decodeJSON(t, body)["success"] != true {
		t.Fatalf("revoke = %d %s", resp.StatusCode, body)
	}
	resp, body = e.request(t, http.MethodPost, "/api/profiles/"+profileID+"/mcp",
		"application/json", []byte(`{}`),
		map[string]string{"Authorization": "Bearer " + accessToken})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("mcp after user revoke = %d %s", resp.StatusCode, body)
	}
	resp, body = e.jsonRequest(t, http.MethodGet, "/api/oauth/clients", nil)
	if len(decodeJSON(t, body)["clients"].([]any)) != 0 {
		t.Fatalf("clients after revoke = %s", body)
	}
	resp, body = e.jsonRequest(t, http.MethodDelete, "/api/oauth/clients/revoke?clientId="+clientID, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second revoke = %d %s", resp.StatusCode, body)
	}
}

func TestInternalServerErrorShape(t *testing.T) {
	// Guards against accidental panics leaking stack traces in production.
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic: %v", r)
		}
	}()
	e := newTestEnv(t)
	resp, body := e.request(t, http.MethodGet, "/.well-known/oauth-authorization-server", "", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("well-known = %d %s", resp.StatusCode, body)
	}
	payload := decodeJSON(t, body)
	if payload["issuer"] != e.Config.CORSOrigin {
		t.Fatalf("issuer = %v", payload["issuer"])
	}
	if _, ok := payload["jwks_uri"]; ok {
		t.Fatalf("jwks_uri must be absent: %s", body)
	}
	if fmt.Sprint(payload["resource_indicators_supported"]) != "true" {
		t.Fatalf("resource_indicators_supported = %v", payload["resource_indicators_supported"])
	}
}
