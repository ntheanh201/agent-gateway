// Package oauthdiscovery discovers OAuth authorization-server metadata for a
// remote MCP endpoint. It runs server-side so browser CORS restrictions do not
// apply, and accepts a URL guard for SSRF protection.
package oauthdiscovery

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Result is the normalized discovery result consumed by the console.
type Result struct {
	AuthorizationEndpoint string   `json:"authorizationEndpoint"`
	TokenEndpoint         string   `json:"tokenEndpoint"`
	RevokeEndpoint        string   `json:"revokeEndpoint"`
	RegistrationEndpoint  string   `json:"registrationEndpoint"`
	SupportsDCR           bool     `json:"supportsDCR"`
	SupportedPKCEMethods  []string `json:"supportedPkceMethods"`
	DiscoveredScopes      []string `json:"discoveredScopes"`
}

// Discoverer performs the RFC 9728 / RFC 8414 discovery flow.
type Discoverer struct {
	// Client is optional; a 15s client that does not follow redirects is used
	// when nil.
	Client *http.Client
	// Guard validates a URL before it is fetched. It should perform SSRF
	// checks; a returned error aborts discovery.
	Guard func(ctx context.Context, rawURL string) error
}

type protectedResourceMetadata struct {
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

type authorizationServerMetadata struct {
	AuthorizationEndpoint         string   `json:"authorization_endpoint"`
	TokenEndpoint                 string   `json:"token_endpoint"`
	RevocationEndpoint            string   `json:"revocation_endpoint"`
	EndSessionEndpoint            string   `json:"end_session_endpoint"`
	RegistrationEndpoint          string   `json:"registration_endpoint"`
	CodeChallengeMethodsSupported []string `json:"code_challenge_methods_supported"`
	ScopesSupported               []string `json:"scopes_supported"`
	Scopes                        []string `json:"scopes"`
}

type resourceProbe struct {
	metadataURL          string
	authorizationServers []string
	scopes               []string
}

var resourceMetadataPattern = regexp.MustCompile(`resource_metadata="([^"]+)"`)

const maxMetadataBytes = 1 << 20

// Discover resolves the authorization server metadata for remoteURL.
func (d *Discoverer) Discover(ctx context.Context, remoteURL string) (*Result, error) {
	remote, err := url.Parse(remoteURL)
	if err != nil || remote.Host == "" || (remote.Scheme != "http" && remote.Scheme != "https") {
		return nil, fmt.Errorf("Invalid URL provided")
	}

	probe, err := d.probeResourceMetadata(ctx, remote, remoteURL)
	if err != nil {
		return nil, err
	}

	for _, candidate := range authorizationServerCandidates(remote, probe) {
		var metadata authorizationServerMetadata
		ok, err := d.getJSON(ctx, candidate, &metadata)
		if err != nil {
			return nil, err
		}
		if !ok || metadata.AuthorizationEndpoint == "" || metadata.TokenEndpoint == "" {
			continue
		}
		return buildResult(metadata, probe), nil
	}

	return nil, fmt.Errorf("No valid OAuth metadata found. Enter the OAuth endpoints manually.")
}

func (d *Discoverer) client() *http.Client {
	if d.Client != nil {
		return d.Client
	}
	return &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (d *Discoverer) probeResourceMetadata(ctx context.Context, remote *url.URL, remoteURL string) (*resourceProbe, error) {
	metadataURLs := []string{}
	add := func(candidate string) {
		if candidate == "" {
			return
		}
		for _, existing := range metadataURLs {
			if existing == candidate {
				return
			}
		}
		metadataURLs = append(metadataURLs, candidate)
	}

	challengeURL, err := d.resourceMetadataChallenge(ctx, remoteURL)
	if err != nil {
		return nil, err
	}
	add(challengeURL)
	for _, candidate := range protectedResourceCandidates(remote) {
		add(candidate)
	}

	for _, metadataURL := range metadataURLs {
		var metadata protectedResourceMetadata
		ok, err := d.getJSON(ctx, metadataURL, &metadata)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		return &resourceProbe{
			metadataURL:          metadataURL,
			authorizationServers: filterHTTPURLs(metadata.AuthorizationServers),
			scopes:               cleanScopes(metadata.ScopesSupported),
		}, nil
	}
	return nil, nil
}

func (d *Discoverer) resourceMetadataChallenge(ctx context.Context, remoteURL string) (string, error) {
	if d.Guard != nil {
		if err := d.Guard(ctx, remoteURL); err != nil {
			return "", err
		}
	}
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "discovery-client", "version": "1.0.0"},
		},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, remoteURL, bytes.NewReader(payload))
	if err != nil {
		return "", nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := d.client().Do(req)
	if err != nil {
		return "", nil
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxMetadataBytes))
	if resp.StatusCode != http.StatusUnauthorized {
		return "", nil
	}
	match := resourceMetadataPattern.FindStringSubmatch(resp.Header.Get("WWW-Authenticate"))
	if len(match) < 2 {
		return "", nil
	}
	resolved, err := url.Parse(match[1])
	if err != nil {
		return "", nil
	}
	if !resolved.IsAbs() {
		base, err := url.Parse(remoteURL)
		if err != nil {
			return "", nil
		}
		resolved = base.ResolveReference(resolved)
	}
	return resolved.String(), nil
}

