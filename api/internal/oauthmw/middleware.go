// Package oauthmw implements the MCP resource-server authentication middleware
// used by the profile MCP endpoint (POST /api/profiles/{profileId}/mcp).
package oauthmw

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthserver"
)

// OAuthContext mirrors request.oauth, the informational context attached to
// requests authenticated with an OAuth access token.
type OAuthContext struct {
	ClientID                 string
	ResourceURI              string
	Scope                    string
	TokenType                string
	ProfileID                string
	ProfileOwnershipVerified bool
}

type ctxKey struct{}

// From returns the OAuth context of an authenticated request, if any.
func From(ctx context.Context) *OAuthContext {
	v, _ := ctx.Value(ctxKey{}).(*OAuthContext)
	return v
}

// Service validates OAuth tokens and exposes the resource-server middleware.
type Service struct {
	DB     *database.DB
	Config *config.Config
	Auth   *auth.Service
	Engine *oauthserver.Service
	Log    *slog.Logger

	warnOnce sync.Once
}

// New builds the middleware service.
func New(db *database.DB, cfg *config.Config, authSvc *auth.Service, engine *oauthserver.Service, log *slog.Logger) *Service {
	return &Service{DB: db, Config: cfg, Auth: authSvc, Engine: engine, Log: log}
}

// RequireProfileToken returns the pre-handler middleware for the MCP resource
// endpoint. profileIDParam is the chi URL parameter holding the profile id
// (normally "profileId").
//
// Decision table (parity with authenticateWithOAuth):
//   - Bearer mcprelay_at_…        → validate the token; on success set auth user +
//     OAuth context and continue; on failure write the error and stop.
//   - other Authorization      → fall back to session/API-key authentication.
//   - no Authorization header  → 401 with a WWW-Authenticate challenge.
func (s *Service) RequireProfileToken(profileIDParam string) func(http.Handler) http.Handler {
	if profileIDParam == "" {
		profileIDParam = "profileId"
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Engine == nil {
				s.warnOnce.Do(func() {
					if s.Log != nil {
						s.Log.Error("oauth middleware: engine is not configured; OAuth tokens cannot be validated")
					}
				})
			}
			header := r.Header.Get("Authorization")
			token := ""
			if strings.HasPrefix(header, "Bearer ") {
				token = header[len("Bearer "):]
			}
			profileID := chi.URLParam(r, profileIDParam)

			if s.Engine != nil && oauthserver.KeyHasPrefix(token, oauthserver.PrefixAccessToken) {
				s.handleOAuthToken(w, r, next, token, profileID)
				return
			}

			// No Authorization header on the profile MCP endpoint: send an
			// RFC 9728 challenge before any session fallback.
			if header == "" && profileID != "" {
				resourceURI := s.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"
				metadataURL := s.Config.CORSOrigin + "/api/profiles/" + profileID + "/.well-known/oauth-protected-resource"
				w.Header().Set("WWW-Authenticate",
					fmt.Sprintf(`Bearer realm="MCP Relay", resource="%s", resource_metadata="%s"`, resourceURI, metadataURL))
				httpx.JSON(w, http.StatusUnauthorized, map[string]any{
					"error":             "authorization_required",
					"error_description": "OAuth token required for profile MCP access",
					"resource":          resourceURI,
				})
				return
			}

			// Fall back to session / API-key authentication.
			if s.Auth == nil {
				httpx.WriteError(w, httpx.Unauthorized("Unauthorized"))
				return
			}
			s.Auth.Authenticate(next).ServeHTTP(w, r)
		})
	}
}

func (s *Service) handleOAuthToken(w http.ResponseWriter, r *http.Request, next http.Handler, token, profileID string) {
	tokenData := s.Engine.GetAccessToken(r.Context(), token)
	if tokenData == nil {
		// A malformed token is reported as invalid_token (401).
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{
			"error":             "invalid_token",
			"error_description": "Invalid or expired access token",
		})
		return
	}

	if !oauthserver.IsProfileID(profileID) {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{
			"error":             "invalid_request",
			"error_description": "Valid profile ID required",
		})
		return
	}

	expectedResourceURI := s.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"
	if tokenData.Resource == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{
			"error":             "invalid_token",
			"error_description": "Token missing resource binding",
		})
		return
	}
	if tokenData.Resource != expectedResourceURI {
		w.Header().Set("WWW-Authenticate",
			`Bearer realm="MCP Relay", error="insufficient_scope", error_description="Token not valid for this profile resource"`)
		httpx.JSON(w, http.StatusForbidden, map[string]any{
			"error":             "insufficient_scope",
			"error_description": "Access token not valid for this profile resource",
		})
		return
	}

	if tokenData.Client == nil || tokenData.User == nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{
			"error":             "server_error",
			"error_description": "Internal server error during token validation",
		})
		return
	}

	var ownerID string
	err := s.DB.QueryRow(r.Context(), `SELECT user_id FROM profiles WHERE id = $1`, profileID).Scan(&ownerID)
	if err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{
				"error":             "invalid_request",
				"error_description": "Profile not found",
			})
			return
		}
		if s.Log != nil {
			s.Log.Error("oauth middleware: profile ownership lookup failed", "error", err)
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{
			"error":             "server_error",
			"error_description": "Internal server error",
		})
		return
	}
	if ownerID != tokenData.User.ID {
		httpx.JSON(w, http.StatusForbidden, map[string]any{
			"error":             "insufficient_scope",
			"error_description": "Access denied: profile ownership required",
		})
		return
	}

	now := httpx.NowISO()
	name := tokenData.User.Username
	user := &auth.User{
		ID:        tokenData.User.ID,
		Username:  tokenData.User.Username,
		Email:     tokenData.User.Email,
		Name:      &name,
		CreatedAt: now,
		UpdatedAt: now,
	}
	ctx := auth.WithUser(r.Context(), user)
	ctx = context.WithValue(ctx, ctxKey{}, &OAuthContext{
		ClientID:                 tokenData.Client.ID,
		ResourceURI:              tokenData.Resource,
		Scope:                    tokenData.Scope,
		TokenType:                "oauth_access_token",
		ProfileID:                profileID,
		ProfileOwnershipVerified: true,
	})
	next.ServeHTTP(w, r.WithContext(ctx))
}
