// Package auth implements bearer API-key authentication and session-based
// authentication.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oidc"
	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/session"
)

// User is the authenticated user shape exposed by /api/users/me.
type User struct {
	ID        string  `json:"id"`
	Email     string  `json:"email"`
	Username  string  `json:"username"`
	Name      *string `json:"name"`
	Picture   *string `json:"picture"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

// APIKeyPrefix is used for issued API keys.
const APIKeyPrefix = "mcpr_"

func hasAPIKeyPrefix(value string) bool {
	return strings.HasPrefix(value, APIKeyPrefix)
}

// APIKeyInfo is attached when a request authenticates via bearer token.
type APIKeyInfo struct {
	ID     string   `json:"id"`
	Scopes []string `json:"scopes"`
}

// Principal is the result of authentication.
type Principal struct {
	User   *User
	APIKey *APIKeyInfo
}

type userCtxKey struct{}
type apiKeyCtxKey struct{}

// UserFrom returns the authenticated user.
func UserFrom(ctx context.Context) *User {
	u, _ := ctx.Value(userCtxKey{}).(*User)
	return u
}

// APIKeyFrom returns API key info, if the request used one.
func APIKeyFrom(ctx context.Context) *APIKeyInfo {
	k, _ := ctx.Value(apiKeyCtxKey{}).(*APIKeyInfo)
	return k
}

// WithUser stores the user on a context (used by tests).
func WithUser(ctx context.Context, u *User) context.Context {
	return context.WithValue(ctx, userCtxKey{}, u)
}

// Service provides authentication.
type Service struct {
	DB     *database.DB
	Config *config.Config
	OIDC   *oidc.Client
	Log    *slog.Logger
}

// New builds an auth service.
func New(db *database.DB, cfg *config.Config, oc *oidc.Client, log *slog.Logger) *Service {
	return &Service{DB: db, Config: cfg, OIDC: oc, Log: log}
}

// AuthenticateRequest resolves the principal or returns an httpx error.
func (s *Service) AuthenticateRequest(r *http.Request) (*Principal, error) {
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		apiKey := strings.TrimPrefix(authHeader, "Bearer ")
		if !hasAPIKeyPrefix(apiKey) {
			return nil, httpx.Unauthorized("Invalid or expired API key")
		}
		keyHash := security.SHA256Hex(apiKey)
		var (
			id        string
			userID    string
			username  string
			email     string
			metaRaw   []byte
			scopesRaw []byte
		)
		err := s.DB.QueryRow(r.Context(), `
			SELECT ak.id, ak.scopes, u.id as user_id, u.username, u.email, u.meta
			FROM api_keys ak
			JOIN users u ON ak.user_id = u.id
			WHERE ak.key_hash = $1 AND (ak.expires_at IS NULL OR ak.expires_at > NOW())
			LIMIT 1`, keyHash).Scan(&id, &scopesRaw, &userID, &username, &email, &metaRaw)
		if err != nil {
			return nil, httpx.Unauthorized("Invalid or expired API key")
		}
		var meta map[string]any
		_ = json.Unmarshal(metaRaw, &meta)
		scopes := []string{}
		_ = json.Unmarshal(scopesRaw, &scopes)

		_, _ = s.DB.Exec(r.Context(), `UPDATE api_keys SET last_used_at = NOW(), modified_at = NOW() WHERE id = $1`, id)

		name, _ := meta["name"].(string)
		picture, _ := meta["picture"].(string)
		now := httpx.NowISO()
		u := &User{
			ID:        userID,
			Username:  username,
			Email:     email,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if name != "" {
			u.Name = &name
		}
		if picture != "" {
			u.Picture = &picture
		}
		return &Principal{User: u, APIKey: &APIKeyInfo{ID: id, Scopes: scopes}}, nil
	}

	sess := session.From(r.Context())
	if sess == nil || sess.User() == nil {
		return nil, httpx.Unauthorized("Unauthorized")
	}
	raw := sess.User()
	u := &User{}
	u.ID, _ = raw["id"].(string)
	u.Email, _ = raw["email"].(string)
	u.Username, _ = raw["username"].(string)
	u.CreatedAt, _ = raw["created_at"].(string)
	u.UpdatedAt, _ = raw["updated_at"].(string)
	if v, ok := raw["name"].(string); ok {
		u.Name = &v
	}
	if v, ok := raw["picture"].(string); ok {
		u.Picture = &v
	}
	return &Principal{User: u}, nil
}

// Authenticate is middleware requiring a valid session or API key.
func (s *Service) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.AuthenticateRequest(r)
		if err != nil {
			writeAuthError(w, err)
			return
		}
		ctx := context.WithValue(r.Context(), userCtxKey{}, p.User)
		if p.APIKey != nil {
			ctx = context.WithValue(ctx, apiKeyCtxKey{}, p.APIKey)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Require resolves the principal, writing the error response when unauthenticated.
// It is used by handlers that cannot be wrapped in middleware (e.g. webhooks).
func (s *Service) Require(w http.ResponseWriter, r *http.Request) (*Principal, bool) {
	p, err := s.AuthenticateRequest(r)
	if err != nil {
		writeAuthError(w, err)
		return nil, false
	}
	return p, true
}

// writeAuthError emits the hand-written 401 bodies used by authenticate.
func writeAuthError(w http.ResponseWriter, err error) {
	var e *httpx.Error
	if errors.As(err, &e) {
		httpx.JSON(w, e.Status, map[string]any{"error": e.Message})
		return
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Internal Server Error"})
}

// SessionUser converts a session user map to a typed User.
func SessionUser(raw map[string]any) *User {
	if raw == nil {
		return nil
	}
	u := &User{}
	u.ID, _ = raw["id"].(string)
	u.Email, _ = raw["email"].(string)
	u.Username, _ = raw["username"].(string)
	u.CreatedAt, _ = raw["created_at"].(string)
	u.UpdatedAt, _ = raw["updated_at"].(string)
	if v, ok := raw["name"].(string); ok {
		u.Name = &v
	}
	if v, ok := raw["picture"].(string); ok {
		u.Picture = &v
	}
	return u
}

// SessionUserMap converts a DB user row into the map stored on sessions.
func SessionUserMap(id, email, username string, meta map[string]any, created, modified time.Time) map[string]any {
	m := map[string]any{
		"id":         id,
		"email":      email,
		"username":   username,
		"created_at": httpx.ISOString(created),
		"updated_at": httpx.ISOString(modified),
	}
	if name, ok := meta["name"].(string); ok && name != "" {
		m["name"] = name
	}
	if picture, ok := meta["picture"].(string); ok && picture != "" {
		m["picture"] = picture
	}
	return m
}
