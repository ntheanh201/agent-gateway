package oauthserver

import (
	"context"
	"encoding/json"
	"time"

	"mcp-relay/api/internal/database"
)

// metaString returns a string metadata value.
func metaString(meta map[string]any, key string) (string, bool) {
	if meta == nil {
		return "", false
	}
	v, ok := meta[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

// metaStringSlice returns a []string metadata value; non-arrays yield nil.
func metaStringSlice(meta map[string]any, key string) []string {
	if meta == nil {
		return nil
	}
	raw, ok := meta[key]
	if !ok || raw == nil {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func decodeMeta(raw []byte) map[string]any {
	meta := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &meta)
	}
	if meta == nil {
		meta = map[string]any{}
	}
	return meta
}

func containsString(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

// GetClient mirrors model.getClient. An empty or nil clientSecret skips secret
// verification entirely (the public-client path used by /authorize).
func (s *Service) GetClient(ctx context.Context, clientID string, clientSecret *string) *Client {
	var (
		internalID string
		rowClient  string
		metaRaw    []byte
		secretsRaw []byte
	)
	err := s.DB.QueryRow(ctx,
		`SELECT id, client_id, meta, secrets FROM oauth_clients WHERE client_id = $1`,
		clientID).Scan(&internalID, &rowClient, &metaRaw, &secretsRaw)
	if err != nil {
		if !database.IsNoRows(err) && s.Log != nil {
			s.Log.Error("oauth: client lookup failed", "error", err)
		}
		return nil
	}
	if clientSecret != nil && *clientSecret != "" {
		parsed, err := parseKey(s.SigningKey, *clientSecret, PrefixClientSecret)
		if err != nil {
			return nil
		}
		var secrets []StoredSecret
		if err := json.Unmarshal(secretsRaw, &secrets); err != nil {
			return nil
		}
		matched := false
		for _, candidate := range secrets {
			if verifyKey(parsed, candidate.ID, candidate.Secret) {
				matched = true
				break
			}
		}
		if !matched {
			return nil
		}
	}
	meta := decodeMeta(metaRaw)
	redirectURIs := metaStringSlice(meta, "redirect_uris")
	if redirectURIs == nil {
		redirectURIs = []string{}
	}
	grants := metaStringSlice(meta, "grant_types")
	if grants == nil {
		grants = []string{"authorization_code"}
	}
	return &Client{
		ID:           rowClient,
		RedirectURIs: redirectURIs,
		Grants:       grants,
		InternalID:   internalID,
		Meta:         meta,
	}
}

// GetClientRecordByClientID fetches client metadata without secret handling.
func (s *Service) GetClientRecordByClientID(ctx context.Context, clientID string) (*ClientRecord, error) {
	var (
		id        string
		rowClient string
		metaRaw   []byte
	)
	err := s.DB.QueryRow(ctx,
		`SELECT id, client_id, meta FROM oauth_clients WHERE client_id = $1`, clientID).
		Scan(&id, &rowClient, &metaRaw)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return &ClientRecord{ID: id, ClientID: rowClient, Meta: decodeMeta(metaRaw)}, nil
}

// UpsertAuthorization writes the consent row (and refreshes granted_at).
func (s *Service) UpsertAuthorization(ctx context.Context, userID, clientInternalID, resourceURI, scope string) error {
	_, err := s.DB.Exec(ctx, `
		INSERT INTO oauth_authorizations (user_id, client_id, resource_uri, scope, granted_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (user_id, client_id, resource_uri) DO UPDATE SET
			scope = EXCLUDED.scope,
			granted_at = NOW()`,
		userID, clientInternalID, resourceURI, scope)
	return err
}

// LatestAuthorizationResource returns the resource_uri of the most recent
// authorization for (user, client). This mirrors the deliberately quirky
// resource binding used by saveAuthorizationCode/saveToken.
func (s *Service) LatestAuthorizationResource(ctx context.Context, userID, clientInternalID string) (string, bool, error) {
	var resource string
	err := s.DB.QueryRow(ctx, `
		SELECT resource_uri FROM oauth_authorizations
		WHERE user_id = $1 AND client_id = $2
		ORDER BY granted_at DESC LIMIT 1`, userID, clientInternalID).Scan(&resource)
	if err != nil {
		if database.IsNoRows(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return resource, true, nil
}

// errNoAuthorization signals that saveAuthorizationCode could not find a
// consent row (the library turns this into invalid_argument).
var errNoAuthorization = errNoAuthorizationError{}

type errNoAuthorizationError struct{}

func (errNoAuthorizationError) Error() string { return "no authorization record found" }

// SaveAuthorizationCode creates the one-time authorization code row.
func (s *Service) SaveAuthorizationCode(ctx context.Context, userID string, client *Client, in CodeInput) (string, error) {
	prepped, err := s.PrepKeyForStorage(in.AuthorizationCode, PrefixAuthorizationCode)
	if err != nil {
		return "", err
	}
	resourceURI, ok, err := s.LatestAuthorizationResource(ctx, userID, client.InternalID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errNoAuthorization
	}
	var challenge any
	var method any
	if in.CodeChallenge != nil && in.CodeChallengeMethod != nil {
		challenge = *in.CodeChallenge
		method = *in.CodeChallengeMethod
	}
	_, err = s.DB.Exec(ctx, `
		INSERT INTO oauth_codes (
			code, code_id, code_secret, client_id, user_id, resource_uri,
			redirect_uri, scope, code_challenge, code_challenge_method, expires_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		in.AuthorizationCode, prepped.ID, prepped.Secret, client.InternalID, userID,
		resourceURI, in.RedirectURI, in.Scope, challenge, method, in.ExpiresAt)
	if err != nil {
		return "", err
	}
	return in.AuthorizationCode, nil
}

// GetAuthorizationCode looks up and verifies a code. It returns nil when the
// code is unknown, used, or fails HMAC verification.
func (s *Service) GetAuthorizationCode(ctx context.Context, code string) *AuthorizationCode {
	parsed, err := parseKey(s.SigningKey, code, PrefixAuthorizationCode)
	if err != nil {
		return nil
	}
	var (
		codeID       *string
		codeSecret   *string
		expiresAt    *time.Time
		redirectURI  *string
		scope        *string
		resourceURI  *string
		clientID     *string
		redirectURIs []byte
		grants       []byte
		internalID   *string
		userID       *string
		username     *string
		email        *string
		challenge    *string
		method       *string
	)
	err = s.DB.QueryRow(ctx, `
		SELECT
			c.code_id, c.code_secret, c.expires_at, c.redirect_uri, c.scope, c.resource_uri,
			cl.client_id, cl.meta -> 'redirect_uris',
			coalesce(cl.meta -> 'grant_types', '["authorization_code"]'::jsonb),
			cl.id, u.id, u.username, u.email,
			c.code_challenge, c.code_challenge_method
		FROM oauth_codes c
		LEFT JOIN users u ON c.user_id = u.id
		LEFT JOIN oauth_clients cl ON c.client_id = cl.id
		WHERE c.code_id = $1 AND c.used_at IS NULL`,
		hexID(parsed.ID)).Scan(
		&codeID, &codeSecret, &expiresAt, &redirectURI, &scope, &resourceURI,
		&clientID, &redirectURIs, &grants, &internalID, &userID, &username, &email,
		&challenge, &method)
	if err != nil {
		if !database.IsNoRows(err) && s.Log != nil {
			s.Log.Error("oauth: authorization code lookup failed", "error", err)
		}
		return nil
	}
	if codeID == nil || codeSecret == nil {
		return nil
	}
	if !verifyKey(parsed, *codeID, *codeSecret) {
		return nil
	}
	result := &AuthorizationCode{
		AuthorizationCode:   code,
		IDHex:               hexID(parsed.ID),
		Scope:               derefString(scope),
		Resource:            derefString(resourceURI),
		RedirectURI:         derefString(redirectURI),
		CodeChallenge:       challenge,
		CodeChallengeMethod: method,
		Client: &Client{
			ID:           derefString(clientID),
			RedirectURIs: decodeStringArray(redirectURIs),
			Grants:       decodeStringArray(grants),
			InternalID:   derefString(internalID),
		},
		User: &User{
			ID:       derefString(userID),
			Username: derefString(username),
			Email:    derefString(email),
		},
	}
	if expiresAt != nil {
		result.ExpiresAt = *expiresAt
	}
	return result
}

// RevokeAuthorizationCode marks the code used and reports whether this call
// performed the transition.
func (s *Service) RevokeAuthorizationCode(ctx context.Context, code string) bool {
	parsed, err := parseKey(s.SigningKey, code, PrefixAuthorizationCode)
	if err != nil {
		return false
	}
	tag, err := s.DB.Exec(ctx,
		`UPDATE oauth_codes SET used_at = NOW() WHERE code_id = $1 AND used_at IS NULL`,
		hexID(parsed.ID))
	if err != nil {
		if s.Log != nil {
			s.Log.Error("oauth: revoking authorization code failed", "error", err)
		}
		return false
	}
	return tag.RowsAffected() > 0
}

// SaveToken inserts a new oauth_tokens row. It returns the resource URI that
// was bound to the token (from the latest authorization row, "" when none).
func (s *Service) SaveToken(ctx context.Context, client *Client, user *User, in SaveTokenInput) (string, error) {
	accessPrepped, err := s.PrepKeyForStorage(in.AccessToken, PrefixAccessToken)
	if err != nil {
		return "", err
	}
	var refreshID, refreshSecret any
	if in.RefreshToken != "" {
		refreshPrepped, err := s.PrepKeyForStorage(in.RefreshToken, PrefixRefreshToken)
		if err != nil {
			return "", err
		}
		refreshID = refreshPrepped.ID
		refreshSecret = refreshPrepped.Secret
	}
	resourceURI, _, err := s.LatestAuthorizationResource(ctx, user.ID, client.InternalID)
	if err != nil {
		return "", err
	}
	var refreshToken any
	if in.RefreshToken != "" {
		refreshToken = in.RefreshToken
	}
	_, err = s.DB.Exec(ctx, `
		INSERT INTO oauth_tokens (
			access_token, refresh_token, token_type, client_id, user_id, resource_uri,
			scope, access_token_expires_at, refresh_token_expires_at,
			token_id, token_secret, refresh_token_id, refresh_token_secret
		) VALUES ($1, $2, 'Bearer', $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		in.AccessToken, refreshToken, client.InternalID, user.ID, resourceURI,
		in.Scope, in.AccessTokenExpiresAt, in.RefreshTokenExpiresAt,
		accessPrepped.ID, accessPrepped.Secret, refreshID, refreshSecret)
	if err != nil {
		return "", err
	}
	return resourceURI, nil
}

// GetAccessToken validates a mcprelay_at_ token. It deliberately does not check
// expiry: the Node.js resource server accepts expired access tokens.
func (s *Service) GetAccessToken(ctx context.Context, token string) *TokenData {
	parsed, err := parseKey(s.SigningKey, token, PrefixAccessToken)
	if err != nil {
		return nil
	}
	var (
		tokenSecret  *string
		scope        *string
		expiresAt    *time.Time
		revokedAt    *time.Time
		resourceURI  *string
		clientID     *string
		redirectURIs []byte
		grants       []byte
		userID       *string
		username     *string
		email        *string
	)
	err = s.DB.QueryRow(ctx, `
		SELECT
			t.token_secret, t.scope, t.access_token_expires_at, t.revoked_at, t.resource_uri,
			c.client_id, c.meta -> 'redirect_uris',
			coalesce(c.meta -> 'grant_types', '["authorization_code"]'::jsonb),
			u.id, u.username, u.email
		FROM oauth_tokens t
		LEFT JOIN oauth_clients c ON t.client_id = c.id
		LEFT JOIN users u ON t.user_id = u.id
		WHERE t.token_id = $1 AND t.revoked_at IS NULL`,
		hexID(parsed.ID)).Scan(
		&tokenSecret, &scope, &expiresAt, &revokedAt, &resourceURI,
		&clientID, &redirectURIs, &grants, &userID, &username, &email)
	if err != nil {
		if !database.IsNoRows(err) && s.Log != nil {
			s.Log.Error("oauth: access token lookup failed", "error", err)
		}
		return nil
	}
	if tokenSecret == nil || !verifyKey(parsed, hexID(parsed.ID), *tokenSecret) {
		return nil
	}
	return &TokenData{
		AccessToken:          token,
		AccessTokenExpiresAt: expiresAt,
		Scope:                derefString(scope),
		Client: &Client{
			ID:           derefString(clientID),
			RedirectURIs: decodeStringArray(redirectURIs),
			Grants:       decodeStringArray(grants),
		},
		User: &User{
			ID:       derefString(userID),
			Username: derefString(username),
			Email:    derefString(email),
		},
		Resource: derefString(resourceURI),
	}
}

// GetRefreshToken validates a mcprelay_rt_ token.
func (s *Service) GetRefreshToken(ctx context.Context, token string) *TokenData {
	parsed, err := parseKey(s.SigningKey, token, PrefixRefreshToken)
	if err != nil {
		return nil
	}
	var (
		tokenSecret  *string
		scope        *string
		expiresAt    *time.Time
		clientID     *string
		redirectURIs []byte
		grants       []byte
		internalID   *string
		userID       *string
		username     *string
		email        *string
	)
	err = s.DB.QueryRow(ctx, `
		SELECT
			t.refresh_token_secret, t.scope, t.refresh_token_expires_at,
			c.client_id, c.meta -> 'redirect_uris',
			coalesce(c.meta -> 'grant_types', '["authorization_code"]'::jsonb),
			c.id, u.id, u.username, u.email
		FROM oauth_tokens t
		LEFT JOIN oauth_clients c ON t.client_id = c.id
		LEFT JOIN users u ON t.user_id = u.id
		WHERE t.refresh_token_id = $1 AND t.revoked_at IS NULL`,
		hexID(parsed.ID)).Scan(
		&tokenSecret, &scope, &expiresAt,
		&clientID, &redirectURIs, &grants, &internalID, &userID, &username, &email)
	if err != nil {
		if !database.IsNoRows(err) && s.Log != nil {
			s.Log.Error("oauth: refresh token lookup failed", "error", err)
		}
		return nil
	}
	if tokenSecret == nil || !verifyKey(parsed, hexID(parsed.ID), *tokenSecret) {
		return nil
	}
	return &TokenData{
		RefreshToken:          token,
		RefreshTokenExpiresAt: expiresAt,
		Scope:                 derefString(scope),
		Client: &Client{
			ID:           derefString(clientID),
			RedirectURIs: decodeStringArray(redirectURIs),
			Grants:       decodeStringArray(grants),
			InternalID:   derefString(internalID),
		},
		User: &User{
			ID:       derefString(userID),
			Username: derefString(username),
			Email:    derefString(email),
		},
	}
}

// RevokeRefreshTokenRow marks the token row owning refreshToken as revoked.
func (s *Service) RevokeRefreshTokenRow(ctx context.Context, refreshToken string) bool {
	parsed, err := parseKey(s.SigningKey, refreshToken, PrefixRefreshToken)
	if err != nil {
		return false
	}
	tag, err := s.DB.Exec(ctx,
		`UPDATE oauth_tokens SET revoked_at = NOW() WHERE refresh_token_id = $1 AND revoked_at IS NULL`,
		hexID(parsed.ID))
	if err != nil {
		if s.Log != nil {
			s.Log.Error("oauth: revoking refresh token failed", "error", err)
		}
		return false
	}
	return tag.RowsAffected() > 0
}

// RevokeAccessTokenRow marks the token row owning accessToken as revoked.
func (s *Service) RevokeAccessTokenRow(ctx context.Context, accessToken string) bool {
	parsed, err := parseKey(s.SigningKey, accessToken, PrefixAccessToken)
	if err != nil {
		return false
	}
	tag, err := s.DB.Exec(ctx,
		`UPDATE oauth_tokens SET revoked_at = NOW() WHERE token_id = $1 AND revoked_at IS NULL`,
		hexID(parsed.ID))
	if err != nil {
		if s.Log != nil {
			s.Log.Error("oauth: revoking access token failed", "error", err)
		}
		return false
	}
	return tag.RowsAffected() > 0
}

// RevokeTokenForClient revokes an access/refresh token scoped to a client_id
// string, matching the UPDATE ... FROM join in oauthServerRevokeToken.
func (s *Service) RevokeTokenForClient(ctx context.Context, token, tokenField, clientID string) error {
	parsed, prefix, err := s.parseAnyToken(token)
	if err != nil {
		return err
	}
	if tokenField == "" {
		if prefix == PrefixRefreshToken {
			tokenField = "refresh_token_id"
		} else {
			tokenField = "token_id"
		}
	}
	_, err = s.DB.Exec(ctx, `
		UPDATE oauth_tokens t
		SET revoked_at = NOW()
		FROM oauth_clients c
		WHERE t.client_id = c.id
			AND t.`+tokenField+` = $1
			AND c.client_id = $2
			AND t.revoked_at IS NULL`, hexID(parsed.ID), clientID)
	return err
}

func (s *Service) parseAnyToken(token string) (*ParsedKey, string, error) {
	prefix := ""
	switch {
	case KeyHasPrefix(token, PrefixRefreshToken):
		prefix = PrefixRefreshToken
	case KeyHasPrefix(token, PrefixAccessToken):
		prefix = PrefixAccessToken
	default:
		return nil, "", errKey
	}
	parsed, err := parseKey(s.SigningKey, token, prefix)
	if err != nil {
		return nil, "", err
	}
	return parsed, prefix, nil
}

func hexID(id []byte) string {
	const hexdigits = "0123456789abcdef"
	out := make([]byte, len(id)*2)
	for i, b := range id {
		out[i*2] = hexdigits[b>>4]
		out[i*2+1] = hexdigits[b&0x0f]
	}
	return string(out)
}

func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func decodeStringArray(raw []byte) []string {
	if len(raw) == 0 {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return []string{}
	}
	return out
}
