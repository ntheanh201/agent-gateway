package oauthdiscovery

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type stubResponse struct {
	status int
	body   string
	header http.Header
}

type stubTransport map[string]stubResponse

func (s stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	response, ok := s[req.URL.String()]
	if !ok {
		response = stubResponse{status: http.StatusNotFound, body: "not found"}
	}
	header := response.header
	if header == nil {
		header = make(http.Header)
	}
	return &http.Response{
		StatusCode: response.status,
		Body:       io.NopCloser(strings.NewReader(response.body)),
		Header:     header,
		Request:    req,
	}, nil
}

type providerFixture struct {
	name                        string
	remoteURL                   string
	challenge                   string
	resourceMetadataURL         string
	resourceMetadata            string
	authorizationServerURL      string
	authorizationServerMetadata string
	expected                    Result
}

func TestDiscoverPopularProviders(t *testing.T) {
	fixtures := []providerFixture{
		{
			name:                        "GitHub",
			remoteURL:                   "https://api.githubcopilot.com/mcp/",
			resourceMetadataURL:         "https://api.githubcopilot.com/.well-known/oauth-protected-resource/mcp/",
			resourceMetadata:            `{"resource":"https://api.githubcopilot.com/mcp/","authorization_servers":["https://github.com/login/oauth"],"scopes_supported":["repo","read:org","read:user","user:email","read:packages","write:packages","read:project","project","gist","notifications"]}`,
			authorizationServerURL:      "https://github.com/.well-known/oauth-authorization-server/login/oauth",
			authorizationServerMetadata: `{"issuer":"https://github.com/login/oauth","authorization_endpoint":"https://github.com/login/oauth/authorize","token_endpoint":"https://github.com/login/oauth/access_token","code_challenge_methods_supported":["S256"],"scopes_supported":["offline_access"]}`,
			expected: Result{
				AuthorizationEndpoint: "https://github.com/login/oauth/authorize",
				TokenEndpoint:         "https://github.com/login/oauth/access_token",
				SupportsDCR:           false,
				SupportedPKCEMethods:  []string{"S256"},
				DiscoveredScopes:      []string{"repo", "read:org", "read:user", "user:email", "read:packages", "write:packages", "read:project", "project", "gist", "notifications", ""},
			},
		},
		{
			name:                        "Notion",
			remoteURL:                   "https://mcp.notion.com/mcp",
			challenge:                   `Bearer realm="OAuth", resource_metadata="https://mcp.notion.com/.well-known/oauth-protected-resource/mcp", scope="default"`,
			resourceMetadataURL:         "https://mcp.notion.com/.well-known/oauth-protected-resource/mcp",
			resourceMetadata:            `{"resource":"https://mcp.notion.com/mcp","authorization_servers":["https://mcp.notion.com"],"scopes_supported":["default"]}`,
			authorizationServerURL:      "https://mcp.notion.com/.well-known/oauth-authorization-server",
			authorizationServerMetadata: `{"issuer":"https://mcp.notion.com","authorization_endpoint":"https://mcp.notion.com/authorize","token_endpoint":"https://mcp.notion.com/token","registration_endpoint":"https://mcp.notion.com/register","code_challenge_methods_supported":["S256"],"scopes_supported":["default","ema_issuer:manage"]}`,
			expected: Result{
				AuthorizationEndpoint: "https://mcp.notion.com/authorize",
				TokenEndpoint:         "https://mcp.notion.com/token",
				RegistrationEndpoint:  "https://mcp.notion.com/register",
				SupportsDCR:           true,
				SupportedPKCEMethods:  []string{"S256"},
				DiscoveredScopes:      []string{"default", ""},
			},
		},
		{
			name:                        "GitLab",
			remoteURL:                   "https://gitlab.com/api/v4/mcp",
			resourceMetadataURL:         "https://gitlab.com/.well-known/oauth-protected-resource/api/v4/mcp",
			resourceMetadata:            `{"resource":"https://gitlab.com/api/v4/mcp","authorization_servers":["https://gitlab.com"],"scopes_supported":["mcp"]}`,
			authorizationServerURL:      "https://gitlab.com/.well-known/oauth-authorization-server",
			authorizationServerMetadata: `{"issuer":"https://gitlab.com","authorization_endpoint":"https://gitlab.com/oauth/authorize","token_endpoint":"https://gitlab.com/oauth/token","revocation_endpoint":"https://gitlab.com/oauth/revoke","registration_endpoint":"https://gitlab.com/oauth/register","code_challenge_methods_supported":["plain","S256"],"scopes_supported":["mcp"]}`,
			expected: Result{
				AuthorizationEndpoint: "https://gitlab.com/oauth/authorize",
				TokenEndpoint:         "https://gitlab.com/oauth/token",
				RevokeEndpoint:        "https://gitlab.com/oauth/revoke",
				RegistrationEndpoint:  "https://gitlab.com/oauth/register",
				SupportsDCR:           true,
				SupportedPKCEMethods:  []string{"plain", "S256"},
				DiscoveredScopes:      []string{"mcp", ""},
			},
		},
		{
			name:                        "Linear",
			remoteURL:                   "https://mcp.linear.app/mcp",
			challenge:                   `Bearer realm="OAuth", resource_metadata="https://mcp.linear.app/.well-known/oauth-protected-resource/mcp", scope="read write"`,
			resourceMetadataURL:         "https://mcp.linear.app/.well-known/oauth-protected-resource/mcp",
			resourceMetadata:            `{"resource":"https://mcp.linear.app/mcp","authorization_servers":["https://mcp.linear.app"],"scopes_supported":["read","write"]}`,
			authorizationServerURL:      "https://mcp.linear.app/.well-known/oauth-authorization-server",
			authorizationServerMetadata: `{"issuer":"https://mcp.linear.app","authorization_endpoint":"https://mcp.linear.app/authorize","token_endpoint":"https://mcp.linear.app/token","registration_endpoint":"https://mcp.linear.app/register","code_challenge_methods_supported":["S256"],"scopes_supported":["read","write","openid","email"]}`,
			expected: Result{
				AuthorizationEndpoint: "https://mcp.linear.app/authorize",
				TokenEndpoint:         "https://mcp.linear.app/token",
				RegistrationEndpoint:  "https://mcp.linear.app/register",
				SupportsDCR:           true,
				SupportedPKCEMethods:  []string{"S256"},
				DiscoveredScopes:      []string{"read", "write", ""},
			},
		},
		{
			name:                        "Sentry",
			remoteURL:                   "https://mcp.sentry.dev/mcp",
			resourceMetadataURL:         "https://mcp.sentry.dev/.well-known/oauth-protected-resource/mcp",
			resourceMetadata:            `{"resource":"https://mcp.sentry.dev/mcp","authorization_servers":["https://mcp.sentry.dev"],"scopes_supported":["org:read","project:write","team:write","event:write","alerts:write"]}`,
			authorizationServerURL:      "https://mcp.sentry.dev/.well-known/oauth-authorization-server",
			authorizationServerMetadata: `{"issuer":"https://mcp.sentry.dev","authorization_endpoint":"https://mcp.sentry.dev/oauth/authorize","token_endpoint":"https://mcp.sentry.dev/oauth/token","registration_endpoint":"https://mcp.sentry.dev/oauth/register","code_challenge_methods_supported":["S256"],"scopes_supported":["org:read","project:write","team:write","event:write","alerts:write"]}`,
			expected: Result{
				AuthorizationEndpoint: "https://mcp.sentry.dev/oauth/authorize",
				TokenEndpoint:         "https://mcp.sentry.dev/oauth/token",
				RegistrationEndpoint:  "https://mcp.sentry.dev/oauth/register",
				SupportsDCR:           true,
				SupportedPKCEMethods:  []string{"S256"},
				DiscoveredScopes:      []string{"org:read", "project:write", "team:write", "event:write", "alerts:write", ""},
			},
		},
		{
			name:                        "Stripe",
			remoteURL:                   "https://mcp.stripe.com",
			challenge:                   `Bearer resource_metadata="https://mcp.stripe.com/.well-known/oauth-protected-resource"`,
			resourceMetadataURL:         "https://mcp.stripe.com/.well-known/oauth-protected-resource",
			resourceMetadata:            `{"resource":"https://mcp.stripe.com","authorization_servers":["https://access.stripe.com/mcp"],"scopes_supported":["mcp"]}`,
			authorizationServerURL:      "https://access.stripe.com/.well-known/oauth-authorization-server/mcp",
			authorizationServerMetadata: `{"issuer":"https://access.stripe.com/mcp","authorization_endpoint":"https://access.stripe.com/mcp/oauth2/authorize","token_endpoint":"https://access.stripe.com/mcp/oauth2/token","registration_endpoint":"https://access.stripe.com/mcp/oauth2/register","code_challenge_methods_supported":["S256"],"scopes_supported":["mcp"]}`,
			expected: Result{
				AuthorizationEndpoint: "https://access.stripe.com/mcp/oauth2/authorize",
				TokenEndpoint:         "https://access.stripe.com/mcp/oauth2/token",
				RegistrationEndpoint:  "https://access.stripe.com/mcp/oauth2/register",
				SupportsDCR:           true,
				SupportedPKCEMethods:  []string{"S256"},
				DiscoveredScopes:      []string{"mcp", ""},
			},
		},
		{
			name:                        "Vercel",
			remoteURL:                   "https://mcp.vercel.com",
			challenge:                   `Bearer error="invalid_token", error_description="No authorization provided", resource_metadata="https://mcp.vercel.com/.well-known/oauth-protected-resource"`,
			resourceMetadataURL:         "https://mcp.vercel.com/.well-known/oauth-protected-resource",
			resourceMetadata:            `{"resource":"https://mcp.vercel.com/","authorization_servers":["https://vercel.com"],"scopes_supported":["openid"]}`,
			authorizationServerURL:      "https://vercel.com/.well-known/oauth-authorization-server",
			authorizationServerMetadata: `{"issuer":"https://vercel.com","authorization_endpoint":"https://vercel.com/oauth/authorize","token_endpoint":"https://api.vercel.com/login/oauth/token","registration_endpoint":"https://api.vercel.com/login/oauth/register","code_challenge_methods_supported":["S256"],"scopes_supported":["openid","email","profile","offline_access","ema_issuer:manage"]}`,
			expected: Result{
				AuthorizationEndpoint: "https://vercel.com/oauth/authorize",
				TokenEndpoint:         "https://api.vercel.com/login/oauth/token",
				RegistrationEndpoint:  "https://api.vercel.com/login/oauth/register",
				SupportsDCR:           true,
				SupportedPKCEMethods:  []string{"S256"},
				DiscoveredScopes:      []string{"openid", ""},
			},
		},
		{
			name:                        "Supabase",
			remoteURL:                   "https://mcp.supabase.com/mcp",
			resourceMetadataURL:         "https://mcp.supabase.com/.well-known/oauth-protected-resource/mcp",
			resourceMetadata:            `{"resource":"https://mcp.supabase.com/mcp","authorization_servers":["https://api.supabase.com"],"scopes_supported":["organizations:read","projects:read","projects:write","database:write","database:read","analytics:read","secrets:read","edge_functions:read","edge_functions:write","environment:read","environment:write","storage:read","storage:write"]}`,
			authorizationServerURL:      "https://api.supabase.com/.well-known/oauth-authorization-server",
			authorizationServerMetadata: `{"issuer":"https://api.supabase.com","authorization_endpoint":"https://api.supabase.com/v1/oauth/authorize","token_endpoint":"https://api.supabase.com/v1/oauth/token","registration_endpoint":"https://api.supabase.com/platform/oauth/apps/register","code_challenge_methods_supported":["S256","plain"],"scopes_supported":["organizations:read","projects:read","projects:write","database:write","database:read"]}`,
			expected: Result{
				AuthorizationEndpoint: "https://api.supabase.com/v1/oauth/authorize",
				TokenEndpoint:         "https://api.supabase.com/v1/oauth/token",
				RegistrationEndpoint:  "https://api.supabase.com/platform/oauth/apps/register",
				SupportsDCR:           true,
				SupportedPKCEMethods:  []string{"S256", "plain"},
				DiscoveredScopes: []string{
					"organizations:read",
					"projects:read",
					"projects:write",
					"database:write",
					"database:read",
					"analytics:read",
					"secrets:read",
					"edge_functions:read",
					"edge_functions:write",
					"environment:read",
					"environment:write",
					"storage:read",
					"storage:write",
					"",
				},
			},
		},
		{
			name:      "Atlassian",
			remoteURL: "https://mcp.atlassian.com/v1/mcp",
			// Atlassian returns a 401 without resource_metadata and has no PRM
			// document; discovery falls back to the origin AS metadata.
			authorizationServerURL:      "https://mcp.atlassian.com/.well-known/oauth-authorization-server",
			authorizationServerMetadata: `{"issuer":"https://mcp.atlassian.com","authorization_endpoint":"https://mcp.atlassian.com/v1/authorize","token_endpoint":"https://mcp.atlassian.com/v1/token","registration_endpoint":"https://mcp.atlassian.com/v1/register","revocation_endpoint":"https://mcp.atlassian.com/v1/token","code_challenge_methods_supported":["plain","S256"]}`,
			expected: Result{
				AuthorizationEndpoint: "https://mcp.atlassian.com/v1/authorize",
				TokenEndpoint:         "https://mcp.atlassian.com/v1/token",
				RevokeEndpoint:        "https://mcp.atlassian.com/v1/token",
				RegistrationEndpoint:  "https://mcp.atlassian.com/v1/register",
				SupportsDCR:           true,
				SupportedPKCEMethods:  []string{"plain", "S256"},
				DiscoveredScopes:      []string{"offline_access", ""},
			},
		},
	}

	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			challengeHeader := http.Header{}
			if fixture.challenge != "" {
				challengeHeader.Set("WWW-Authenticate", fixture.challenge)
			}
			transport := stubTransport{
				fixture.remoteURL:              {status: http.StatusUnauthorized, header: challengeHeader},
				fixture.authorizationServerURL: {status: http.StatusOK, body: fixture.authorizationServerMetadata},
			}
			if fixture.resourceMetadataURL != "" {
				transport[fixture.resourceMetadataURL] = stubResponse{
					status: http.StatusOK,
					body:   fixture.resourceMetadata,
				}
			}
			discoverer := &Discoverer{Client: &http.Client{Transport: transport}}
			result, err := discoverer.Discover(context.Background(), fixture.remoteURL)
			if err != nil {
				t.Fatalf("Discover: %v", err)
			}
			if !reflect.DeepEqual(*result, fixture.expected) {
				t.Fatalf("result mismatch:\n got: %#v\nwant: %#v", *result, fixture.expected)
			}
		})
	}
}

