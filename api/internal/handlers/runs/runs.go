// Package runs implements the /api/runs routes.
package runs

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
)

const listLimit = 100

// Handler serves run routes.
type Handler struct {
	DB    *database.DB
	Auth  *auth.Service
	Audit *audit.Service
	Log   *slog.Logger
}

// NewHandler builds the runs handler.
func NewHandler(db *database.DB, a *auth.Service, au *audit.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Auth: a, Audit: au, Log: log}
}

// Register mounts the run routes.
func (h *Handler) Register(r chi.Router) {
	r.With(h.Auth.Authenticate).Get("/api/runs", h.list)
	r.With(h.Auth.Authenticate).Get("/api/runs/{user}/{taskName}/{runName}", h.detail)
	r.With(h.Auth.Authenticate).Get("/api/runs/{user}/{taskName}/{runName}/poll", h.poll)
	r.With(h.Auth.Authenticate).Post("/api/runs/{user}/{taskName}/{runName}/stop", h.stop)
}

type runRow struct {
	ID                string
	Slug              *string
	TaskID            string
	TaskName          *string
	TaskSlug          *string
	Name              string
	ProfileID         *string
	ProfileName       *string
	ModelProviderID   *string
	ModelProviderName *string
	ProviderType      *string
	Status            string
	Payload           []byte
	InferenceTurns    []byte
	ToolCallsCount    int
	Output            *string
	StartedAt         *time.Time
	CompletedAt       *time.Time
	CreatedAt         time.Time
	ModifiedAt        time.Time
}

const runSelect = `
	SELECT
		r.id, r.slug, r.task_id, t.name AS task_name, t.slug AS task_slug,
		r.name, r.profile_id, p.name AS profile_name,
		r.model_provider_id, mp.name AS model_provider_name, mp.provider_type,
		r.status::text, r.payload, r.inference_turns, COALESCE(r.tool_calls_count, 0),
		r.output, r.started_at, r.completed_at, r.created_at, r.modified_at
	FROM runs r
	JOIN tasks t ON r.task_id = t.id
	LEFT JOIN profiles p ON r.profile_id = p.id
	LEFT JOIN model_providers mp ON r.model_provider_id = mp.id`

func scanRun(sc interface{ Scan(...any) error }) (*runRow, error) {
	var row runRow
	err := sc.Scan(
		&row.ID, &row.Slug, &row.TaskID, &row.TaskName, &row.TaskSlug,
		&row.Name, &row.ProfileID, &row.ProfileName,
		&row.ModelProviderID, &row.ModelProviderName, &row.ProviderType,
		&row.Status, &row.Payload, &row.InferenceTurns, &row.ToolCallsCount,
		&row.Output, &row.StartedAt, &row.CompletedAt, &row.CreatedAt, &row.ModifiedAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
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

func (row *runRow) json() map[string]any {
	return map[string]any{
		"id":                  row.ID,
		"slug":                row.Slug,
		"task_id":             row.TaskID,
		"task_name":           row.TaskName,
		"task_slug":           row.TaskSlug,
		"name":                row.Name,
		"profile_id":          row.ProfileID,
		"profile_name":        row.ProfileName,
		"model_provider_id":   row.ModelProviderID,
		"model_provider_name": row.ModelProviderName,
		"provider_type":       row.ProviderType,
		"status":              row.Status,
		"payload":             jsonOrNull(row.Payload),
		"inference_turns":     jsonOrNull(row.InferenceTurns),
		"tool_calls_count":    row.ToolCallsCount,
		"output":              row.Output,
		"started_at":          httpx.Time(row.StartedAt),
		"completed_at":        httpx.Time(row.CompletedAt),
		"created_at":          httpx.ISOString(row.CreatedAt),
		"modified_at":         httpx.ISOString(row.ModifiedAt),
	}
}

func (h *Handler) currentUser(w http.ResponseWriter, r *http.Request) *auth.User {
	u := auth.UserFrom(r.Context())
	if u == nil || u.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return nil
	}
	return u
}

// GET /api/runs/:user/:taskName/:runName
func (h *Handler) detail(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	taskSlug := httpx.PathParam(r, "user") + "/" + httpx.PathParam(r, "taskName")
	runName := httpx.PathParam(r, "runName")

	row, err := scanRun(h.DB.QueryRow(r.Context(), runSelect+`
		WHERE t.slug = $1 AND r.name = $2 AND t.owner_id = $3`, taskSlug, runName, user.ID))
	if err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Run not found"})
			return
		}
		if h.Log != nil {
			h.Log.Error("failed to get run", "error", err, "user_id", user.ID, "task_slug", taskSlug, "run_name", runName)
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to retrieve run"})
		return
	}
	httpx.JSON(w, http.StatusOK, row.json())
}

