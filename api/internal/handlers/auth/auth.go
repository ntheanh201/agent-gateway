// Package authhandlers implements /api/auth routes.
package authhandlers

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oidc"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/session"
)

// Handler serves auth routes.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	OIDC   *oidc.Client
	RBAC   *rbac.Service
	Audit  *audit.Service
}

// Register mounts /api/auth.
func (h *Handler) Register(r chi.Router) {
	r.Route("/api/auth", func(r chi.Router) {
		r.Get("/login", h.login)
		r.Get("/callback", h.callback)
		r.Post("/logout", h.logout)
		r.Get("/session", h.session)
		r.Post("/refresh", h.refresh)
	})
}

func (h *Handler) oidcUnavailable(w http.ResponseWriter) {
	httpx.JSON(w, http.StatusServiceUnavailable, map[string]any{
		"error":   "Authentication service unavailable",
		"message": "OIDC IdP is not properly configured",
	})
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	if h.OIDC == nil {
		h.oidcUnavailable(w)
		return
	}
	if err := h.OIDC.Load(r.Context()); err != nil {
		h.oidcUnavailable(w)
		return
	}

	nonce := security.RandomToken(32)
	state := security.RandomToken(32)
	verifier := security.RandomToken(32)
	challenge := pkceChallenge(verifier)

	sess := session.From(r.Context())
	sess.Set("oidc", map[string]any{
		"nonce":         nonce,
		"state":         state,
		"code_verifier": verifier,
	})

	authURL, err := h.OIDC.AuthCodeURL(state, nonce, challenge)
	if err != nil {
		h.oidcUnavailable(w)
		return
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (h *Handler) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{
			"error":       e,
			"description": q.Get("error_description"),
		})
		return
	}
	code := q.Get("code")
	state := q.Get("state")
	if code == "" || state == "" {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Missing required parameters"})
		return
	}
	if h.OIDC == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Authentication service not configured"})
		return
	}
	if err := h.OIDC.Load(r.Context()); err != nil {
		httpx.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Authentication service not configured"})
		return
	}

	sess := session.From(r.Context())
	oidcRaw, _ := sess.Get("oidc").(map[string]any)
	oidcState, _ := oidcRaw["state"].(string)
	if oidcRaw == nil || oidcState != state {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid state parameter"})
		return
	}
	verifier, _ := oidcRaw["code_verifier"].(string)
	nonce, _ := oidcRaw["nonce"].(string)

	tokens, err := h.OIDC.Exchange(r.Context(), code, verifier, nonce)
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Authentication failed"})
		return
	}
	userInfo, err := h.OIDC.UserInfo(r.Context(), tokens.AccessToken)
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Authentication failed"})
		return
	}
	if err := h.upsertUser(r, userInfo, tokens); err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Authentication failed"})
		return
	}

	delete(sess.Data, "oidc")
	redirect := h.Config.CORSOrigin
	if v, ok := sess.Get("redirectUrl").(string); ok && v != "" {
		redirect = v
	}
	delete(sess.Data, "redirectUrl")
	http.Redirect(w, r, redirect, http.StatusFound)
}

