// Package oidc wraps OIDC discovery and the authorisation-code flow.
package oidc

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Client is a lazily-discovered OIDC client.
type Client struct {
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Insecure     bool

	mu       sync.Mutex
	provider *oidc.Provider
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
	err      error
	loaded   bool
}

// New builds a client; discovery happens on first use.
func New(issuer, clientID, clientSecret, redirectURL string, insecure bool) *Client {
	return &Client{
		IssuerURL:    issuer,
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		Insecure:     insecure,
	}
}

// Load performs discovery once and caches the result (including failures,
// matching the lazy and non-retrying getOidcClient helper).
func (c *Client) Load(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded {
		return c.err
	}
	c.loaded = true

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	provider, err := oidc.NewProvider(ctx, c.IssuerURL)
	if err != nil {
		c.err = fmt.Errorf("oidc discovery: %w", err)
		return c.err
	}
	c.provider = provider
	c.oauth = &oauth2.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  c.RedirectURL,
		Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
	}
	c.verifier = provider.Verifier(&oidc.Config{ClientID: c.ClientID})
	return nil
}

// AuthCodeURL builds the provider authorisation URL.
func (c *Client) AuthCodeURL(state, nonce, codeChallenge string) (string, error) {
	if c.oauth == nil {
		return "", fmt.Errorf("oidc client not loaded")
	}
	return c.oauth.AuthCodeURL(state,
		oauth2.SetAuthURLParam("nonce", nonce),
		oauth2.SetAuthURLParam("code_challenge", codeChallenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	), nil
}

// Tokens is the subset of token data stored on the session and in the DB.
type Tokens struct {
	AccessToken  string
	RefreshToken string
	IDToken      string
	ExpiresAt    int64
	Claims       map[string]any
}

// Exchange completes the authorisation-code flow with PKCE and nonce checks.
func (c *Client) Exchange(ctx context.Context, code, codeVerifier, nonce string) (*Tokens, error) {
	if c.oauth == nil || c.verifier == nil {
		return nil, fmt.Errorf("oidc client not loaded")
	}
	tok, err := c.oauth.Exchange(ctx, code, oauth2.SetAuthURLParam("code_verifier", codeVerifier))
	if err != nil {
		return nil, fmt.Errorf("token exchange: %w", err)
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		return nil, fmt.Errorf("ID token is required but not present")
	}
	idToken, err := c.verifier.Verify(ctx, rawID)
	if err != nil {
		return nil, fmt.Errorf("verify id token: %w", err)
	}
	if nonce != "" && idToken.Nonce != nonce {
		return nil, fmt.Errorf("nonce mismatch")
	}
	claims := map[string]any{}
	_ = idToken.Claims(&claims)
	return &Tokens{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		IDToken:      rawID,
		ExpiresAt:    tok.Expiry.Unix(),
		Claims:       claims,
	}, nil
}

// Refresh performs a refresh-token grant.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (*Tokens, error) {
	if c.oauth == nil {
		return nil, fmt.Errorf("oidc client not loaded")
	}
	src := c.oauth.TokenSource(ctx, &oauth2.Token{RefreshToken: refreshToken})
	tok, err := src.Token()
	if err != nil {
		return nil, err
	}
	rawID, _ := tok.Extra("id_token").(string)
	expires := tok.Expiry.Unix()
	if tok.Expiry.IsZero() {
		expires = 0
	}
	return &Tokens{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		IDToken:      rawID,
		ExpiresAt:    expires,
	}, nil
}

// UserInfo fetches the userinfo endpoint using the access token.
func (c *Client) UserInfo(ctx context.Context, accessToken string) (map[string]any, error) {
	if c.provider == nil {
		return nil, fmt.Errorf("oidc client not loaded")
	}
	ui, err := c.provider.UserInfo(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: accessToken}))
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := ui.Claims(&out); err != nil {
		return nil, err
	}
	if _, ok := out["sub"]; !ok {
		out["sub"] = ui.Subject
	}
	return out, nil
}

// EndSessionURL builds the provider logout URL.
func (c *Client) EndSessionURL(idTokenHint, postLogoutRedirect string) string {
	if c.provider == nil {
		return ""
	}
	var claims struct {
		EndSessionEndpoint string `json:"end_session_endpoint"`
	}
	if err := c.provider.Claims(&claims); err != nil || claims.EndSessionEndpoint == "" {
		return ""
	}
	u, err := url.Parse(claims.EndSessionEndpoint)
	if err != nil {
		return ""
	}
	q := u.Query()
	q.Set("id_token_hint", idTokenHint)
	q.Set("post_logout_redirect_uri", postLogoutRedirect)
	u.RawQuery = q.Encode()
	return u.String()
}

// Provider exposes the discovered provider (tests only).
func (c *Client) Provider() *oidc.Provider { return c.provider }
