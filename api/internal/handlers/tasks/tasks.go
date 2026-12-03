// Package tasks implements the /api/tasks routes.
package tasks

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	tasklib "mcp-relay/api/internal/tasks"
)

const (
	defaultRunsLimit = 20
	maxRunsLimit     = 100
)

// Handler serves task routes.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Auth   *auth.Service
	Audit  *audit.Service
	Log    *slog.Logger
}

// NewHandler builds the task handler.
func NewHandler(db *database.DB, cfg *config.Config, a *auth.Service, au *audit.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Config: cfg, Auth: a, Audit: au, Log: log}
}

// Register mounts the task routes.
func (h *Handler) Register(r chi.Router) {
	r.With(h.Auth.Authenticate).Get("/api/tasks", h.list)
	r.With(h.Auth.Authenticate).Post("/api/tasks", h.create)
	r.With(h.Auth.Authenticate).Get("/api/tasks/{id}", h.get)
	r.With(h.Auth.Authenticate).Put("/api/tasks/{id}", h.update)
	r.With(h.Auth.Authenticate).Delete("/api/tasks/{id}", h.remove)
	r.With(h.Auth.Authenticate).Post("/api/tasks/{id}/run", h.run)
	r.With(h.Auth.Authenticate).Get("/api/tasks/{id}/runs", h.listRuns)
	r.With(h.Auth.Authenticate).Post("/api/tasks/{id}/signed", h.signed)
}

type taskRow struct {
	ID                       string
	Slug                     string
	Name                     string
	Description              *string
	PromptTemplate           string
	DefaultProfileID         *string
	DefaultModelProviderID   *string
	Settings                 []byte
	OutputConfig             []byte
	IsActive                 bool
	CreatedAt                time.Time
	ModifiedAt               time.Time
	DefaultProfileName       *string
	DefaultModelProviderName *string
	DefaultProviderType      *string
	TotalRuns                int
	LatestRun                []byte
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

func taskDetailJSON(t *taskRow) map[string]any {
	return map[string]any{
		"id":                          t.ID,
		"slug":                        t.Slug,
		"name":                        t.Name,
		"description":                 t.Description,
		"prompt_template":             t.PromptTemplate,
		"default_profile_id":          t.DefaultProfileID,
		"default_profile_name":        t.DefaultProfileName,
		"default_model_provider_id":   t.DefaultModelProviderID,
		"default_model_provider_name": t.DefaultModelProviderName,
		"default_provider_type":       t.DefaultProviderType,
		"settings":                    jsonOrNull(t.Settings),
		"output_config":               jsonOrNull(t.OutputConfig),
		"is_active":                   t.IsActive,
		"created_at":                  httpx.ISOString(t.CreatedAt),
		"modified_at":                 httpx.ISOString(t.ModifiedAt),
	}
}

// crudJSON is the response of POST/PUT /tasks (no join columns).
func taskCRUDJSON(t *taskRow) map[string]any {
	return map[string]any{
		"id":                        t.ID,
		"slug":                      t.Slug,
		"name":                      t.Name,
		"description":               t.Description,
		"prompt_template":           t.PromptTemplate,
		"default_profile_id":        t.DefaultProfileID,
		"default_model_provider_id": t.DefaultModelProviderID,
		"settings":                  jsonOrNull(t.Settings),
		"output_config":             jsonOrNull(t.OutputConfig),
		"is_active":                 t.IsActive,
		"created_at":                httpx.ISOString(t.CreatedAt),
		"modified_at":               httpx.ISOString(t.ModifiedAt),
	}
}

func requestAuditDetails(r *http.Request) map[string]any {
	details := map[string]any{
		"method": r.Method,
		"ip":     httpx.ClientIP(r),
	}
	if ua := r.Header.Get("User-Agent"); ua != "" {
		details["user_agent"] = ua
	}
	return details
}

func mergeDetails(base map[string]any, extra map[string]any) map[string]any {
	for k, v := range extra {
		base[k] = v
	}
	return base
}

func writeInternal(w http.ResponseWriter, message string) {
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": message})
}

// replyError represents an explicit `reply.send({error: …})` from a handler.
// Fastify schema-validation failures keep their FST_ERR_VALIDATION shape, while
// values a handler returns itself are serialized as `{"error":"…"}`.
type replyError struct {
	status  int
	message string
}

func (e *replyError) Error() string { return e.message }

func replyErr(status int, message string) *replyError {
	return &replyError{status: status, message: message}
}

// writeHandlerError serializes explicit reply errors with the `{"error": …}`
// envelope and delegates everything else to httpx.WriteError.
func writeHandlerError(w http.ResponseWriter, err error) {
	var reply *replyError
	if errors.As(err, &reply) {
		httpx.JSON(w, reply.status, map[string]any{"error": reply.message})
		return
	}
	httpx.WriteError(w, err)
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return false
}

func (h *Handler) currentUser(w http.ResponseWriter, r *http.Request) *auth.User {
	u := auth.UserFrom(r.Context())
	if u == nil || u.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return nil
	}
	return u
}

