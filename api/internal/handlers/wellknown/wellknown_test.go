package wellknown_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/handlers/wellknown"
	"mcp-relay/api/internal/testutil"
)

type wkEnv struct {
	*testutil.Env
	server *httptest.Server
}

func newWKEnv(t *testing.T) *wkEnv {
	t.Helper()
	base := testutil.New(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := &wellknown.Handler{DB: base.DB, Config: base.Config, Log: log}
	r := chi.NewRouter()
	h.Register(r)
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	return &wkEnv{Env: base, server: server}
}

func (e *wkEnv) get(t *testing.T, path string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := e.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	payload := map[string]any{}
	_ = json.Unmarshal(body, &payload)
	return resp, payload
}

func TestAuthorizationServerMetadata(t *testing.T) {
	e := newWKEnv(t)
	resp, payload := e.get(t, "/.well-known/oauth-authorization-server")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content-type = %q", got)
	}
	base := e.Config.CORSOrigin
	checks := map[string]any{
		"issuer":                        base,
		"authorization_endpoint":        base + "/api/oauth/authorize",
		"token_endpoint":                base + "/api/oauth/token",
		"revocation_endpoint":           base + "/api/oauth/revoke",
		"registration_endpoint":         base + "/api/oauth/register",
		"resource_indicators_supported": true,
	}
	for key, want := range checks {
		if payload[key] != want {
			t.Fatalf("%s = %v want %v", key, payload[key], want)
		}
	}
	assertStringArray(t, payload["response_types_supported"], []string{"code"})
	assertStringArray(t, payload["grant_types_supported"], []string{"authorization_code", "refresh_token"})
	assertStringArray(t, payload["code_challenge_methods_supported"], []string{"S256"})
	assertStringArray(t, payload["token_endpoint_auth_methods_supported"],
		[]string{"client_secret_post", "client_secret_basic", "none"})
	if scopes, ok := payload["scopes_supported"].([]any); !ok || len(scopes) != 0 {
		t.Fatalf("scopes_supported = %v", payload["scopes_supported"])
	}
	for _, absent := range []string{"jwks_uri", "introspection_endpoint", "userinfo_endpoint", "grant_types"} {
		if _, ok := payload[absent]; ok {
			t.Fatalf("unexpected field %q in %v", absent, payload)
		}
	}
}

func TestProtectedResourceMetadata(t *testing.T) {
	e := newWKEnv(t)
	base := e.Config.CORSOrigin
	resp, payload := e.get(t, "/.well-known/oauth-protected-resource")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if payload["resource"] != base+"/api/profiles/{profile_id}/mcp" {
		t.Fatalf("resource = %v", payload["resource"])
	}
	assertStringArray(t, payload["authorization_servers"], []string{base})
	assertStringArray(t, payload["bearer_methods_supported"], []string{"header"})
	if payload["resource_documentation"] != base+"/docs/oauth/profiles" {
		t.Fatalf("resource_documentation = %v", payload["resource_documentation"])
	}
	server := payload["resource_server"].(map[string]any)
	if server["name"] != "MCP Relay Server" || server["version"] != "1.0.0" {
		t.Fatalf("resource_server = %v", server)
	}
}

func TestProfileProtectedResource(t *testing.T) {
	e := newWKEnv(t)
	userID := e.SeedUser("11111111-1111-1111-1111-111111111111", "alice@example.com", "alice", "Alice")
	var profileID string
	if err := e.DB.QueryRow(t.Context(),
		`INSERT INTO profiles (name, user_id) VALUES ('My Profile', $1) RETURNING id`, userID).
		Scan(&profileID); err != nil {
		t.Fatal(err)
	}
	base := e.Config.CORSOrigin

	for _, path := range []string{
		"/profiles/" + profileID + "/.well-known/oauth-protected-resource",
		"/api/profiles/" + profileID + "/.well-known/oauth-protected-resource",
	} {
		resp, payload := e.get(t, path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", path, resp.StatusCode)
		}
		if payload["resource"] != base+"/api/profiles/"+profileID+"/mcp" {
			t.Fatalf("resource = %v", payload["resource"])
		}
		server := payload["resource_server"].(map[string]any)
		if server["name"] != "Profile: My Profile" ||
			server["description"] != `MCP server for profile "My Profile"` ||
			server["profile_id"] != profileID ||
			server["profile_name"] != "My Profile" ||
			server["is_public"] != false {
			t.Fatalf("resource_server = %v", server)
		}
	}

	resp, payload := e.get(t, "/profiles/99999999-9999-9999-9999-999999999999/.well-known/oauth-protected-resource")
	if resp.StatusCode != http.StatusNotFound || payload["error"] != "profile_not_found" {
		t.Fatalf("missing profile = %d %v", resp.StatusCode, payload)
	}
	if payload["error_description"] != "The requested profile does not exist" {
		t.Fatalf("error_description = %v", payload["error_description"])
	}

	// Non-UUID values reach Postgres and surface as a server error.
	resp, payload = e.get(t, "/profiles/not-a-uuid/.well-known/oauth-protected-resource")
	if resp.StatusCode != http.StatusInternalServerError || payload["error"] != "server_error" {
		t.Fatalf("invalid profile id = %d %v", resp.StatusCode, payload)
	}
}

func TestProtectedResourceShim(t *testing.T) {
	e := newWKEnv(t)
	req, _ := http.NewRequest(http.MethodGet,
		e.server.URL+"/.well-known/oauth-protected-resource/api/profiles/abc/mcp", nil)
	resp, err := e.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMovedPermanently {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/api/profiles/abc/.well-known/oauth-protected-resource" {
		t.Fatalf("location = %q", got)
	}
	body, _ := io.ReadAll(resp.Body)
	if len(body) != 0 {
		t.Fatalf("body = %q", body)
	}
}

func TestOpenIDConfiguration(t *testing.T) {
	e := newWKEnv(t)
	base := e.Config.CORSOrigin
	resp, payload := e.get(t, "/.well-known/openid-configuration")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if payload["issuer"] != base || payload["token_endpoint"] != base+"/api/oauth/token" {
		t.Fatalf("payload = %v", payload)
	}
	assertStringArray(t, payload["subject_types_supported"], []string{"public"})
	assertStringArray(t, payload["scopes_supported"], []string{"openid"})
	if algs, ok := payload["id_token_signing_alg_values_supported"].([]any); !ok || len(algs) != 0 {
		t.Fatalf("id_token_signing_alg_values_supported = %v", payload["id_token_signing_alg_values_supported"])
	}
	if _, ok := payload["jwks_uri"]; ok {
		t.Fatalf("jwks_uri must be absent")
	}
}

func assertStringArray(t *testing.T, raw any, want []string) {
	t.Helper()
	arr, ok := raw.([]any)
	if !ok {
		t.Fatalf("not an array: %v", raw)
	}
	if len(arr) != len(want) {
		t.Fatalf("array = %v want %v", arr, want)
	}
	for i := range want {
		if arr[i] != want[i] {
			t.Fatalf("array = %v want %v", arr, want)
		}
	}
}