func protectedResourceCandidates(remote *url.URL) []string {
	origin := remote.Scheme + "://" + remote.Host
	path := remote.EscapedPath()
	base := remoteBase(remote)
	candidates := []string{}

	if path != "" && path != "/" {
		candidates = append(candidates,
			origin+"/.well-known/oauth-protected-resource"+path,
			base+"/.well-known/oauth-protected-resource",
		)
	}
	return append(candidates, origin+"/.well-known/oauth-protected-resource")
}

func authorizationServerCandidates(remote *url.URL, probe *resourceProbe) []string {
	origin := remote.Scheme + "://" + remote.Host
	path := remote.EscapedPath()
	base := remoteBase(remote)
	candidates := []string{}
	add := func(candidate string) {
		if candidate == "" {
			return
		}
		for _, existing := range candidates {
			if existing == candidate {
				return
			}
		}
		candidates = append(candidates, candidate)
	}

	if probe != nil {
		add(probe.metadataURL)
	}
	if path != "" && path != "/" {
		add(base + "/.well-known/oauth-authorization-server")
		add(base + "/.well-known/openid-configuration")
		add(origin + "/.well-known/oauth-authorization-server" + path)
		add(origin + "/.well-known/openid-configuration" + path)
	}
	add(origin + "/.well-known/oauth-authorization-server")
	add(origin + "/.well-known/openid-configuration")

	if probe == nil {
		return candidates
	}
	for _, issuerValue := range probe.authorizationServers {
		issuer, err := url.Parse(issuerValue)
		if err != nil || issuer.Host == "" {
			continue
		}
		issuerOrigin := issuer.Scheme + "://" + issuer.Host
		issuerPath := strings.TrimRight(issuer.EscapedPath(), "/")
		issuerBase := strings.TrimRight(issuerValue, "/")
		if issuerPath != "" && issuerPath != "/" {
			add(issuerOrigin + "/.well-known/oauth-authorization-server" + issuerPath)
			add(issuerOrigin + "/.well-known/openid-configuration" + issuerPath)
		}
		add(issuerBase + "/.well-known/oauth-authorization-server")
		add(issuerBase + "/.well-known/openid-configuration")
	}
	return candidates
}

func remoteBase(remote *url.URL) string {
	return remote.Scheme + "://" + remote.Host + strings.TrimRight(remote.EscapedPath(), "/")
}

func (d *Discoverer) getJSON(ctx context.Context, rawURL string, dst any) (bool, error) {
	if d.Guard != nil {
		if err := d.Guard(ctx, rawURL); err != nil {
			return false, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false, nil
	}
	req.Header.Set("Accept", "application/json")
	resp, err := d.client().Do(req)
	if err != nil {
		return false, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes))
	if err != nil {
		return false, nil
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return false, nil
	}
	return true, nil
}

func buildResult(metadata authorizationServerMetadata, probe *resourceProbe) *Result {
	pkce := metadata.CodeChallengeMethodsSupported
	if len(pkce) == 0 {
		pkce = []string{"S256", "plain"}
	}

	scopes := []string{}
	if probe != nil && len(probe.scopes) > 0 {
		scopes = probe.scopes
	} else if len(metadata.ScopesSupported) > 0 {
		scopes = cleanScopes(metadata.ScopesSupported)
	} else {
		scopes = cleanScopes(metadata.Scopes)
	}
	if len(scopes) == 0 {
		scopes = []string{"offline_access"}
	}
	scopes = append(scopes, "")

	revoke := metadata.RevocationEndpoint
	if revoke == "" {
		revoke = metadata.EndSessionEndpoint
	}
	return &Result{
		AuthorizationEndpoint: metadata.AuthorizationEndpoint,
		TokenEndpoint:         metadata.TokenEndpoint,
		RevokeEndpoint:        revoke,
		RegistrationEndpoint:  metadata.RegistrationEndpoint,
		SupportsDCR:           metadata.RegistrationEndpoint != "",
		SupportedPKCEMethods:  pkce,
		DiscoveredScopes:      scopes,
	}
}

func filterHTTPURLs(values []string) []string {
	out := []string{}
	for _, value := range values {
		parsed, err := url.Parse(value)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			continue
		}
		out = append(out, value)
	}
	return out
}

func cleanScopes(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