func (h *Handler) upsertUser(r *http.Request, userInfo map[string]any, tokens *oidc.Tokens) error {
	sub, _ := userInfo["sub"].(string)
	email, _ := userInfo["email"].(string)
	preferred, _ := userInfo["preferred_username"].(string)
	username := preferred
	if username == "" && email != "" {
		for i, c := range email {
			if c == '@' {
				username = email[:i]
				break
			}
		}
	}
	if username == "" {
		username = sub
	}

	credentials := map[string]any{
		"oidc": map[string]any{
			"access_token":  tokens.AccessToken,
			"refresh_token": tokens.RefreshToken,
			"id_token":      tokens.IDToken,
			"expires_at":    tokens.ExpiresAt,
			"provider":      h.OIDC.IssuerURL,
		},
	}
	metadata := map[string]any{
		"name":           userInfo["name"],
		"picture":        userInfo["picture"],
		"given_name":     userInfo["given_name"],
		"family_name":    userInfo["family_name"],
		"locale":         userInfo["locale"],
		"email_verified": userInfo["email_verified"],
	}
	credsJSON, _ := json.Marshal(credentials)
	metaJSON, _ := json.Marshal(metadata)

	var (
		id                    string
		dbEmail, dbUsername   string
		metaRaw               []byte
		createdAt, modifiedAt time.Time
	)
	err := h.DB.QueryRow(r.Context(), `
		INSERT INTO users (external_id, email, username, credentials, meta)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (email) DO UPDATE SET
			external_id = EXCLUDED.external_id,
			username = COALESCE(EXCLUDED.username, users.username),
			credentials = EXCLUDED.credentials,
			meta = EXCLUDED.meta,
			modified_at = NOW()
		RETURNING id, email, username, meta, created_at, modified_at`,
		sub, email, username, string(credsJSON), string(metaJSON),
	).Scan(&id, &dbEmail, &dbUsername, &metaRaw, &createdAt, &modifiedAt)
	if err != nil {
		return err
	}
	var meta map[string]any
	_ = json.Unmarshal(metaRaw, &meta)

	sess := session.From(r.Context())
	sess.Set("user", auth.SessionUserMap(id, dbEmail, dbUsername, meta, createdAt, modifiedAt))
	sess.Set("access_token", tokens.AccessToken)
	sess.Set("refresh_token", tokens.RefreshToken)
	sess.Set("id_token", tokens.IDToken)
	if h.RBAC != nil {
		_ = h.RBAC.AssignSuperAdminToFirstUser(r.Context(), id)
	}
	return nil
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	idToken := session.From(r.Context()).String("id_token")
	session.From(r.Context()).Destroy()

	var logoutURL string
	if h.OIDC != nil {
		if err := h.OIDC.Load(r.Context()); err == nil {
			if idToken != "" {
				logoutURL = h.OIDC.EndSessionURL(idToken, h.Config.CORSOrigin)
			}
		}
	}
	if logoutURL != "" {
		httpx.JSON(w, http.StatusOK, map[string]any{"logoutUrl": logoutURL})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) session(w http.ResponseWriter, r *http.Request) {
	sess := session.From(r.Context())
	if sess.User() == nil {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"authenticated": false})
		return
	}
	body := map[string]any{
		"authenticated": true,
		"user":          sess.User(),
	}
	httpx.JSON(w, http.StatusOK, body)
}

func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	if h.OIDC == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Authentication service not configured"})
		return
	}
	if err := h.OIDC.Load(r.Context()); err != nil {
		httpx.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Authentication service not configured"})
		return
	}
	sess := session.From(r.Context())
	refreshToken := sess.String("refresh_token")
	if refreshToken == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "No refresh token available"})
		return
	}
	tokens, err := h.OIDC.Refresh(r.Context(), refreshToken)
	if err != nil {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Failed to refresh token"})
		return
	}

	sess.Set("access_token", tokens.AccessToken)
	sess.Set("refresh_token", tokens.RefreshToken)
	sess.Set("id_token", tokens.IDToken)
	if u := sess.User(); u != nil {
		if userID, _ := u["id"].(string); userID != "" {
			credentials := map[string]any{
				"oidc": map[string]any{
					"access_token":  tokens.AccessToken,
					"refresh_token": tokens.RefreshToken,
					"id_token":      tokens.IDToken,
					"expires_at":    tokens.ExpiresAt,
					"provider":      h.OIDC.IssuerURL,
				},
			}
			credsJSON, _ := json.Marshal(credentials)
			_, _ = h.DB.Exec(r.Context(), `UPDATE users SET credentials = $1, modified_at = NOW() WHERE id = $2`, string(credsJSON), userID)
		}
	}

	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}