// ---------------------------------------------------------------------------
// GET /api/tasks
// ---------------------------------------------------------------------------

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT
			t.id, t.slug, t.name, t.description, t.prompt_template,
			t.default_profile_id, t.default_model_provider_id, t.settings, t.output_config,
			t.is_active, t.created_at, t.modified_at,
			p.name AS default_profile_name,
			mp.name AS default_model_provider_name,
			mp.provider_type AS default_provider_type,
			(SELECT COUNT(*)::int FROM runs r WHERE r.task_id = t.id) AS total_runs,
			(SELECT json_build_object(
				'id', r.id, 'name', r.name, 'slug', r.slug, 'status', r.status,
				'started_at', r.started_at, 'completed_at', r.completed_at,
				'tool_calls_count', r.tool_calls_count)
			 FROM runs r WHERE r.task_id = t.id
			 ORDER BY r.created_at DESC LIMIT 1) AS latest_run
		FROM tasks t
		LEFT JOIN profiles p ON t.default_profile_id = p.id
		LEFT JOIN model_providers mp ON t.default_model_provider_id = mp.id
		JOIN users u ON t.owner_id = u.id
		WHERE t.owner_id = $1
		ORDER BY t.created_at DESC`, user.ID)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to list tasks", "error", err, "user_id", user.ID)
		}
		writeInternal(w, "Failed to retrieve tasks")
		return
	}
	defer rows.Close()

	out := []map[string]any{}
	for rows.Next() {
		var (
			row       taskRow
			totalRuns *int
			latestRun []byte
		)
		if err := rows.Scan(
			&row.ID, &row.Slug, &row.Name, &row.Description, &row.PromptTemplate,
			&row.DefaultProfileID, &row.DefaultModelProviderID, &row.Settings, &row.OutputConfig,
			&row.IsActive, &row.CreatedAt, &row.ModifiedAt,
			&row.DefaultProfileName, &row.DefaultModelProviderName, &row.DefaultProviderType,
			&totalRuns, &latestRun,
		); err != nil {
			if h.Log != nil {
				h.Log.Error("failed to list tasks", "error", err, "user_id", user.ID)
			}
			writeInternal(w, "Failed to retrieve tasks")
			return
		}
		m := taskDetailJSON(&row)
		total := 0
		if totalRuns != nil {
			total = *totalRuns
		}
		m["total_runs"] = total
		m["latest_run"] = jsonOrNull(latestRun)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		writeInternal(w, "Failed to retrieve tasks")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"tasks": out})
}

// ---------------------------------------------------------------------------
// GET /api/tasks/:id
// ---------------------------------------------------------------------------

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	id := httpx.PathParam(r, "id")
	var row taskRow
	err := h.DB.QueryRow(r.Context(), `
		SELECT
			t.id, t.slug, t.name, t.description, t.prompt_template,
			t.default_profile_id, t.default_model_provider_id, t.settings, t.output_config,
			t.is_active, t.created_at, t.modified_at,
			p.name AS default_profile_name,
			mp.name AS default_model_provider_name,
			mp.provider_type AS default_provider_type
		FROM tasks t
		LEFT JOIN profiles p ON t.default_profile_id = p.id
		LEFT JOIN model_providers mp ON t.default_model_provider_id = mp.id
		JOIN users u ON t.owner_id = u.id
		WHERE t.id = $1 AND t.owner_id = $2`, id, user.ID,
	).Scan(
		&row.ID, &row.Slug, &row.Name, &row.Description, &row.PromptTemplate,
		&row.DefaultProfileID, &row.DefaultModelProviderID, &row.Settings, &row.OutputConfig,
		&row.IsActive, &row.CreatedAt, &row.ModifiedAt,
		&row.DefaultProfileName, &row.DefaultModelProviderName, &row.DefaultProviderType,
	)
	if err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Task not found"})
			return
		}
		if h.Log != nil {
			h.Log.Error("failed to get task", "error", err, "user_id", user.ID, "task_id", id)
		}
		writeInternal(w, "Failed to retrieve task")
		return
	}
	httpx.JSON(w, http.StatusOK, taskDetailJSON(&row))
}

// ---------------------------------------------------------------------------
// Body validation
// ---------------------------------------------------------------------------

type taskInput struct {
	Name                   *string
	Description            *string
	PromptTemplate         *string
	DefaultProfileID       *string
	DefaultModelProviderID *string
	Settings               map[string]any
	SettingsSet            bool
	OutputConfig           *tasklib.OutputConfig
	OutputConfigSet        bool
	IsActive               *bool
	Fields                 []string
}

func parseTaskBody(body tasklib.Body, create bool) (*taskInput, error) {
	input := &taskInput{}
	if create {
		for _, required := range []string{"name", "prompt_template", "default_profile_id", "default_model_provider_id"} {
			if err := body.Require(required); err != nil {
				return nil, err
			}
		}
	}

	if name, present, err := body.String("name", "body/name"); err != nil {
		return nil, err
	} else if present {
		if err := tasklib.MinLength("body/name", name, 1); err != nil {
			return nil, err
		}
		if err := tasklib.MaxLength("body/name", name, 100); err != nil {
			return nil, err
		}
		input.Name = &name
		input.Fields = append(input.Fields, "name")
	}

	if description, present, err := body.String("description", "body/description"); err != nil {
		return nil, err
	} else if present {
		if err := tasklib.MaxLength("body/description", description, 500); err != nil {
			return nil, err
		}
		input.Description = &description
		input.Fields = append(input.Fields, "description")
	}

	if prompt, present, err := body.String("prompt_template", "body/prompt_template"); err != nil {
		return nil, err
	} else if present {
		if err := tasklib.MinLength("body/prompt_template", prompt, 1); err != nil {
			return nil, err
		}
		input.PromptTemplate = &prompt
		input.Fields = append(input.Fields, "prompt_template")
	}

	if profileID, present, err := body.String("default_profile_id", "body/default_profile_id"); err != nil {
		return nil, err
	} else if present {
		if err := tasklib.FormatUUID("body/default_profile_id", profileID); err != nil {
			return nil, err
		}
		input.DefaultProfileID = &profileID
		input.Fields = append(input.Fields, "default_profile_id")
	}

	if providerID, present, err := body.String("default_model_provider_id", "body/default_model_provider_id"); err != nil {
		return nil, err
	} else if present {
		if err := tasklib.FormatUUID("body/default_model_provider_id", providerID); err != nil {
			return nil, err
		}
		input.DefaultModelProviderID = &providerID
		input.Fields = append(input.Fields, "default_model_provider_id")
	}

	if settingsBody, present, err := body.Object("settings", "body/settings"); err != nil {
		return nil, err
	} else if present {
		if err := validateSettings(settingsBody); err != nil {
			return nil, err
		}
		settings, _, _ := body.Any("settings")
		input.Settings = map[string]any{}
		if m, ok := settings.(map[string]any); ok {
			input.Settings = m
		}
		// AJV coerceTypes turns "1024" into 1024 before the value is stored.
		if raw, ok := input.Settings["max_tokens"].(string); ok {
			if n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
				input.Settings["max_tokens"] = n
			}
		}
		input.SettingsSet = true
		input.Fields = append(input.Fields, "settings")
	}

	if raw, present := body["output_config"]; present {
		if string(raw) == "null" {
			return nil, httpx.Validation("body/output_config must be object")
		}
		outputConfig, err := parseOutputConfigBody(body)
		if err != nil {
			return nil, err
		}
		input.OutputConfig = outputConfig
		input.OutputConfigSet = true
		input.Fields = append(input.Fields, "output_config")
	}

	if isActive, present, err := body.Bool("is_active", "body/is_active"); err != nil {
		return nil, err
	} else if present {
		input.IsActive = &isActive
		input.Fields = append(input.Fields, "is_active")
	}

	return input, nil
}

func validateSettings(settings tasklib.Body) error {
	if maxTokens, present, err := settings.Number("max_tokens", "body/settings/max_tokens"); err != nil {
		return err
	} else if present {
		if err := tasklib.Minimum("body/settings/max_tokens", maxTokens, 1); err != nil {
			return err
		}
	}
	if _, _, err := settings.String("system_prompt", "body/settings/system_prompt"); err != nil {
		return err
	}
	return nil
}

func parseOutputConfigBody(body tasklib.Body) (*tasklib.OutputConfig, error) {
	ocBody, _, err := body.Object("output_config", "body/output_config")
	if err != nil {
		return nil, err
	}
	for _, required := range []string{"action", "config"} {
		if !ocBody.Has(required) {
			return nil, httpx.Validation("body/output_config must have required property '" + required + "'")
		}
	}
	action, _, err := ocBody.String("action", "body/output_config/action")
	if err != nil {
		return nil, err
	}
	if err := tasklib.Enum("body/output_config/action", action,
		tasklib.ActionLog, tasklib.ActionStructured, tasklib.ActionEmail, tasklib.ActionWebhook, tasklib.ActionTask); err != nil {
		return nil, err
	}
	if string(ocBody["config"]) == "null" {
		return nil, httpx.Validation("body/output_config/config must be object")
	}
	configBody, _, err := ocBody.Object("config", "body/output_config/config")
	if err != nil {
		return nil, err
	}
	config := map[string]any{}
	if raw, ok := ocBody["config"]; ok {
		_ = json.Unmarshal(raw, &config)
	}

	if email, present, err := configBody.String("email", "body/output_config/config/email"); err != nil {
		return nil, err
	} else if present {
		if err := tasklib.FormatEmail("body/output_config/config/email", email); err != nil {
			return nil, err
		}
	}
	if schema, present, err := configBody.String("schema", "body/output_config/config/schema"); err != nil {
		return nil, err
	} else if present {
		if err := tasklib.MaxLength("body/output_config/config/schema", schema, tasklib.MaxSchemaSizeChars); err != nil {
			return nil, err
		}
	}
	if rawURL, present, err := configBody.String("url", "body/output_config/config/url"); err != nil {
		return nil, err
	} else if present {
		if err := tasklib.FormatURI("body/output_config/config/url", rawURL); err != nil {
			return nil, err
		}
	}
	if headersRaw, present := configBody["headers"]; present {
		var headers map[string]any
		if err := json.Unmarshal(headersRaw, &headers); err != nil || headers == nil {
			return nil, httpx.Validation("body/output_config/config/headers must be object")
		}
		for key, value := range headers {
			if _, ok := value.(string); !ok {
				return nil, httpx.Validation("body/output_config/config/headers/" + key + " must be string")
			}
		}
	}
	if target, present, err := configBody.String("task", "body/output_config/config/task"); err != nil {
		return nil, err
	} else if present {
		if err := tasklib.MinLength("body/output_config/config/task", target, 1); err != nil {
			return nil, err
		}
	}

	oc := &tasklib.OutputConfig{Action: action, Config: config}
	if message := tasklib.ValidateOutputConfig(oc); message != "" {
		return nil, replyErr(http.StatusBadRequest, message)
	}
	return oc, nil
}

// validateChainOnCreate mirrors the create-time target checks.
func (h *Handler) validateChainOnCreate(r *http.Request, oc *tasklib.OutputConfig, userID string) error {
	if oc == nil || oc.Action != tasklib.ActionTask {
		return nil
	}
	target, _ := oc.Config["task"].(string)
	if target == "" {
		return nil
	}
	var (
		targetID string
		ownerID  string
		active   bool
	)
	err := h.DB.QueryRow(r.Context(), `SELECT id, owner_id, is_active FROM tasks WHERE slug = $1`, target).
		Scan(&targetID, &ownerID, &active)
	if err != nil {
		if database.IsNoRows(err) {
			return replyErr(http.StatusBadRequest, "Target task does not exist")
		}
		return err
	}
	if ownerID != userID {
		return replyErr(http.StatusBadRequest, "Target task must belong to the same user")
	}
	if !active {
		return replyErr(http.StatusBadRequest, "Target task is not active")
	}
	return nil
}

func (h *Handler) validateProfile(r *http.Request, profileID, userID string) error {
	var id string
	err := h.DB.QueryRow(r.Context(), `SELECT id FROM profiles WHERE id = $1 AND user_id = $2`, profileID, userID).Scan(&id)
	if err != nil {
		if database.IsNoRows(err) {
			return replyErr(http.StatusNotFound, "Profile not found")
		}
		return err
	}
	return nil
}

func (h *Handler) validateProvider(r *http.Request, providerID string) error {
	var id string
	err := h.DB.QueryRow(r.Context(), `SELECT id FROM model_providers WHERE id = $1`, providerID).Scan(&id)
	if err != nil {
		if database.IsNoRows(err) {
			return replyErr(http.StatusNotFound, "Model provider not found")
		}
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// POST /api/tasks
// ---------------------------------------------------------------------------

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	if user.Username == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}
	body, err := tasklib.DecodeObjectBody(r)
	if err != nil {
		writeHandlerError(w, err)
		return
	}
	input, err := parseTaskBody(tasklib.Body(body), true)
	if err != nil {
		writeHandlerError(w, err)
		return
	}
	if err := h.validateChainOnCreate(r, input.OutputConfig, user.ID); err != nil {
		writeHandlerError(w, err)
		return
	}
	if err := h.validateProfile(r, *input.DefaultProfileID, user.ID); err != nil {
		writeHandlerError(w, err)
		return
	}
	if err := h.validateProvider(r, *input.DefaultModelProviderID); err != nil {
		writeHandlerError(w, err)
		return
	}

	slug := tasklib.TaskSlug(user.Username, *input.Name)
	var existing string
	if err := h.DB.QueryRow(r.Context(), `SELECT id FROM tasks WHERE slug = $1`, slug).Scan(&existing); err == nil {
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": "A task with this name already exists"})
		return
	}

	var description any
	if input.Description != nil && *input.Description != "" {
		description = *input.Description
	}
	settings := input.Settings
	if settings == nil {
		settings = map[string]any{}
	}
	var outputConfigArg any
	if input.OutputConfig != nil {
		raw, err := json.Marshal(input.OutputConfig)
		if err != nil {
			writeInternal(w, "Failed to create task")
			return
		}
		outputConfigArg = json.RawMessage(raw)
	}

	var row taskRow
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO tasks (
			slug, name, description, prompt_template, default_profile_id,
			default_model_provider_id, settings, output_config, owner_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, slug, name, description, prompt_template, default_profile_id,
			default_model_provider_id, settings, output_config, is_active, created_at, modified_at`,
		slug, *input.Name, description, *input.PromptTemplate, *input.DefaultProfileID,
		*input.DefaultModelProviderID, settings, outputConfigArg, user.ID,
	).Scan(
		&row.ID, &row.Slug, &row.Name, &row.Description, &row.PromptTemplate,
		&row.DefaultProfileID, &row.DefaultModelProviderID, &row.Settings, &row.OutputConfig,
		&row.IsActive, &row.CreatedAt, &row.ModifiedAt,
	)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to create task", "error", err, "user_id", user.ID)
		}
		if isUniqueViolation(err) {
			httpx.JSON(w, http.StatusConflict, map[string]any{"error": "A task with this name already exists"})
			return
		}
		writeInternal(w, "Failed to create task")
		return
	}

	if h.Audit != nil {
		h.Audit.MustLog(r.Context(), audit.EventTaskCreated, user.ID, mergeDetails(requestAuditDetails(r), map[string]any{
			"task_id":   row.ID,
			"task_name": row.Name,
			"slug":      row.Slug,
		}))
	}
	httpx.JSON(w, http.StatusOK, taskCRUDJSON(&row))
}

