// Package webhooks implements the signed/API-key task-invocation webhook route.
package webhooks

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	tasklib "mcp-relay/api/internal/tasks"
)

// Handler serves POST /api/webhooks/:user/:taskName.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Auth   *auth.Service
	Audit  *audit.Service
	Log    *slog.Logger
}

// NewHandler builds the webhook handler.
func NewHandler(db *database.DB, cfg *config.Config, a *auth.Service, au *audit.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Config: cfg, Auth: a, Audit: au, Log: log}
}

// Register mounts the webhook route. Authentication happens inside the handler
// because signed URLs are an alternative to the normal authenticate preHandler.
func (h *Handler) Register(r chi.Router) {
	r.Post("/api/webhooks/{user}/{taskName}", h.invoke)
}

func (h *Handler) invoke(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	var (
		userID     string
		username   string
		authMethod = "api_token"
	)

	if r.Header.Get("Authorization") != "" {
		principal, err := h.Auth.AuthenticateRequest(r)
		if err != nil {
			writeExplicitError(w, err)
			return
		}
		if principal.User != nil {
			userID = principal.User.ID
			username = principal.User.Username
		}
	} else if query.Get("username") != "" && query.Get("nonce") != "" && query.Get("sig") != "" {
		authMethod = "signed_url"
		signer := tasklib.NewWebhookSigner(h.Config)

		if expiresRaw := query.Get("expiresAt"); expiresRaw != "" {
			expiresAt, err := parseJSDate(expiresRaw)
			if err != nil {
				httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Invalid expiration date"})
				return
			}
			if time.Now().After(expiresAt) {
				h.auditExpired(r, query.Get("username"), expiresRaw)
				httpx.JSON(w, http.StatusUnauthorized, map[string]any{
					"error": "Signed URL has expired. Generate a new one from the task settings.",
				})
				return
			}
		}

		if !signer.VerifySignature(r.URL.RequestURI()) {
			if h.Log != nil {
				h.Log.Warn("invalid webhook signature", "url", r.URL.RequestURI())
			}
			httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Invalid signature"})
			return
		}

		var id string
		if err := h.DB.QueryRow(r.Context(), `SELECT id FROM users WHERE username = $1`, query.Get("username")).Scan(&id); err != nil {
			httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Invalid user"})
			return
		}
		userID = id
		username = query.Get("username")
	} else {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{
			"error": "Authentication required. Use API token or signed URL.",
		})
		return
	}

	if userID == "" || username == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}

	payload, err := readWebhookPayload(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	taskName := httpx.PathParam(r, "taskName")
	taskSlug := username + "/" + taskName

	var (
		taskID          string
		defaultProfile  *string
		defaultProvider *string
	)
	err = h.DB.QueryRow(r.Context(), `
		SELECT id, default_profile_id, default_model_provider_id
		FROM tasks
		WHERE slug = $1 AND owner_id = $2 AND is_active = true`, taskSlug, userID,
	).Scan(&taskID, &defaultProfile, &defaultProvider)
	if err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{
				"error": "Task not found or inactive. Verify the task name and ensure it's active.",
			})
			return
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to create task run"})
		return
	}

	runName := "webhook-" + strconv.FormatInt(time.Now().UnixMilli(), 10)
	runSlug := taskSlug + "/" + runName

	var (
		runID           string
		slug            *string
		runTaskID       string
		name            string
		profileID       *string
		providerID      *string
		status          string
		insertedPayload []byte
		createdAt       time.Time
	)
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO runs (task_id, name, slug, profile_id, model_provider_id, payload, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'pending')
		RETURNING id, slug, task_id, name, profile_id, model_provider_id, status::text, payload, created_at`,
		taskID, runName, runSlug, defaultProfile, defaultProvider, payload,
	).Scan(&runID, &slug, &runTaskID, &name, &profileID, &providerID, &status, &insertedPayload, &createdAt)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to create webhook task run", "error", err, "user_id", userID, "task_slug", taskSlug)
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to create task run"})
		return
	}

	if h.Audit != nil {
		var signedURLExpired any
		if query.Get("expiresAt") != "" {
			signedURLExpired = false
		}
		details := map[string]any{
			"task_id":               taskID,
			"run_id":                runID,
			"authentication_method": authMethod,
			"signed_url_expired":    signedURLExpired,
			"method":                r.Method,
			"ip":                    httpx.ClientIP(r),
		}
		if ua := r.Header.Get("User-Agent"); ua != "" {
			details["user_agent"] = ua
		}
		h.Audit.MustLog(r.Context(), audit.EventTaskRunCreated, userID, details)
	}

	httpx.JSON(w, http.StatusCreated, map[string]any{
		"id":                runID,
		"slug":              slug,
		"task_id":           runTaskID,
		"name":              name,
		"profile_id":        profileID,
		"model_provider_id": providerID,
		"status":            status,
		"payload":           jsonOrNull(insertedPayload),
		"created_at":        httpx.ISOString(createdAt),
	})
}

// auditExpired mirrors the webhook_expired_url_rejected audit write; it only
// runs when the username exists and swallows failures.
func (h *Handler) auditExpired(r *http.Request, username, expiresAt string) {
	if h.Audit == nil {
		return
	}
	var userID string
	if err := h.DB.QueryRow(r.Context(), `SELECT id FROM users WHERE username = $1`, username).Scan(&userID); err != nil {
		return
	}
	details := map[string]any{
		"task_name":    httpx.PathParam(r, "taskName"),
		"expired_at":   expiresAt,
		"attempted_at": httpx.NowISO(),
		"method":       r.Method,
		"ip":           httpx.ClientIP(r),
	}
	if ua := r.Header.Get("User-Agent"); ua != "" {
		details["user_agent"] = ua
	}
	h.Audit.MustLog(r.Context(), audit.EventWebhookExpiredURLRejected, userID, details)
}

// parseJSDate parses the date formats JavaScript's Date accepts for our signed
// URLs (ISO-8601).
func parseJSDate(value string) (time.Time, error) {
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, &time.ParseError{Layout: time.RFC3339, Value: value}
}

// readWebhookPayload returns the raw JSON to store in runs.payload. It mirrors
// the Fastify/pg behaviour: empty bodies become {}, a JSON string body or raw
// text that is not valid JSON fails with the insert error (500).
func readWebhookPayload(r *http.Request) (json.RawMessage, error) {
	var raw []byte
	if r.Body != nil {
		var err error
		raw, err = io.ReadAll(io.LimitReader(r.Body, httpx.MaxJSONBodyBytes+1))
		if err != nil {
			return nil, httpx.BadRequest("Invalid request body")
		}
		if int64(len(raw)) > httpx.MaxJSONBodyBytes {
			return nil, &httpx.Error{Status: http.StatusRequestEntityTooLarge, Body: map[string]any{"error": "Request body is too large"}}
		}
	}
	contentType := r.Header.Get("Content-Type")
	media := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	trimmed := strings.TrimSpace(string(raw))

	if trimmed == "" {
		if media != "" && media != "application/json" && media != "text/plain" {
			return nil, &httpx.Error{Status: http.StatusUnsupportedMediaType, Body: map[string]any{
				"error": "Unsupported Media Type: " + contentType,
			}}
		}
		return json.RawMessage("{}"), nil
	}

	switch media {
	case "application/json":
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return nil, httpx.NewError(http.StatusBadRequest,
				"Body is not valid JSON but content-type is set to 'application/json'")
		}
		// pg binds a JS string unquoted, producing invalid JSON -> 22P02 -> 500.
		if _, isString := decoded.(string); isString {
			return nil, &httpx.Error{Status: http.StatusInternalServerError, Body: map[string]any{"error": "Failed to create task run"}}
		}
		return json.RawMessage(raw), nil
	case "text/plain":
		// Raw text is bound unquoted; only valid JSON survives the jsonb column.
		if !json.Valid(raw) {
			return nil, &httpx.Error{Status: http.StatusInternalServerError, Body: map[string]any{"error": "Failed to create task run"}}
		}
		return json.RawMessage(raw), nil
	default:
		return nil, &httpx.Error{Status: http.StatusUnsupportedMediaType, Body: map[string]any{
			"error": "Unsupported Media Type: " + contentType,
		}}
	}
}

// writeExplicitError serializes an auth failure as `{"error":"…"}`, matching
// the original authenticate decorator's explicit reply.send.
func writeExplicitError(w http.ResponseWriter, err error) {
	var e *httpx.Error
	if errors.As(err, &e) {
		httpx.JSON(w, e.Status, map[string]any{"error": e.Message})
		return
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Internal Server Error"})
}

func jsonOrNull(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return v
}
