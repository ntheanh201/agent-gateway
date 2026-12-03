package oauthserver

import (
	"context"
	"encoding/base64"
	"mime"
	"regexp"
	"strings"
	"time"
)

var reBasicAuth = regexp.MustCompile(`(?i)^ *Basic +([^\s]+) *$`)

// parseBasicAuth decodes an HTTP Basic header the same way the basic-auth
// package does (name/pass split at the first colon; pass is undefined when the
// colon is missing).
func parseBasicAuth(header string) (string, *string, bool) {
	m := reBasicAuth.FindStringSubmatch(header)
	if m == nil {
		return "", nil, false
	}
	var decoded []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if decoded, err = enc.DecodeString(m[1]); err == nil {
			break
		}
	}
	if err != nil {
		decoded = []byte{}
	}
	parts := strings.Split(string(decoded), ":")
	if len(parts) > 1 {
		secret := parts[1]
		return parts[0], &secret, true
	}
	return parts[0], nil, true
}

func isFormContentType(contentType string) bool {
	if contentType == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return mediaType == "application/x-www-form-urlencoded"
}

func (s *Service) getClientCredentials(req TokenRequest) (string, *string, *OAuthError) {
	if id, secret, ok := parseBasicAuth(req.Authorization); ok {
		return id, secret, nil
	}
	clientID := req.Body["client_id"]
	clientSecret := req.Body["client_secret"]
	if clientID != "" && clientSecret != "" {
		return clientID, &clientSecret, nil
	}
	isPKCE := req.Body["grant_type"] == "authorization_code" && req.Body["code_verifier"] != ""
	if isPKCE && clientID != "" {
		return clientID, nil, nil
	}
	return "", nil, newOAuthError("invalid_client", "Invalid client: cannot retrieve client credentials", 400)
}

// Token implements POST /api/oauth/token.
func (s *Service) Token(ctx context.Context, req TokenRequest) (*TokenResponse, *OAuthError) {
	if req.Method != "" && req.Method != "POST" {
		return nil, newOAuthError("invalid_request", "Invalid request: method must be POST", 400)
	}
	if !isFormContentType(req.ContentType) {
		return nil, newOAuthError("invalid_request", "Invalid request: content must be application/x-www-form-urlencoded", 400)
	}

	clientID, clientSecret, oerr := s.getClientCredentials(req)
	if oerr != nil {
		return nil, oerr
	}
	if clientID == "" {
		return nil, newOAuthError("invalid_request", "Missing parameter: `client_id`", 400)
	}
	grantType := req.Body["grant_type"]
	isPKCE := grantType == "authorization_code" && req.Body["code_verifier"] != ""
	if clientSecret == nil && !isPKCE {
		return nil, newOAuthError("invalid_request", "Missing parameter: `client_secret`", 400)
	}
	if !IsVSChar(clientID) {
		return nil, newOAuthError("invalid_request", "Invalid parameter: `client_id`", 400)
	}
	if clientSecret != nil && !IsVSChar(*clientSecret) {
		return nil, newOAuthError("invalid_request", "Invalid parameter: `client_secret`", 400)
	}

	client := s.GetClient(ctx, clientID, clientSecret)
	if client == nil {
		status := 400
		if req.Authorization != "" {
			status = 401
		}
		return nil, newOAuthError("invalid_client", "Invalid client: client is invalid", status)
	}

	if grantType == "" {
		return nil, newOAuthError("invalid_request", "Missing parameter: `grant_type`", 400)
	}
	if !IsNChar(grantType) && !IsURI(grantType) {
		return nil, newOAuthError("invalid_request", "Invalid parameter: `grant_type`", 400)
	}
	switch grantType {
	case "authorization_code", "refresh_token", "client_credentials", "password":
	default:
		return nil, newOAuthError("unsupported_grant_type", "Unsupported grant type: `grant_type` is invalid", 400)
	}
	if !containsString(client.Grants, grantType) {
		return nil, newOAuthError("unauthorized_client", "Unauthorized client: `grant_type` is invalid", 400)
	}

	switch grantType {
	case "client_credentials":
		return nil, newOAuthError("invalid_argument", "Invalid argument: model does not implement `getUserFromClient()`", 500)
	case "password":
		return nil, newOAuthError("invalid_argument", "Invalid argument: model does not implement `getUser()`", 500)
	case "authorization_code":
		return s.authorizationCodeGrant(ctx, req, client)
	case "refresh_token":
		return s.refreshTokenGrant(ctx, req, client)
	}
	return nil, newOAuthError("unsupported_grant_type", "Unsupported grant type: `grant_type` is invalid", 400)
}