// ---------------------------------------------------------------------------
// PUT /api/tasks/:id
// ---------------------------------------------------------------------------

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	if user.Username == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}
	id := httpx.PathParam(r, "id")
	body, err := tasklib.DecodeObjectBody(r)
	if err != nil {
		writeHandlerError(w, err)
		return
	}
	input, err := parseTaskBody(tasklib.Body(body), false)
	if err != nil {
		writeHandlerError(w, err)
		return
	}

	// Output-config task chaining is validated before the ownership lookup, as
	// in the Node implementation (an invalid UUID surfaces as a chain error).
	if input.OutputConfigSet && input.OutputConfig != nil && input.OutputConfig.Action == tasklib.ActionTask {
		target, _ := input.OutputConfig.Config["task"].(string)
		if target != "" {
			result := tasklib.ValidateTaskChain(r.Context(), h.DB, id, target, user.ID)
			if !result.Valid {
				httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": result.Error})
				return
			}
		}
	}

	var existingSlug string
	if err := h.DB.QueryRow(r.Context(), `SELECT slug FROM tasks WHERE id = $1 AND owner_id = $2`, id, user.ID).Scan(&existingSlug); err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Task not found"})
			return
		}
		if h.Log != nil {
			h.Log.Error("failed to update task", "error", err, "user_id", user.ID, "task_id", id)
		}
		writeInternal(w, "Failed to update task")
		return
	}

	updates := []string{}
	args := []any{id, user.ID}
	paramIndex := 3

	if input.Name != nil {
		newSlug := tasklib.TaskSlug(user.Username, *input.Name)
		if newSlug != existingSlug {
			var conflict string
			if err := h.DB.QueryRow(r.Context(), `SELECT id FROM tasks WHERE slug = $1 AND id != $2`, newSlug, id).Scan(&conflict); err == nil {
				httpx.JSON(w, http.StatusConflict, map[string]any{"error": "A task with this name already exists"})
				return
			}
			updates = append(updates, "slug = $"+strconv.Itoa(paramIndex))
			args = append(args, newSlug)
			paramIndex++
		}
		updates = append(updates, "name = $"+strconv.Itoa(paramIndex))
		args = append(args, *input.Name)
		paramIndex++
	}
	if input.Description != nil {
		updates = append(updates, "description = $"+strconv.Itoa(paramIndex))
		args = append(args, *input.Description)
		paramIndex++
	}
	if input.PromptTemplate != nil {
		updates = append(updates, "prompt_template = $"+strconv.Itoa(paramIndex))
		args = append(args, *input.PromptTemplate)
		paramIndex++
	}
	if input.DefaultProfileID != nil {
		if err := h.validateProfile(r, *input.DefaultProfileID, user.ID); err != nil {
			writeHandlerError(w, err)
			return
		}
		updates = append(updates, "default_profile_id = $"+strconv.Itoa(paramIndex))
		args = append(args, *input.DefaultProfileID)
		paramIndex++
	}
	if input.DefaultModelProviderID != nil {
		if err := h.validateProvider(r, *input.DefaultModelProviderID); err != nil {
			writeHandlerError(w, err)
			return
		}
		updates = append(updates, "default_model_provider_id = $"+strconv.Itoa(paramIndex))
		args = append(args, *input.DefaultModelProviderID)
		paramIndex++
	}
	if input.SettingsSet {
		updates = append(updates, "settings = $"+strconv.Itoa(paramIndex))
		args = append(args, input.Settings)
		paramIndex++
	}
	if input.OutputConfigSet {
		var value any
		if input.OutputConfig != nil {
			raw, err := json.Marshal(input.OutputConfig)
			if err != nil {
				writeInternal(w, "Failed to update task")
				return
			}
			value = json.RawMessage(raw)
		}
		updates = append(updates, "output_config = $"+strconv.Itoa(paramIndex))
		args = append(args, value)
		paramIndex++
	}
	if input.IsActive != nil {
		updates = append(updates, "is_active = $"+strconv.Itoa(paramIndex))
		args = append(args, *input.IsActive)
		paramIndex++
	}

	if len(updates) == 0 {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "No fields to update"})
		return
	}

	query := `UPDATE tasks SET ` + strings.Join(updates, ", ") + `
		WHERE id = $1 AND owner_id = $2
		RETURNING id, slug, name, description, prompt_template, default_profile_id,
			default_model_provider_id, settings, output_config, is_active, created_at, modified_at`

	var row taskRow
	err = h.DB.QueryRow(r.Context(), query, args...).Scan(
		&row.ID, &row.Slug, &row.Name, &row.Description, &row.PromptTemplate,
		&row.DefaultProfileID, &row.DefaultModelProviderID, &row.Settings, &row.OutputConfig,
		&row.IsActive, &row.CreatedAt, &row.ModifiedAt,
	)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to update task", "error", err, "user_id", user.ID, "task_id", id)
		}
		if isUniqueViolation(err) {
			httpx.JSON(w, http.StatusConflict, map[string]any{"error": "A task with this name already exists"})
			return
		}
		writeInternal(w, "Failed to update task")
		return
	}

	if h.Audit != nil {
		h.Audit.MustLog(r.Context(), audit.EventTaskUpdated, user.ID, mergeDetails(requestAuditDetails(r), map[string]any{
			"task_id":        row.ID,
			"task_name":      row.Name,
			"updated_fields": input.Fields,
		}))
	}
	httpx.JSON(w, http.StatusOK, taskCRUDJSON(&row))
}

