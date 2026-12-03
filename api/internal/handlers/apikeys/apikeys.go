// Package apikeys implements /api/api-keys routes.
package apikeys

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/security"
)

// Handler serves API key routes.
type Handler struct {
	DB    *database.DB
	Auth  *auth.Service
	Audit *audit.Service
}

// Register mounts the API key routes.
func (h *Handler) Register(r chi.Router) {
	r.With(h.Auth.Authenticate).Get("/api/api-keys", h.list)
	r.With(h.Auth.Authenticate).Post("/api/api-keys", h.create)
	r.With(h.Auth.Authenticate).Delete("/api/api-keys/{keyId}", h.remove)
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	rows, err := h.DB.Query(r.Context(), `
		SELECT id, name, scopes, last_used_at, expires_at, created_at, modified_at
		FROM api_keys WHERE user_id = $1 ORDER BY created_at DESC`, u.ID)
	if err != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
		return
	}
	defer rows.Close()

	keys := []map[string]any{}
	for rows.Next() {
		var (
			id, name   string
			scopesRaw  []byte
			lastUsed   *time.Time
			expiresAt  *time.Time
			createdAt  time.Time
			modifiedAt time.Time
		)
		if err := rows.Scan(&id, &name, &scopesRaw, &lastUsed, &expiresAt, &createdAt, &modifiedAt); err != nil {
			httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
			return
		}
		scopes := []string{}
		_ = jsonUnmarshal(scopesRaw, &scopes)
		isExpired := false
		if expiresAt != nil {
			isExpired = expiresAt.Before(time.Now())
		}
		keys = append(keys, map[string]any{
			"id":           id,
			"name":         name,
			"scopes":       scopes,
			"last_used_at": httpx.Time(lastUsed),
			"expires_at":   httpx.Time(expiresAt),
			"created_at":   httpx.ISOString(createdAt),
			"modified_at":  httpx.ISOString(modifiedAt),
			"is_expired":   isExpired,
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"api_keys": keys})
}

type createBody struct {
	Name      *string  `json:"name"`
	Scopes    []string `json:"scopes"`
	ExpiresAt *string  `json:"expires_at"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	var body createBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if body.Name == nil {
		httpx.WriteError(w, httpx.Validation("body must have required property 'name'"))
		return
	}
	if *body.Name == "" {
		httpx.WriteError(w, httpx.Validation("body/name must NOT have fewer than 1 characters"))
		return
	}
	reqName := *body.Name
	if len(reqName) > 100 {
		httpx.WriteError(w, httpx.Validation("body/name must NOT have more than 100 characters"))
		return
	}
	scopes := body.Scopes
	if scopes == nil {
		scopes = []string{"read"}
	}
	var expiresAt any
	if body.ExpiresAt != nil && *body.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, *body.ExpiresAt)
		if err != nil {
			httpx.WriteError(w, httpx.Validation("body/expires_at must match format \"date-time\""))
			return
		}
		expiresAt = t
	}

	apiKey := auth.APIKeyPrefix + security.RandomToken(32)
	keyHash := security.SHA256Hex(apiKey)

	var (
		id        string
		name      string
		scopesRaw []byte
		exp       *time.Time
		created   time.Time
	)
	err := h.DB.QueryRow(r.Context(), `
		INSERT INTO api_keys (user_id, name, key_hash, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, name, scopes, expires_at, created_at`,
		u.ID, reqName, keyHash, scopes, expiresAt).
		Scan(&id, &name, &scopesRaw, &exp, &created)
	if err != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
		return
	}
	storedScopes := []string{}
	_ = jsonUnmarshal(scopesRaw, &storedScopes)

	if h.Audit != nil {
		h.Audit.MustLog(r.Context(), audit.EventAPIKeyCreated, u.ID, map[string]any{
			"api_key_id":   id,
			"api_key_name": name,
			"scopes":       scopes,
			"expires_at":   httpx.Time(exp),
			"method":       r.Method,
			"ip":           httpx.ClientIP(r),
			"user_agent":   r.Header.Get("User-Agent"),
		})
	}

	httpx.JSON(w, http.StatusOK, map[string]any{
		"api_key": map[string]any{
			"id":         id,
			"name":       name,
			"scopes":     storedScopes,
			"expires_at": httpx.Time(exp),
			"created_at": httpx.ISOString(created),
			"key":        apiKey,
		},
	})
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	keyID := httpx.PathParam(r, "keyId")
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM api_keys WHERE id = $1 AND user_id = $2`, keyID, u.ID)
	if err != nil {
		// Invalid UUID text also lands here; the original returns a 500 for
		// malformed ids because Postgres rejects the cast.
		httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "API key not found"})
		return
	}
	if h.Audit != nil {
		h.Audit.MustLog(r.Context(), audit.EventAPIKeyDeleted, u.ID, map[string]any{
			"api_key_id": keyID,
			"method":     r.Method,
			"ip":         httpx.ClientIP(r),
			"user_agent": r.Header.Get("User-Agent"),
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}
