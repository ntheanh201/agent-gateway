package app_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"mcp-relay/api/internal/testutil"
)

func TestHealthAndReady(t *testing.T) {
	e := testutil.New(t)

	resp, body := e.Do(http.MethodGet, "/api/health", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d body=%s", resp.StatusCode, body)
	}
	var health struct {
		Status    string `json:"status"`
		Timestamp string `json:"timestamp"`
		Commit    string `json:"commit"`
	}
	if err := json.Unmarshal(body, &health); err != nil {
		t.Fatal(err)
	}
	if health.Status != "ok" || health.Commit != "HEAD" {
		t.Fatalf("unexpected health: %+v", health)
	}
	if !strings.HasSuffix(health.Timestamp, "Z") || !strings.Contains(health.Timestamp, ".") {
		t.Fatalf("timestamp is not JS ISO: %s", health.Timestamp)
	}

	resp, body = e.Do(http.MethodGet, "/api/ready", nil)
	if resp.StatusCode != http.StatusOK || string(body) != `{"ready":true}` {
		t.Fatalf("ready = %d %s", resp.StatusCode, body)
	}
}

func TestSessionUnauthenticated(t *testing.T) {
	e := testutil.New(t)
	resp, body := e.Do(http.MethodGet, "/api/auth/session", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	if string(body) != `{"authenticated":false}` {
		t.Fatalf("body = %s", body)
	}

	resp, body = e.Do(http.MethodGet, "/api/users/me", nil)
	if resp.StatusCode != http.StatusUnauthorized || string(body) != `{"error":"Unauthorized"}` {
		t.Fatalf("me = %d %s", resp.StatusCode, body)
	}
}

func TestLoginCallbackSessionAndRbac(t *testing.T) {
	e := testutil.New(t)

	// 1. Start the SSO flow and capture the provider redirect.
	resp, body := e.Do(http.MethodGet, "/api/auth/login", nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("login status = %d body=%s", resp.StatusCode, body)
	}
	authURL := resp.Header.Get("Location")
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" {
		t.Fatalf("missing PKCE/state params: %s", authURL)
	}
	if q.Get("redirect_uri") != e.Config.CORSOrigin+"/api/auth/callback" {
		t.Fatalf("redirect_uri = %s", q.Get("redirect_uri"))
	}
	if q.Get("code_challenge_method") != "S256" {
		t.Fatalf("challenge method = %s", q.Get("code_challenge_method"))
	}

	// 2. The provider redirects back to our callback.
	resp, body = e.DoURL(http.MethodGet, authURL, nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d body=%s", resp.StatusCode, body)
	}
	callback := resp.Header.Get("Location")
	if !strings.Contains(callback, "code=") || !strings.Contains(callback, "state=") {
		t.Fatalf("callback = %s", callback)
	}

	// 3. Complete the callback; the handler sets the session cookie.
	resp, body = e.DoURL(http.MethodGet, callback, nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("callback status = %d body=%s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Location"); got != e.Config.CORSOrigin {
		t.Fatalf("post-login redirect = %s", got)
	}

	// 4. Session is authenticated.
	resp, body = e.Do(http.MethodGet, "/api/auth/session", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session status = %d body=%s", resp.StatusCode, body)
	}
	var sess struct {
		Authenticated bool `json:"authenticated"`
		User          struct {
			ID       string `json:"id"`
			Email    string `json:"email"`
			Username string `json:"username"`
			Name     string `json:"name"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &sess); err != nil {
		t.Fatal(err)
	}
	if !sess.Authenticated || sess.User.Email != "alice@example.com" || sess.User.Username != "alice" {
		t.Fatalf("unexpected session: %s", body)
	}
	if sess.User.ID == "" || sess.User.Name != "Alice Example" {
		t.Fatalf("unexpected user: %s", body)
	}

	// 5. /users/me returns DB-backed values.
	resp, body = e.Do(http.MethodGet, "/api/users/me", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me status = %d body=%s", resp.StatusCode, body)
	}
	me := testutil.JSON(t, body)
	if me["email"] != "alice@example.com" || me["name"] != "Alice Example" {
		t.Fatalf("me = %s", body)
	}

	// 6. First user is auto-assigned Super Admin and gets all capabilities.
	resp, body = e.Do(http.MethodGet, "/api/rbac/me", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rbac status = %d body=%s", resp.StatusCode, body)
	}
	rbac := testutil.JSON(t, body)
	caps, _ := rbac["capabilities"].([]any)
	if len(caps) != 5 {
		t.Fatalf("expected 5 capabilities, got %d: %s", len(caps), body)
	}

	// 7. Logout destroys the session.
	resp, body = e.Do(http.MethodPost, "/api/auth/logout", nil)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d body=%s", resp.StatusCode, body)
	}
	resp, body = e.Do(http.MethodGet, "/api/auth/session", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session after logout = %d body=%s", resp.StatusCode, body)
	}
}

func TestSessionMismatchedState(t *testing.T) {
	e := testutil.New(t)
	resp, body := e.Do(http.MethodGet, "/api/auth/callback?code=x&state=bad", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	if testutil.JSON(t, body)["error"] != "Invalid state parameter" {
		t.Fatalf("body = %s", body)
	}
}

func TestAPIKeyAuth(t *testing.T) {
	e := testutil.New(t)
	userID := e.SeedUser("11111111-1111-1111-1111-111111111111", "key@example.com", "keyuser", "Key User")
	e.LoginAs(userID)

	// Create a key through the API.
	resp, body := e.Do(http.MethodPost, "/api/api-keys", map[string]any{"name": "test"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create key = %d %s", resp.StatusCode, body)
	}
	created := testutil.JSON(t, body)["api_key"].(map[string]any)
	key, _ := created["key"].(string)
	if !strings.HasPrefix(key, "mcpr_") {
		t.Fatalf("key = %q", key)
	}

	// A bearer key authenticates even without a session cookie.
	req, _ := http.NewRequest(http.MethodGet, e.URL("/api/api-keys"), nil)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	anon := &http.Client{}
	resp, err := anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("api key list status = %d", resp.StatusCode)
	}

	// Invalid keys are rejected.
	req, _ = http.NewRequest(http.MethodGet, e.URL("/api/api-keys"), nil)
	req.Header.Set("Authorization", "Bearer mcpr_not-a-real-key")
	resp, err = anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("invalid key status = %d", resp.StatusCode)
	}

	// Delete the key.
	resp, body = e.Do(http.MethodDelete, "/api/api-keys/"+created["id"].(string), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete = %d %s", resp.StatusCode, body)
	}
}