// ---------------------------------------------------------------------------
// DELETE /api/tasks/:id
// ---------------------------------------------------------------------------

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	id := httpx.PathParam(r, "id")
	var taskName, slug string
	if err := h.DB.QueryRow(r.Context(), `SELECT name, slug FROM tasks WHERE id = $1 AND owner_id = $2`, id, user.ID).
		Scan(&taskName, &slug); err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Task not found"})
			return
		}
		if h.Log != nil {
			h.Log.Error("failed to delete task", "error", err, "user_id", user.ID, "task_id", id)
		}
		writeInternal(w, "Failed to delete task")
		return
	}
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM tasks WHERE id = $1 AND owner_id = $2`, id, user.ID)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to delete task", "error", err, "user_id", user.ID, "task_id", id)
		}
		writeInternal(w, "Failed to delete task")
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Task not found"})
		return
	}
	if h.Audit != nil {
		h.Audit.MustLog(r.Context(), audit.EventTaskDeleted, user.ID, mergeDetails(requestAuditDetails(r), map[string]any{
			"task_id":   id,
			"task_name": taskName,
			"slug":      slug,
		}))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

// ---------------------------------------------------------------------------
// POST /api/tasks/:id/run
// ---------------------------------------------------------------------------

func (h *Handler) run(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	id := httpx.PathParam(r, "id")
	body, err := tasklib.DecodeObjectBody(r)
	if err != nil {
		writeHandlerError(w, err)
		return
	}
	parsed := tasklib.Body(body)

	var runNameOverride *string
	if name, present, err := parsed.String("name", "body/name"); err != nil {
		writeHandlerError(w, err)
		return
	} else if present {
		if err := tasklib.MinLength("body/name", name, 1); err != nil {
			writeHandlerError(w, err)
			return
		}
		if err := tasklib.MaxLength("body/name", name, 100); err != nil {
			writeHandlerError(w, err)
			return
		}
		runNameOverride = &name
	}
	var payload map[string]any
	if _, present, err := parsed.Object("payload", "body/payload"); err != nil {
		writeHandlerError(w, err)
		return
	} else if present {
		value, _, _ := parsed.Any("payload")
		payload, _ = value.(map[string]any)
	}
	var profileOverride *string
	if profileID, present, err := parsed.String("profile_id", "body/profile_id"); err != nil {
		writeHandlerError(w, err)
		return
	} else if present {
		if err := tasklib.FormatUUID("body/profile_id", profileID); err != nil {
			writeHandlerError(w, err)
			return
		}
		profileOverride = &profileID
	}
	var providerOverride *string
	if providerID, present, err := parsed.String("model_provider_id", "body/model_provider_id"); err != nil {
		writeHandlerError(w, err)
		return
	} else if present {
		if err := tasklib.FormatUUID("body/model_provider_id", providerID); err != nil {
			writeHandlerError(w, err)
			return
		}
		providerOverride = &providerID
	}

	var (
		taskSlug        string
		defaultProfile  *string
		defaultProvider *string
	)
	err = h.DB.QueryRow(r.Context(), `
		SELECT slug, default_profile_id, default_model_provider_id
		FROM tasks WHERE id = $1 AND owner_id = $2 AND is_active = true`, id, user.ID,
	).Scan(&taskSlug, &defaultProfile, &defaultProvider)
	if err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Task not found or inactive"})
			return
		}
		if h.Log != nil {
			h.Log.Error("failed to create task run", "error", err, "user_id", user.ID, "task_id", id)
		}
		writeInternal(w, "Failed to create task run")
		return
	}

	var profileID, providerID *string
	if profileOverride != nil {
		profileID = profileOverride
	} else {
		profileID = defaultProfile
	}
	if providerOverride != nil {
		providerID = providerOverride
	} else {
		providerID = defaultProvider
	}

	if profileID == nil {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err := h.validateProfile(r, *profileID, user.ID); err != nil {
		writeHandlerError(w, err)
		return
	}
	if providerID == nil {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Model provider not found"})
		return
	}
	if err := h.validateProvider(r, *providerID); err != nil {
		writeHandlerError(w, err)
		return
	}

	runName := "run-" + strconv.FormatInt(time.Now().UnixMilli(), 10)
	if runNameOverride != nil {
		runName = *runNameOverride
	}
	var existingRun string
	if err := h.DB.QueryRow(r.Context(), `SELECT id FROM runs WHERE task_id = $1 AND name = $2`, id, runName).Scan(&existingRun); err == nil {
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": "A run with this name already exists for this task"})
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}

	var row runRow
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO runs (task_id, name, slug, profile_id, model_provider_id, payload, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'pending')
		RETURNING id, slug, task_id, name, profile_id, model_provider_id, status::text,
			payload, inference_turns, COALESCE(tool_calls_count, 0), output,
			started_at, completed_at, created_at, modified_at`,
		id, runName, taskSlug+"/"+runName, profileID, providerID, payload,
	).Scan(
		&row.ID, &row.Slug, &row.TaskID, &row.Name, &row.ProfileID, &row.ModelProviderID, &row.Status,
		&row.Payload, &row.InferenceTurns, &row.ToolCallsCount, &row.Output,
		&row.StartedAt, &row.CompletedAt, &row.CreatedAt, &row.ModifiedAt,
	)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to create task run", "error", err, "user_id", user.ID, "task_id", id)
		}
		if isUniqueViolation(err) {
			httpx.JSON(w, http.StatusConflict, map[string]any{"error": "A run with this name already exists for this task"})
			return
		}
		writeInternal(w, "Failed to create task run")
		return
	}

	if h.Audit != nil {
		h.Audit.MustLog(r.Context(), audit.EventTaskRunCreated, user.ID, mergeDetails(requestAuditDetails(r), map[string]any{
			"task_id":           id,
			"run_id":            row.ID,
			"run_name":          runName,
			"profile_id":        profileID,
			"model_provider_id": providerID,
		}))
	}
	httpx.JSON(w, http.StatusOK, runCRUDJSON(&row))
}