func (s *Service) authorizationCodeGrant(ctx context.Context, req TokenRequest, client *Client) (*TokenResponse, *OAuthError) {
	codeValue := req.Body["code"]
	if codeValue == "" {
		return nil, newOAuthError("invalid_request", "Missing parameter: `code`", 400)
	}
	if !IsVSChar(codeValue) {
		return nil, newOAuthError("invalid_request", "Invalid parameter: `code`", 400)
	}
	code := s.GetAuthorizationCode(ctx, codeValue)
	if code == nil {
		return nil, newOAuthError("invalid_grant", "Invalid grant: authorization code is invalid", 400)
	}
	if code.Client == nil {
		return nil, newOAuthError("server_error", "Server error: `getAuthorizationCode()` did not return a `client` object", 503)
	}
	if code.User == nil {
		return nil, newOAuthError("server_error", "Server error: `getAuthorizationCode()` did not return a `user` object", 503)
	}
	if code.Client.ID != client.ID {
		return nil, newOAuthError("invalid_grant", "Invalid grant: authorization code is invalid", 400)
	}
	if code.ExpiresAt.IsZero() {
		return nil, newOAuthError("server_error", "Server error: `expiresAt` must be a Date instance", 503)
	}
	if code.ExpiresAt.Before(time.Now()) {
		return nil, newOAuthError("invalid_grant", "Invalid grant: authorization code has expired", 400)
	}
	if code.RedirectURI != "" && !IsURI(code.RedirectURI) {
		return nil, newOAuthError("invalid_grant", "Invalid grant: `redirect_uri` is not a valid URI", 400)
	}

	verifier := req.Body["code_verifier"]
	if code.CodeChallenge != nil {
		if verifier == "" {
			return nil, newOAuthError("invalid_grant", "Missing parameter: `code_verifier`", 400)
		}
		method := ""
		if code.CodeChallengeMethod != nil {
			method = *code.CodeChallengeMethod
		}
		hash, ok := pkceHash(method, verifier)
		if !ok {
			return nil, newOAuthError("server_error", "Server error: `getAuthorizationCode()` did not return a valid `codeChallengeMethod` property", 503)
		}
		if *code.CodeChallenge != hash {
			return nil, newOAuthError("invalid_grant", "Invalid grant: code verifier is invalid", 400)
		}
	} else if verifier != "" {
		return nil, newOAuthError("invalid_grant", "Invalid grant: code verifier is invalid", 400)
	}

	if !s.RevokeAuthorizationCode(ctx, codeValue) {
		return nil, newOAuthError("invalid_grant", "Invalid grant: authorization code is invalid", 400)
	}

	if code.RedirectURI != "" {
		redirectURI := req.Body["redirect_uri"]
		if redirectURI == "" {
			redirectURI = req.Query["redirect_uri"]
		}
		if !IsURI(redirectURI) {
			return nil, newOAuthError("invalid_request", "Invalid request: `redirect_uri` is not a valid URI", 400)
		}
		if redirectURI != code.RedirectURI {
			return nil, newOAuthError("invalid_request", "Invalid request: `redirect_uri` is invalid", 400)
		}
	}

	scope := validateScope(code.Scope)
	return s.issueToken(ctx, client, code.User, scope)
}

func (s *Service) refreshTokenGrant(ctx context.Context, req TokenRequest, client *Client) (*TokenResponse, *OAuthError) {
	refreshValue := req.Body["refresh_token"]
	if refreshValue == "" {
		return nil, newOAuthError("invalid_request", "Missing parameter: `refresh_token`", 400)
	}
	if !IsVSChar(refreshValue) {
		return nil, newOAuthError("invalid_request", "Invalid parameter: `refresh_token`", 400)
	}
	token := s.GetRefreshToken(ctx, refreshValue)
	if token == nil {
		return nil, newOAuthError("invalid_grant", "Invalid grant: refresh token is invalid", 400)
	}
	if token.Client == nil {
		return nil, newOAuthError("server_error", "Server error: `getRefreshToken()` did not return a `client` object", 503)
	}
	if token.User == nil {
		return nil, newOAuthError("server_error", "Server error: `getRefreshToken()` did not return a `user` object", 503)
	}
	if token.Client.ID != client.ID {
		return nil, newOAuthError("invalid_grant", "Invalid grant: refresh token was issued to another client", 400)
	}
	if token.RefreshTokenExpiresAt != nil && token.RefreshTokenExpiresAt.Before(time.Now()) {
		return nil, newOAuthError("invalid_grant", "Invalid grant: refresh token has expired", 400)
	}
	if !s.RevokeRefreshTokenRow(ctx, refreshValue) {
		return nil, newOAuthError("invalid_grant", "Invalid grant: refresh token is invalid or could not be revoked", 400)
	}

	rawScope, hasScope := req.Body["scope"]
	requested, oerr := parseScope(rawScope, hasScope)
	if oerr != nil {
		return nil, oerr
	}
	original := token.Scope
	var scope any
	switch {
	case original == "" && requested == nil:
		scope = nil
	case original == "" && requested != nil:
		return nil, newOAuthError("invalid_scope", "Invalid scope: Unable to add extra scopes", 400)
	case requested == nil:
		scope = original
	default:
		for _, item := range requested {
			if !strings.Contains(original, item) {
				return nil, newOAuthError("invalid_scope", "Invalid scope: Unable to add extra scopes", 400)
			}
		}
		scope = requested
	}
	return s.issueToken(ctx, client, token.User, scope)
}

