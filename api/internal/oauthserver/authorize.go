package oauthserver

import (
	"context"
	"errors"
	"time"
)

// CompleteAuthorization reproduces oauthServer.authorize() for the consent
// submission: it validates the client/redirect URI/PKCE, persists the code and
// returns the success redirect URL (containing code and state).
func (s *Service) CompleteAuthorization(ctx context.Context, req ConsentRequest) (string, *OAuthError) {
	clientID := req.Body["client_id"]
	if clientID == "" {
		return "", newOAuthError("invalid_request", "Missing parameter: `client_id`", 400)
	}
	if !IsVSChar(clientID) {
		return "", newOAuthError("invalid_request", "Invalid parameter: `client_id`", 400)
	}
	redirectURI := req.Body["redirect_uri"]
	if redirectURI != "" && !IsURI(redirectURI) {
		return "", newOAuthError("invalid_request", "Invalid request: `redirect_uri` is not a valid URI", 400)
	}

	client := s.GetClient(ctx, clientID, nil)
	if client == nil {
		return "", newOAuthError("invalid_client", "Invalid client: client credentials are invalid", 400)
	}
	if !containsString(client.Grants, "authorization_code") {
		return "", newOAuthError("unauthorized_client", "Unauthorized client: `grant_type` is invalid", 400)
	}
	if len(client.RedirectURIs) == 0 {
		return "", newOAuthError("invalid_client", "Invalid client: missing client `redirectUri`", 400)
	}
	if redirectURI != "" && !containsString(client.RedirectURIs, redirectURI) {
		return "", newOAuthError("invalid_client", "Invalid client: `redirect_uri` does not match client value", 400)
	}
	effectiveRedirect := redirectURI
	if effectiveRedirect == "" {
		effectiveRedirect = client.RedirectURIs[0]
	}

	state := req.Body["state"]
	if state != "" && !IsVSChar(state) {
		return "", newOAuthError("invalid_request", "Invalid parameter: `state`", 400)
	}

	requested, oerr := parseScope(req.Scope, req.HasScope)
	if oerr != nil {
		return "", oerr
	}
	var validScope []string
	if requested != nil {
		validScope = requested
	} else {
		validScope = []string{}
	}

	code, err := generateKey(s.SigningKey, PrefixAuthorizationCode)
	if err != nil {
		return "", newOAuthError("server_error", err.Error(), 503)
	}
	expiresAt := time.Now().Add(AuthorizationCodeTTL * time.Second)

	challenge := req.Body["code_challenge"]
	method := req.Body["code_challenge_method"]
	if method != "" && method != "S256" && method != "plain" {
		return "", newOAuthError("invalid_request", "Invalid request: transform algorithm '"+method+"' not supported", 400)
	}
	if method == "" {
		method = "plain"
	}

	in := CodeInput{
		AuthorizationCode: code,
		ExpiresAt:         expiresAt,
		RedirectURI:       effectiveRedirect,
		Scope:             joinScope(validScope),
	}
	if challenge != "" {
		in.CodeChallenge = &challenge
		in.CodeChallengeMethod = &method
	}

	if _, err := s.SaveAuthorizationCode(ctx, req.User.ID, client, in); err != nil {
		var noAuth errNoAuthorizationError
		if errors.As(err, &noAuth) {
			// The library tries to read `false.authorizationCode` and raises
			// InvalidArgumentError("Missing parameter: `code`").
			return "", newOAuthError("invalid_argument", "Missing parameter: `code`", 500)
		}
		if s.Log != nil {
			s.Log.Error("oauth: saving authorization code failed", "error", err)
		}
		return "", newOAuthError("server_error", err.Error(), 503)
	}

	params := [][2]string{{"code", code}}
	if state != "" {
		params = append(params, [2]string{"state", state})
	}
	location, err := buildRedirect(effectiveRedirect, params)
	if err != nil {
		return "", newOAuthError("server_error", err.Error(), 503)
	}
	return location, nil
}

func joinScope(scope []string) string {
	if len(scope) == 0 {
		return ""
	}
	out := scope[0]
	for _, item := range scope[1:] {
		out += " " + item
	}
	return out
}