// runRow is a runs row shared by the task-run and runs handlers.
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

func runCRUDJSON(row *runRow) map[string]any {
	return map[string]any{
		"id":                row.ID,
		"slug":              row.Slug,
		"task_id":           row.TaskID,
		"name":              row.Name,
		"profile_id":        row.ProfileID,
		"model_provider_id": row.ModelProviderID,
		"status":            row.Status,
		"payload":           jsonOrNull(row.Payload),
		"inference_turns":   jsonOrNull(row.InferenceTurns),
		"tool_calls_count":  row.ToolCallsCount,
		"output":            row.Output,
		"started_at":        httpx.Time(row.StartedAt),
		"completed_at":      httpx.Time(row.CompletedAt),
		"created_at":        httpx.ISOString(row.CreatedAt),
		"modified_at":       httpx.ISOString(row.ModifiedAt),
	}
}

func runDetailJSON(row *runRow) map[string]any {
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

// ---------------------------------------------------------------------------
// GET /api/tasks/:id/runs
// ---------------------------------------------------------------------------

func (h *Handler) listRuns(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	id := httpx.PathParam(r, "id")

	limit, err := parseRunsLimit(r)
	if err != nil {
		writeInternal(w, "Failed to retrieve task runs")
		return
	}

	var taskID string
	if err := h.DB.QueryRow(r.Context(), `SELECT id FROM tasks WHERE id = $1 AND owner_id = $2`, id, user.ID).Scan(&taskID); err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Task not found"})
			return
		}
		writeInternal(w, "Failed to retrieve task runs")
		return
	}

	cursorDate, cursorID, hasCursor, cursorOK := parseCursor(r)
	if !cursorOK {
		writeInternal(w, "Failed to retrieve task runs")
		return
	}

	baseQuery := `
		SELECT r.id, r.slug, r.task_id, r.name, r.profile_id, p.name AS profile_name,
			r.model_provider_id, mp.name AS model_provider_name, mp.provider_type,
			r.status::text, r.payload, r.inference_turns, COALESCE(r.tool_calls_count, 0),
			r.output, r.started_at, r.completed_at, r.created_at, r.modified_at
		FROM runs r
		LEFT JOIN profiles p ON r.profile_id = p.id
		LEFT JOIN model_providers mp ON r.model_provider_id = mp.id
		WHERE r.task_id = $1`
	args := []any{taskID, limit + 1}
	if hasCursor {
		baseQuery += ` AND (r.created_at < $3 OR (r.created_at = $3 AND r.id < $4))`
		args = append(args, cursorDate, cursorID)
	}
	baseQuery += ` ORDER BY r.created_at DESC, r.id DESC LIMIT $2`

	rows, err := h.DB.Query(r.Context(), baseQuery, args...)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to get task runs", "error", err, "user_id", user.ID, "task_id", id)
		}
		writeInternal(w, "Failed to retrieve task runs")
		return
	}
	defer rows.Close()

	runs := []*runRow{}
	for rows.Next() {
		var row runRow
		if err := rows.Scan(
			&row.ID, &row.Slug, &row.TaskID, &row.Name, &row.ProfileID, &row.ProfileName,
			&row.ModelProviderID, &row.ModelProviderName, &row.ProviderType,
			&row.Status, &row.Payload, &row.InferenceTurns, &row.ToolCallsCount,
			&row.Output, &row.StartedAt, &row.CompletedAt, &row.CreatedAt, &row.ModifiedAt,
		); err != nil {
			writeInternal(w, "Failed to retrieve task runs")
			return
		}
		runs = append(runs, &row)
	}
	if err := rows.Err(); err != nil {
		writeInternal(w, "Failed to retrieve task runs")
		return
	}

	hasMore := len(runs) > limit
	if hasMore {
		runs = runs[:limit]
	}
	var nextCursor any
	if hasMore && len(runs) > 0 {
		last := runs[len(runs)-1]
		nextCursor = base64.StdEncoding.EncodeToString([]byte(httpx.ISOString(last.CreatedAt) + "|" + last.ID))
	}

	var total int64
	if err := h.DB.QueryRow(r.Context(), `SELECT COUNT(*) FROM runs WHERE task_id = $1`, taskID).Scan(&total); err != nil {
		total = 0
	}

	runsJSON := make([]map[string]any, 0, len(runs))
	for _, row := range runs {
		runsJSON = append(runsJSON, map[string]any{
			"id":                  row.ID,
			"slug":                row.Slug,
			"task_id":             row.TaskID,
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
		})
	}

	httpx.JSON(w, http.StatusOK, map[string]any{
		"runs": runsJSON,
		"pagination": map[string]any{
			"cursor":  nextCursor,
			"hasNext": hasMore,
			"total":   total,
			"limit":   limit,
		},
	})
}

