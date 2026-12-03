package oauthserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mcp-relay/api/internal/security"
)

// OutboundClient is the client used by the test/login/callback flows
// (src/lib/oauth.ts).
type OutboundClient struct {
	AuthorizationEndpoint string
	TokenEndpoint         string
	ClientID              string
	ClientSecret          string
	Scope                 string
	RedirectURI           string
	UsePKCE               bool
	Resource              string

	HTTP *http.Client
}

func (c *OutboundClient) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// jsFormEncode implements the application/x-www-form-urlencoded serializer
// used by URLSearchParams.
func jsFormEncode(s string) string {
	const upperhex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '*', c == '-', c == '.', c == '_':
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			b.WriteByte('%')
			b.WriteByte(upperhex[c>>4])
			b.WriteByte(upperhex[c&0x0f])
		}
	}
	return b.String()
}

func encodePairs(pairs [][2]string) string {
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, jsFormEncode(p[0])+"="+jsFormEncode(p[1]))
	}
	return strings.Join(parts, "&")
}

// CreateAuthorizationRequest builds the provider authorization URL, the state
// and (for PKCE flows) the code verifier.
func (c *OutboundClient) CreateAuthorizationRequest() (authURL, state, codeVerifier string, err error) {
	stateRaw := make([]byte, 16)
	if _, err := rand.Read(stateRaw); err != nil {
		return "", "", "", err
	}
	state = b64(stateRaw)

	var challenge string
	if c.UsePKCE {
		codeVerifier, challenge, err = GeneratePKCE()
		if err != nil {
			return "", "", "", err
		}
	}
	pairs := [][2]string{
		{"response_type", "code"},
		{"client_id", c.ClientID},
		{"redirect_uri", c.RedirectURI},
		{"scope", c.Scope},
		{"state", state},
	}
	if c.Resource != "" {
		pairs = append(pairs, [2]string{"resource", c.Resource})
	}
	if c.UsePKCE {
		pairs = append(pairs,
			[2]string{"code_challenge", challenge},
			[2]string{"code_challenge_method", "S256"})
	}
	return c.AuthorizationEndpoint + "?" + encodePairs(pairs), state, codeVerifier, nil
}

// ExchangeCodeForToken performs the outbound authorization-code exchange.
func (c *OutboundClient) ExchangeCodeForToken(ctx context.Context, code, codeVerifier string) (*OutboundToken, error) {
	pairs := [][2]string{
		{"grant_type", "authorization_code"},
		{"code", code},
		{"redirect_uri", c.RedirectURI},
		{"client_id", c.ClientID},
	}
	if c.ClientSecret != "" {
		pairs = append(pairs, [2]string{"client_secret", c.ClientSecret})
	}
	if codeVerifier != "" {
		pairs = append(pairs, [2]string{"code_verifier", codeVerifier})
	}
	if c.Resource != "" {
		pairs = append(pairs, [2]string{"resource", c.Resource})
	}
	return c.tokenRequest(ctx, pairs, "Token exchange failed")
}

// RefreshAccessToken performs the outbound refresh-token grant.
func (c *OutboundClient) RefreshAccessToken(ctx context.Context, refreshToken string) (*OutboundToken, error) {
	pairs := [][2]string{
		{"grant_type", "refresh_token"},
		{"refresh_token", refreshToken},
		{"client_id", c.ClientID},
	}
	if c.ClientSecret != "" {
		pairs = append(pairs, [2]string{"client_secret", c.ClientSecret})
	}
	token, err := c.tokenRequest(ctx, pairs, "Token refresh failed")
	if err != nil {
		return nil, err
	}
	if token.RefreshToken == "" {
		token.RefreshToken = refreshToken
	}
	return token, nil
}