func TestDiscoverPropagatesGuardErrors(t *testing.T) {
	const remote = "https://mcp.example.com/mcp"
	const resourceMetadataURL = "https://mcp.example.com/.well-known/oauth-protected-resource/mcp"
	transport := stubTransport{
		remote:              {status: http.StatusUnauthorized},
		resourceMetadataURL: {status: http.StatusOK, body: `{"authorization_servers":["http://169.254.169.254/latest"]}`},
	}
	discoverer := &Discoverer{
		Client: &http.Client{Transport: transport},
		Guard: func(_ context.Context, rawURL string) error {
			if strings.Contains(rawURL, "169.254.169.254") {
				return errors.New("URL blocked: internal address")
			}
			return nil
		},
	}
	if _, err := discoverer.Discover(context.Background(), remote); err == nil || !strings.Contains(err.Error(), "URL blocked") {
		t.Fatalf("expected guard error, got %v", err)
	}
}

func TestDiscoverNoMetadata(t *testing.T) {
	discoverer := &Discoverer{Client: &http.Client{Transport: stubTransport{}}}
	if _, err := discoverer.Discover(context.Background(), "https://mcp.example.com/mcp"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestDiscoverLiveProviders(t *testing.T) {
	if os.Getenv("OAUTH_DISCOVERY_LIVE") == "" {
		t.Skip("set OAUTH_DISCOVERY_LIVE=1 to run live provider discovery")
	}

	providers := map[string]string{
		"GitHub":    "https://api.githubcopilot.com/mcp/",
		"Notion":    "https://mcp.notion.com/mcp",
		"GitLab":    "https://gitlab.com/api/v4/mcp",
		"Linear":    "https://mcp.linear.app/mcp",
		"Sentry":    "https://mcp.sentry.dev/mcp",
		"Stripe":    "https://mcp.stripe.com",
		"Vercel":    "https://mcp.vercel.com",
		"Supabase":  "https://mcp.supabase.com/mcp",
		"Atlassian": "https://mcp.atlassian.com/v1/mcp",
	}

	for name, remoteURL := range providers {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			result, err := (&Discoverer{}).Discover(ctx, remoteURL)
			if err != nil {
				t.Fatalf("Discover(%s): %v", remoteURL, err)
			}
			if result.AuthorizationEndpoint == "" || result.TokenEndpoint == "" {
				t.Fatalf("incomplete result: %#v", result)
			}
		})
	}
}