// parseRunsLimit reproduces the JS Math.min(limit || 20, 100) semantics. A
// negative, fractional or NaN value produces a PostgreSQL error in the original
// implementation, so it is reported as a generic 500.
func parseRunsLimit(r *http.Request) (int, error) {
	values, ok := r.URL.Query()["limit"]
	if !ok || len(values) == 0 || values[0] == "" {
		return defaultRunsLimit, nil
	}
	if len(values) > 1 {
		return 0, errors.New("invalid limit")
	}
	raw := values[0]
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, errors.New("invalid limit")
	}
	limit := math.Min(f, maxRunsLimit)
	if limit < 0 || limit != math.Trunc(limit) {
		return 0, errors.New("invalid limit")
	}
	return int(limit), nil
}

// parseCursor decodes the base64 `created_at_iso|run_id` cursor. A malformed
// date maps to a PostgreSQL error in the original implementation (500); the
// decoder here reports that via cursorOK=false.
func parseCursor(r *http.Request) (time.Time, any, bool, bool) {
	cursor := r.URL.Query().Get("cursor")
	if cursor == "" {
		return time.Time{}, nil, false, true
	}
	decoded, err := base64.StdEncoding.DecodeString(cursor)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(cursor)
		if err != nil {
			return time.Time{}, nil, false, false
		}
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	date, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, nil, false, false
	}
	if len(parts) == 2 && parts[1] != "" {
		return date, parts[1], true, true
	}
	return date, nil, true, true
}