// GET /api/runs/:user/:taskName/:runName/poll
func (h *Handler) poll(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	taskSlug := httpx.PathParam(r, "user") + "/" + httpx.PathParam(r, "taskName")
	runName := httpx.PathParam(r, "runName")

	var (
		id             string
		status         string
		inferenceTurns []byte
		toolCallsCount int
		output         *string
		startedAt      *time.Time
		completedAt    *time.Time
		modifiedAt     time.Time
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT r.id, r.status::text, r.inference_turns, COALESCE(r.tool_calls_count, 0),
			r.output, r.started_at, r.completed_at, r.modified_at
		FROM runs r
		JOIN tasks t ON r.task_id = t.id
		WHERE t.slug = $1 AND r.name = $2 AND t.owner_id = $3`, taskSlug, runName, user.ID,
	).Scan(&id, &status, &inferenceTurns, &toolCallsCount, &output, &startedAt, &completedAt, &modifiedAt)
	if err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Run not found"})
			return
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to poll run"})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"id":               id,
		"status":           status,
		"inference_turns":  jsonOrNull(inferenceTurns),
		"tool_calls_count": toolCallsCount,
		"output":           output,
		"started_at":       httpx.Time(startedAt),
		"completed_at":     httpx.Time(completedAt),
		"modified_at":      httpx.ISOString(modifiedAt),
	})
}

// POST /api/runs/:user/:taskName/:runName/stop
func (h *Handler) stop(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	taskSlug := httpx.PathParam(r, "user") + "/" + httpx.PathParam(r, "taskName")
	runName := httpx.PathParam(r, "runName")

	var (
		id       string
		status   string
		taskName string
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT r.id, r.status::text, t.name AS task_name
		FROM runs r
		JOIN tasks t ON r.task_id = t.id
		WHERE t.slug = $1 AND r.name = $2 AND t.owner_id = $3`, taskSlug, runName, user.ID,
	).Scan(&id, &status, &taskName)
	if err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Run not found"})
			return
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to stop run"})
		return
	}

	switch status {
	case "running", "pending", "input_wait":
	default:
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Cannot stop run with status: " + status})
		return
	}

	var (
		updatedStatus string
		completedAt   *time.Time
	)
	if err := h.DB.QueryRow(r.Context(), `
		UPDATE runs SET status = 'stopped', completed_at = NOW()
		WHERE id = $1
		RETURNING status::text, completed_at`, id,
	).Scan(&updatedStatus, &completedAt); err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to stop run"})
		return
	}

	if h.Audit != nil {
		details := map[string]any{
			"run_id":          id,
			"task_name":       taskName,
			"previous_status": status,
			"method":          r.Method,
			"ip":              httpx.ClientIP(r),
		}
		if ua := r.Header.Get("User-Agent"); ua != "" {
			details["user_agent"] = ua
		}
		h.Audit.MustLog(r.Context(), audit.EventTaskRunStopped, user.ID, details)
	}

	httpx.JSON(w, http.StatusOK, map[string]any{
		"id":           id,
		"status":       updatedStatus,
		"completed_at": httpx.Time(completedAt),
	})
}

// GET /api/runs
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	rows, err := h.DB.Query(r.Context(), runSelect+`
		WHERE t.owner_id = $1
		ORDER BY r.created_at DESC
		LIMIT 100`, user.ID)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to list runs", "error", err, "user_id", user.ID)
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to retrieve runs"})
		return
	}
	defer rows.Close()

	out := []map[string]any{}
	for rows.Next() {
		row, err := scanRun(rows)
		if err != nil {
			httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to retrieve runs"})
			return
		}
		out = append(out, row.json())
	}
	if err := rows.Err(); err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to retrieve runs"})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"runs": out})
}