func (c *OutboundClient) tokenRequest(ctx context.Context, pairs [][2]string, failurePrefix string) (*OutboundToken, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenEndpoint, strings.NewReader(encodePairs(pairs)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s: %s", failurePrefix, string(body))
	}
	contentType := resp.Header.Get("Content-Type")
	data := map[string]any{}
	if strings.Contains(contentType, "application/json") {
		if err := json.Unmarshal(body, &data); err != nil {
			return nil, fmt.Errorf("%s: invalid JSON response", failurePrefix)
		}
	} else {
		values, err := url.ParseQuery(string(body))
		if err != nil {
			return nil, fmt.Errorf("%s: invalid response", failurePrefix)
		}
		for k, v := range values {
			if len(v) > 0 {
				data[k] = v[0]
			}
		}
	}
	if errValue, ok := data["error"].(string); ok && errValue != "" {
		description, _ := data["error_description"].(string)
		if description == "" {
			description = "Unknown error"
		}
		return nil, fmt.Errorf("OAuth error: %s - %s", errValue, description)
	}
	accessToken, _ := data["access_token"].(string)
	if accessToken == "" {
		return nil, errors.New("OAuth response missing access_token field")
	}
	token := &OutboundToken{
		AccessToken: accessToken,
		TokenType:   "Bearer",
	}
	if rt, ok := data["refresh_token"].(string); ok {
		token.RefreshToken = rt
	}
	if tt, ok := data["token_type"].(string); ok && tt != "" {
		token.TokenType = tt
	}
	if sc, ok := data["scope"].(string); ok {
		token.Scope = sc
	}
	expiresIn := int64(3600)
	switch v := data["expires_in"].(type) {
	case float64:
		expiresIn = int64(v)
	case string:
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			expiresIn = n
		}
	}
	token.ExpiresAt = time.Now().UnixMilli() + expiresIn*1000
	return token, nil
}

// PerformDCR registers this server as an OAuth client with an upstream MCP
// server. It returns the credentials; callers persist/audit them.
func (s *Service) PerformDCR(ctx context.Context, meta DCRMetadata, endpoint, serverID, installationID string) (*DCRResult, error) {
	registrationEndpoint := meta.RegistrationEndpoint
	if registrationEndpoint == "" {
		u, err := url.Parse(meta.AuthorizationEndpoint)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("cannot derive registration endpoint")
		}
		registrationEndpoint = u.Scheme + "://" + u.Host + "/register"
	}
	base := s.Config.CORSOrigin
	clientMetadata := map[string]any{
		"redirect_uris":              []string{base + "/api/oauth/callback"},
		"client_name":                "MCP Relay",
		"client_uri":                 base,
		"logo_uri":                   base + "/logo.png",
		"application_type":           "web",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "client_secret_post",
	}
	payload, err := json.Marshal(clientMetadata)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, registrationEndpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("dynamic client registration failed: status %d: %s", resp.StatusCode, string(body))
	}
	var result map[string]any
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("dynamic client registration failed: invalid JSON")
	}
	clientID, _ := result["client_id"].(string)
	if clientID == "" {
		return nil, fmt.Errorf("dynamic client registration failed: missing client_id")
	}
	out := &DCRResult{ClientID: clientID}
	if secret, ok := result["client_secret"].(string); ok && secret != "" {
		out.ClientSecret = secret
		sealed, err := s.SealDCRSecret(secret, serverID, installationID)
		if err != nil {
			return nil, err
		}
		out.EncryptedClientSecret = sealed
	}
	return out, nil
}

// EncryptToken seals an outbound token blob with Iron (IRON_SECRET). The Node
// API seals JSON.stringify(token), i.e. a JSON *string*, so the Go port does
// the same to stay cross-compatible.
func (s *Service) EncryptToken(token any) (string, error) {
	raw, err := json.Marshal(token)
	if err != nil {
		return "", err
	}
	return security.IronSeal(string(raw), s.IronSecret)
}

// DecryptToken unseals an outbound token blob, accepting both the Node
// sealed-string format and legacy object seals.
func (s *Service) DecryptToken(sealed string) (map[string]any, error) {
	var out map[string]any
	if err := security.IronUnsealJSON(sealed, s.IronSecret, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DecryptAuthConfig decrypts auth_config.clientSecret when present. Decryption
// failures keep the encrypted value, matching the original helper.
func (s *Service) DecryptAuthConfig(cfg map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cfg {
		out[k] = v
	}
	encrypted, ok := out["clientSecret"].(string)
	if !ok || encrypted == "" {
		return out
	}
	var plain string
	if err := security.IronUnseal(encrypted, s.IronSecret, &plain); err != nil {
		if s.Log != nil {
			s.Log.Error("oauth: failed to decrypt auth config client secret")
		}
		return out
	}
	out["clientSecret"] = plain
	return out
}