// ---------------------------------------------------------------------------
// POST /api/tasks/:id/signed
// ---------------------------------------------------------------------------

func (h *Handler) signed(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	if user.Username == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}
	id := httpx.PathParam(r, "id")
	body, err := tasklib.DecodeObjectBody(r)
	if err != nil {
		writeHandlerError(w, err)
		return
	}
	parsed := tasklib.Body(body)
	var expiresIn *float64
	if value, present, err := parsed.Number("expiresIn", "body/expiresIn"); err != nil {
		writeHandlerError(w, err)
		return
	} else if present {
		if err := tasklib.Minimum("body/expiresIn", value, 60); err != nil {
			writeHandlerError(w, err)
			return
		}
		if err := tasklib.Maximum("body/expiresIn", value, 31536000); err != nil {
			writeHandlerError(w, err)
			return
		}
		expiresIn = &value
	}

	var taskName, slug string
	if err := h.DB.QueryRow(r.Context(), `SELECT name, slug FROM tasks WHERE id = $1 AND owner_id = $2`, id, user.ID).
		Scan(&taskName, &slug); err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Task not found"})
			return
		}
		writeInternal(w, "Failed to generate signed URL")
		return
	}
	segments := strings.Split(slug, "/")
	if len(segments) < 2 || segments[1] == "" {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Invalid task slug format"})
		return
	}

	signer := tasklib.NewWebhookSigner(h.Config)
	signedURL, expiresAt := signer.CreateSignedURL(user.Username, segments[1], expiresIn)

	if h.Audit != nil {
		var expiresAudit any
		if expiresAt != nil {
			expiresAudit = *expiresAt
		}
		h.Audit.MustLog(r.Context(), audit.EventWebhookURLGenerated, user.ID, mergeDetails(requestAuditDetails(r), map[string]any{
			"task_id":    id,
			"task_name":  taskName,
			"expires_at": expiresAudit,
		}))
	}

	response := map[string]any{"url": signedURL}
	if expiresAt != nil {
		response["expiresAt"] = *expiresAt
	}
	httpx.JSON(w, http.StatusOK, response)
}
