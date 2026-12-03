package oauth_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"mcp-relay/api/internal/oauthdiscovery"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDiscoverOAuth(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("dddddddd-dddd-dddd-dddd-dddddddddddd", "discover@example.com", "discover", "Discover")
	e.LoginAs(userID)

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		status := http.StatusNotFound
		body := "not found"
		switch req.URL.String() {
		case "https://mcp.example.com/mcp":
			status = http.StatusUnauthorized
			body = ""
		case "https://mcp.example.com/.well-known/oauth-protected-resource/mcp":
			status = http.StatusOK
			body = `{"authorization_servers":["https://auth.example.com"],"scopes_supported":["read","write"]}`
		case "https://auth.example.com/.well-known/oauth-authorization-server":
			status = http.StatusOK
			body = `{"authorization_endpoint":"https://auth.example.com/authorize","token_endpoint":"https://auth.example.com/token","registration_endpoint":"https://auth.example.com/register","code_challenge_methods_supported":["S256"]}`
		}
		return &http.Response{
			StatusCode: status,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     make(http.Header),
			Request:    req,
		}, nil
	})
	e.handler.Discovery = &oauthdiscovery.Discoverer{
		Client: &http.Client{Transport: transport},
	}

	resp, body := e.jsonRequest(t, http.MethodPost, "/api/oauth/discover", map[string]any{
		"url": "https://mcp.example.com/mcp",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}

	var result oauthdiscovery.Result
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result.AuthorizationEndpoint != "https://auth.example.com/authorize" {
		t.Fatalf("authorization endpoint = %q", result.AuthorizationEndpoint)
	}
	if result.TokenEndpoint != "https://auth.example.com/token" {
		t.Fatalf("token endpoint = %q", result.TokenEndpoint)
	}
	if !result.SupportsDCR || result.RegistrationEndpoint != "https://auth.example.com/register" {
		t.Fatalf("unexpected DCR result: %#v", result)
	}
	if got := strings.Join(result.DiscoveredScopes, ","); got != "read,write," {
		t.Fatalf("scopes = %q", got)
	}
}

func TestDiscoverOAuthBlocksInternalURLs(t *testing.T) {
	e := newTestEnv(t)
	userID := e.SeedUser("eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee", "ssrf@example.com", "ssrf", "SSRF")
	e.LoginAs(userID)

	resp, body := e.jsonRequest(t, http.MethodPost, "/api/oauth/discover", map[string]any{
		"url": "http://127.0.0.1:5432/mcp",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "URL blocked") {
		t.Fatalf("expected URL blocked error, got %s", body)
	}
}

func TestDiscoverOAuthRequiresAuth(t *testing.T) {
	e := newTestEnv(t)
	resp, _ := e.jsonRequest(t, http.MethodPost, "/api/oauth/discover", map[string]any{
		"url": "https://mcp.example.com/mcp",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