// issueToken generates a token pair, persists it and builds the response body.
func (s *Service) issueToken(ctx context.Context, client *Client, user *User, scope any) (*TokenResponse, *OAuthError) {
	accessToken, err := generateKey(s.SigningKey, PrefixAccessToken)
	if err != nil {
		return nil, newOAuthError("server_error", err.Error(), 503)
	}
	refreshToken, err := generateKey(s.SigningKey, PrefixRefreshToken)
	if err != nil {
		return nil, newOAuthError("server_error", err.Error(), 503)
	}
	now := time.Now()
	accessExpiresAt := now.Add(AccessTokenLifetime * time.Second)
	refreshExpiresAt := now.Add(RefreshTokenLifetime * time.Second)

	scopeString := ""
	switch v := scope.(type) {
	case []string:
		scopeString = strings.Join(v, " ")
	case string:
		scopeString = v
	}

	if _, err := s.SaveToken(ctx, client, user, SaveTokenInput{
		AccessToken:           accessToken,
		RefreshToken:          refreshToken,
		UserID:                user.ID,
		ClientInternalID:      client.InternalID,
		Scope:                 scopeString,
		AccessTokenExpiresAt:  accessExpiresAt,
		RefreshTokenExpiresAt: refreshExpiresAt,
	}); err != nil {
		if s.Log != nil {
			s.Log.Error("oauth: saving token failed", "error", err)
		}
		// model.saveToken returning false surfaces as invalid_argument.
		return nil, newOAuthError("invalid_argument", "Missing parameter: `accessToken`", 500)
	}

	expiresIn := int(time.Until(accessExpiresAt).Seconds())
	if expiresIn < 0 {
		expiresIn = 0
	}
	resp := &TokenResponse{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expiresIn,
		RefreshToken: refreshToken,
	}
	switch v := scope.(type) {
	case []string:
		joined := strings.Join(v, " ")
		resp.Scope = &joined
	case string:
		// Deliberate deviation from the Node.js bug: a non-empty granted scope
		// is returned space-joined instead of raising 503.
		value := v
		resp.Scope = &value
	}
	return resp, nil
}

func pkceHash(method, verifier string) (string, bool) {
	switch method {
	case "plain":
		return verifier, true
	case "S256":
		return pkceChallenge(verifier), true
	}
	return "", false
}

// Revoke implements POST /api/oauth/revoke (RFC 7009, custom implementation).
func (s *Service) Revoke(ctx context.Context, req RevokeRequest) *OAuthError {
	clientID := ""
	var clientSecret *string
	if id, secret, ok := parseBasicAuth(req.Authorization); ok {
		clientID, clientSecret = id, secret
	} else if bodyID := req.Body["client_id"]; bodyID != "" {
		clientID = bodyID
		if secret, ok := req.Body["client_secret"]; ok {
			clientSecret = &secret
		}
	}
	if clientID == "" {
		return newOAuthError("invalid_client", "Client authentication required", 401)
	}
	token := req.Body["token"]
	if token == "" {
		return newOAuthError("invalid_request", "Missing token parameter", 400)
	}
	client := s.GetClient(ctx, clientID, clientSecret)
	if client == nil {
		return newOAuthError("invalid_client", "Client authentication failed", 401)
	}
	// Unknown token types, parse failures and database errors are swallowed and
	// still answer 200 {}.
	if KeyHasPrefix(token, PrefixRefreshToken) {
		_ = s.RevokeTokenForClient(ctx, token, "refresh_token_id", client.ID)
	} else if KeyHasPrefix(token, PrefixAccessToken) {
		_ = s.RevokeTokenForClient(ctx, token, "token_id", client.ID)
	}
	return nil
}
