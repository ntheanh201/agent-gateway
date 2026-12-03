package oauthserver

import (
	"time"
)

// OAuthError is an RFC 6749 error with the HTTP status the original adapter
// would produce. Name becomes "error" and Message becomes "error_description".
type OAuthError struct {
	Name    string
	Message string
	Status  int
}

func (e *OAuthError) Error() string { return e.Name + ": " + e.Message }

func newOAuthError(name, message string, status int) *OAuthError {
	return &OAuthError{Name: name, Message: message, Status: status}
}

// Client is the library-facing client shape (model.getClient result).
type Client struct {
	ID           string         `json:"id"`           // the mcprelay_ci_ string
	RedirectURIs []string       `json:"redirectUris"` // meta.redirect_uris || []
	Grants       []string       `json:"grants"`       // meta.grant_types || ["authorization_code"]
	InternalID   string         `json:"_internal_id"` // oauth_clients.id uuid
	Meta         map[string]any `json:"-"`            // raw metadata for handlers
}

// User is the minimal user object returned by the model.
type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email"`
}

// TokenData is a validated access token (model.getAccessToken result).
type TokenData struct {
	AccessToken           string
	AccessTokenExpiresAt  *time.Time
	RefreshToken          string
	RefreshTokenExpiresAt *time.Time
	Scope                 string
	Client                *Client
	User                  *User
	Resource              string
}

// AuthorizationCode is a stored authorization code (model.getAuthorizationCode).
type AuthorizationCode struct {
	AuthorizationCode   string
	IDHex               string
	ExpiresAt           time.Time
	RedirectURI         string
	Scope               string
	CodeChallenge       *string
	CodeChallengeMethod *string
	Client              *Client
	User                *User
	Resource            string
}

// TokenRequest is the HTTP-level input of the token endpoint.
type TokenRequest struct {
	Method        string
	ContentType   string
	Authorization string
	Body          map[string]string
	Query         map[string]string
}

// TokenResponse is the successful token-endpoint body. Field order matches the
// original BearerTokenType output.
type TokenResponse struct {
	AccessToken  string  `json:"access_token"`
	TokenType    string  `json:"token_type"`
	ExpiresIn    int     `json:"expires_in"`
	RefreshToken string  `json:"refresh_token,omitempty"`
	Scope        *string `json:"scope,omitempty"`
}

// RevokeRequest is the HTTP-level input of the revocation endpoint.
type RevokeRequest struct {
	Authorization string
	Body          map[string]string
}

// ConsentRequest is the input of CompleteAuthorization (POST /oauth/authorize).
type ConsentRequest struct {
	User     *User
	Body     map[string]string
	Scope    string
	HasScope bool
}

// SaveTokenInput is the model.saveToken payload.
type SaveTokenInput struct {
	AccessToken           string
	RefreshToken          string
	UserID                string
	ClientInternalID      string
	Scope                 string
	AccessTokenExpiresAt  time.Time
	RefreshTokenExpiresAt time.Time
}

// ClientRecord is a raw oauth_clients row.
type ClientRecord struct {
	ID       string
	ClientID string
	Meta     map[string]any
}

// CodeInput is the model.saveAuthorizationCode payload.
type CodeInput struct {
	AuthorizationCode   string
	ExpiresAt           time.Time
	RedirectURI         string
	Scope               string
	CodeChallenge       *string
	CodeChallengeMethod *string
}

// OutboundToken is the result of an outbound authorization-code exchange.
type OutboundToken struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken,omitempty"`
	TokenType    string `json:"tokenType"`
	Scope        string `json:"scope,omitempty"`
	ExpiresAt    int64  `json:"expiresAt"`
}

// DCRMetadata is the subset of upstream AS metadata used for outbound DCR.
type DCRMetadata struct {
	AuthorizationEndpoint string
	TokenEndpoint         string
	RegistrationEndpoint  string
	RevocationEndpoint    string
	ScopesSupported       []string
}

// DCRResult is the outcome of outbound dynamic client registration.
type DCRResult struct {
	ClientID              string `json:"client_id"`
	ClientSecret          string `json:"client_secret,omitempty"`
	EncryptedClientSecret string `json:"encrypted_client_secret,omitempty"`
}
