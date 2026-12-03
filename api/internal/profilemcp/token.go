package profilemcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/mcpclient"
	"mcp-relay/api/internal/security"
)

// OAuthToken is the sealed upstream token payload (camelCase, epoch millis).
type OAuthToken struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken,omitempty"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
	TokenType    string `json:"tokenType,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

const refreshBufferMillis = 5 * 60 * 1000

// validAccessToken decrypts the row's stored token and refreshes it when it is
// within five minutes of expiry. Any failure yields "" (the server is skipped).
func (s *Session) validAccessToken(ctx context.Context, row serverRow) string {
	if row.EncryptedToken == nil || *row.EncryptedToken == "" || row.AuthType != "oauth" {
		return ""
	}
	token := OAuthToken{}
	if err := security.IronUnsealJSON(*row.EncryptedToken, s.Config.IronSecret, &token); err != nil {
		if s.Log != nil {
			s.Log.Error("failed to decrypt OAuth token", "installation", row.InstallationName, "error", err)
		}
		return ""
	}

	now := time.Now().UnixMilli()
	expired := token.ExpiresAt != 0 && token.ExpiresAt-refreshBufferMillis < now
	if !expired {
		return token.AccessToken
	}
	if token.RefreshToken == "" {
		if s.Log != nil {
			s.Log.Error("access token expired but no refresh token available",
				"installation", row.InstallationName, "server", row.ServerName)
		}
		return ""
	}
	if row.DCRClient == nil {
		if s.Log != nil {
			s.Log.Error("no DCR client credentials found for OAuth token refresh",
				"installation", row.InstallationName, "server", row.ServerName)
		}
		return ""
	}

	clientID, _ := row.DCRClient["client_id"].(string)
	clientSecret := ""
	if encrypted, _ := row.DCRClient["encrypted_client_secret"].(string); encrypted != "" {
		key := InstallationKey(s.Config.IronSecret, row.InstallationID)
		secret, err := mcpclient.UnsealStringWithKey(encrypted, key)
		if err != nil {
			if s.Log != nil {
				s.Log.Error("failed to decrypt DCR client secret", "installation", row.InstallationName, "error", err)
			}
			return ""
		}
		clientSecret = secret
	}

	var authRaw []byte
	if err := s.DB.QueryRow(ctx, `SELECT auth_config FROM mcp_servers WHERE id = $1`, row.ServerID).Scan(&authRaw); err != nil {
		if s.Log != nil {
			s.Log.Error("server not found for token refresh", "server", row.ServerName, "error", err)
		}
		return ""
	}
	authConfig := decodeObject(authRaw)
	authConfig = decryptAuthConfig(s.Config, authConfig)

	oc := &oauthClient{
		clientID:     clientID,
		clientSecret: clientSecret,
	}
	if s.Mode == ModeClient {
		oc.authorizationEndpoint, _ = authConfig["authorizationEndpoint"].(string)
		oc.tokenEndpoint, _ = authConfig["tokenEndpoint"].(string)
		oc.scope, _ = authConfig["scope"].(string)
		if oc.scope == "" {
			oc.scope = "mcp"
		}
		oc.redirectURI, _ = authConfig["redirectUri"].(string)
		oc.usePKCE, _ = authConfig["usePKCE"].(bool)
		oc.resource, _ = authConfig["resource"].(string)
	} else {
		oc.authorizationEndpoint = firstString(authConfig, "authorizationUrl", "authorizationEndpoint")
		oc.tokenEndpoint = firstString(authConfig, "tokenUrl", "tokenEndpoint")
		oc.scope = "openid profile"
		oc.redirectURI = "http://localhost:3000/oauth/callback"
		oc.usePKCE = false
	}

	newToken, err := oc.refreshAccessToken(ctx, token.RefreshToken)
	if err != nil {
		if s.Log != nil {
			s.Log.Error("failed to refresh OAuth token", "installation", row.InstallationName, "server", row.ServerName, "error", err)
		}
		return ""
	}

	rawToken, err := json.Marshal(newToken)
	if err != nil {
		return ""
	}
	sealed, err := security.IronSeal(string(rawToken), s.Config.IronSecret)
	if err != nil {
		return ""
	}
	if _, err := s.DB.Exec(ctx, `
		UPDATE mcp_oauth_tokens
		   SET encrypted_token = $1, modified_at = NOW()
		 WHERE server_id = $2 AND user_id = $3`,
		sealed, row.ServerID, s.UserID); err != nil {
		if s.Log != nil {
			s.Log.Error("failed to persist refreshed OAuth token", "installation", row.InstallationName, "error", err)
		}
	}
	return newToken.AccessToken
}

func firstString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// decryptAuthConfig mirrors src/lib/encryption.ts decryptAuthConfig: on failure
// the sealed client secret is kept as-is.
func decryptAuthConfig(cfg *config.Config, raw map[string]any) map[string]any {
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		out[k] = v
	}
	secret, _ := out["clientSecret"].(string)
	if secret == "" {
		return out
	}
	var plain string
	if err := security.IronUnseal(secret, cfg.IronSecret, &plain); err == nil {
		out["clientSecret"] = plain
	}
	return out
}

// oauthClient is the refresh-only subset of src/lib/oauth.ts.
type oauthClient struct {
	authorizationEndpoint string
	tokenEndpoint         string
	clientID              string
	clientSecret          string
	scope                 string
	redirectURI           string
	usePKCE               bool
	resource              string
}

func (c *oauthClient) refreshAccessToken(ctx context.Context, refreshToken string) (*OAuthToken, error) {
	pairs := [][2]string{
		{"grant_type", "refresh_token"},
		{"refresh_token", refreshToken},
		{"client_id", c.clientID},
	}
	if c.clientSecret != "" {
		pairs = append(pairs, [2]string{"client_secret", c.clientSecret})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenEndpoint, strings.NewReader(encodeForm(pairs)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("Token refresh failed: %s", strings.TrimSpace(string(body)))
	}

	values := map[string]string{}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			return nil, err
		}
		for k, v := range decoded {
			if str, ok := v.(string); ok {
				values[k] = str
			}
		}
	} else {
		parsed, err := url.ParseQuery(string(body))
		if err != nil {
			return nil, err
		}
		for k, v := range parsed {
			if len(v) > 0 {
				values[k] = v[0]
			}
		}
	}

	token := &OAuthToken{
		AccessToken:  values["access_token"],
		RefreshToken: values["refresh_token"],
		TokenType:    values["token_type"],
		Scope:        values["scope"],
	}
	if token.RefreshToken == "" {
		token.RefreshToken = refreshToken
	}
	if token.TokenType == "" {
		token.TokenType = "Bearer"
	}
	expiresIn := int64(3600)
	if raw := values["expires_in"]; raw != "" {
		var n int64
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
			expiresIn = n
		}
	}
	token.ExpiresAt = time.Now().UnixMilli() + expiresIn*1000
	return token, nil
}

func encodeForm(pairs [][2]string) string {
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(p[0]))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(p[1]))
	}
	return b.String()
}
