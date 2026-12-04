// Package guardrailhandlers implements the guardrail provider CRUD API under
// /api/guardrails/providers and the guardrail test endpoint. Providers are
// admin-managed (manage-registry): their auth value is written once and never
// returned.
package guardrailhandlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/guardrails"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/security"
)

// Handler serves the guardrail provider routes.
type Handler struct {
	DB     *database.DB
	Secret string // IRON_SECRET, used to seal provider credentials
	Auth   *auth.Service
	RBAC   *rbac.Service
	Audit  *audit.Service
	Log    logger
}

// logger is the slice of slog the handler needs (keeps the handler testable).
type logger interface {
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
}

// New builds the handler.
func New(db *database.DB, secret string, a *auth.Service, rb *rbac.Service, au *audit.Service, log logger) *Handler {
	return &Handler{DB: db, Secret: secret, Auth: a, RBAC: rb, Audit: au, Log: log}
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	authed := h.authMiddleware()
	admin := h.adminMiddleware()
	r.With(authed, admin).Get("/api/guardrails/providers", h.list)
	r.With(authed, admin).Post("/api/guardrails/providers", h.create)
	r.With(authed, admin).Put("/api/guardrails/providers/{id}", h.update)
	r.With(authed, admin).Delete("/api/guardrails/providers/{id}", h.delete)
	r.With(authed, admin).Post("/api/guardrails/test", h.test)
	r.With(authed, admin).Get("/api/guardrails/settings", h.getSettings)
	r.With(authed, admin).Put("/api/guardrails/settings", h.putSettings)
}

// settings are the chain-wide guardrail settings kept in gateway_settings.
type settings struct {
	ToolResultInjection string `json:"tool_result_injection"` // "flag" | "block"
}

func (h *Handler) readSettings(ctx context.Context) (settings, error) {
	var v string
	err := h.DB.QueryRow(ctx, `
		SELECT COALESCE((SELECT value #>> '{}' FROM gateway_settings WHERE key = $1), '')`,
		guardrails.SettingInjection).Scan(&v)
	if v != "block" {
		v = "flag"
	}
	return settings{ToolResultInjection: v}, err
}

func (h *Handler) getSettings(w http.ResponseWriter, r *http.Request) {
	s, err := h.readSettings(r.Context())
	if err != nil {
		h.fail(w, "Failed to read guardrail settings", err)
		return
	}
	httpx.JSON(w, http.StatusOK, s)
}

func (h *Handler) putSettings(w http.ResponseWriter, r *http.Request) {
	var body settings
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpx.WriteError(w, httpx.Validation("body must be a JSON object"))
		return
	}
	if body.ToolResultInjection != "flag" && body.ToolResultInjection != "block" {
		httpx.WriteError(w, httpx.Validation("body/tool_result_injection must be one of flag, block"))
		return
	}
	uid := ""
	if u := auth.UserFrom(r.Context()); u != nil {
		uid = u.ID
	}
	raw, _ := json.Marshal(body.ToolResultInjection)
	if _, err := h.DB.Exec(r.Context(), `
		INSERT INTO gateway_settings (key, value, updated_by, updated_at) VALUES ($1, $2::jsonb, NULLIF($3, '')::uuid, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		guardrails.SettingInjection, string(raw), uid); err != nil {
		h.fail(w, "Failed to save guardrail settings", err)
		return
	}
	h.auditLog(r.Context(), "guardrail_settings_updated", "", map[string]any{"tool_result_injection": body.ToolResultInjection})
	h.getSettings(w, r)
}

// authMiddleware is the session authentication; tests override it.
func (h *Handler) authMiddleware() func(http.Handler) http.Handler {
	if h.Auth == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return h.Auth.Authenticate
}

// adminMiddleware is the capability check; tests override it.
func (h *Handler) adminMiddleware() func(http.Handler) http.Handler {
	if h.RBAC == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return h.RBAC.RequireRegistryManager
}

// provider is one guardrail provider as the API returns it. The auth value is
// write-only: has_auth says whether one is stored.
type provider struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	URL       string   `json:"url"`
	HasAuth   bool     `json:"has_auth"`
	Phases    []string `json:"phases"`
	Action    string   `json:"action"`
	TimeoutMS int      `json:"timeout_ms"`
	FailMode  string   `json:"fail_mode"`
	Enabled   bool     `json:"enabled"`
	Order     int      `json:"order"`
}

// input is the writable shape of a provider. ClearAuth is set when the client
// sends auth: "" — it clears the stored credential.
type input struct {
	Name      *string   `json:"name"`
	Kind      *string   `json:"kind"`
	URL       *string   `json:"url"`
	Auth      *string   `json:"auth"` // write-only
	Phases    *[]string `json:"phases"`
	Action    *string   `json:"action"`
	TimeoutMS *int      `json:"timeout_ms"`
	FailMode  *string   `json:"fail_mode"`
	Enabled   *bool     `json:"enabled"`
	Order     *int      `json:"order"`

	ClearAuth bool `json:"-"`
}

var validPhases = map[string]bool{
	string(guardrails.PhaseToolRequest):  true,
	string(guardrails.PhaseToolResponse): true,
	string(guardrails.PhaseA2ARequest):   true,
	string(guardrails.PhaseA2AResponse):  true,
}

var validActions = map[string]bool{
	string(guardrails.ActionBlock):  true,
	string(guardrails.ActionRedact): true,
	string(guardrails.ActionFlag):   true,
}

// validate returns the first problem with the input, or "".
func (in *input) validate(create bool) string {
	if create && (in.Name == nil || strings.TrimSpace(*in.Name) == "") {
		return "name is required"
	}
	if in.Kind != nil && *in.Kind != guardrails.KindWebhook && *in.Kind != guardrails.KindOpenAIModeration {
		return "kind must be webhook or openai_moderation"
	}
	if create && in.URL == nil || (in.URL != nil && !strings.HasPrefix(*in.URL, "http://") && !strings.HasPrefix(*in.URL, "https://")) {
		return "url must be an http(s) URL"
	}
	if in.Phases != nil {
		if len(*in.Phases) == 0 {
			return "at least one phase is required"
		}
		for _, p := range *in.Phases {
			if !validPhases[p] {
				return "unknown phase " + p
			}
		}
	}
	if in.Action != nil && !validActions[*in.Action] {
		return "action must be block, redact or flag"
	}
	if in.TimeoutMS != nil && (*in.TimeoutMS < 100 || *in.TimeoutMS > 30000) {
		return "timeout_ms must be between 100 and 30000"
	}
	if in.FailMode != nil && *in.FailMode != guardrails.FailOpen && *in.FailMode != guardrails.FailClosed {
		return "fail_mode must be open or closed"
	}
	return ""
}

const providerColumns = `id::text, name, kind, url, auth_enc IS NOT NULL, phases, action, timeout_ms, fail_mode, enabled, "order"`

func scanProvider(row interface{ Scan(...any) error }) (provider, error) {
	var p provider
	err := row.Scan(&p.ID, &p.Name, &p.Kind, &p.URL, &p.HasAuth, &p.Phases, &p.Action, &p.TimeoutMS, &p.FailMode, &p.Enabled, &p.Order)
	return p, err
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Query(r.Context(), `SELECT `+providerColumns+` FROM guardrail_providers ORDER BY "order", name`)
	if err != nil {
		h.fail(w, "failed to list guardrail providers", err)
		return
	}
	defer rows.Close()
	out := []provider{}
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			h.fail(w, "failed to list guardrail providers", err)
			return
		}
		out = append(out, p)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"providers": out})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var in input
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		httpx.WriteError(w, httpx.Validation("body must be a JSON object"))
		return
	}
	if msg := in.validate(true); msg != "" {
		httpx.WriteError(w, httpx.Validation(msg))
		return
	}
	var authEnc *string
	if in.Auth != nil && strings.TrimSpace(*in.Auth) != "" {
		sealed, err := security.IronSeal(strings.TrimSpace(*in.Auth), h.Secret)
		if err != nil {
			h.fail(w, "failed to seal the provider credential", err)
			return
		}
		authEnc = &sealed
	}
	p, err := scanProvider(h.DB.QueryRow(r.Context(), `
		INSERT INTO guardrail_providers (name, kind, url, auth_enc, phases, action, timeout_ms, fail_mode, enabled, "order")
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, COALESCE($9, true), COALESCE($10, 0))
		RETURNING `+providerColumns,
		strings.TrimSpace(*in.Name), in.kind(guardrails.KindWebhook), *in.URL, authEnc,
		in.phases(), in.action(string(guardrails.ActionFlag)), in.timeout(3000),
		in.failMode(guardrails.FailOpen), in.Enabled, in.Order))
	if err != nil {
		h.fail(w, "failed to create the guardrail provider", err)
		return
	}
	h.auditLog(r.Context(), "guardrail_provider_created", p.ID, map[string]any{"name": p.Name})
	httpx.JSON(w, http.StatusCreated, p)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in input
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		httpx.WriteError(w, httpx.Validation("body must be a JSON object"))
		return
	}
	if msg := in.validate(false); msg != "" {
		httpx.WriteError(w, httpx.Validation(msg))
		return
	}
	if in.Auth != nil && strings.TrimSpace(*in.Auth) == "" {
		in.ClearAuth = true // sending an empty auth clears it
	}
	var authEnc *string
	if in.Auth != nil {
		if strings.TrimSpace(*in.Auth) == "" {
			authEnc = nil
		} else {
			sealed, err := security.IronSeal(strings.TrimSpace(*in.Auth), h.Secret)
			if err != nil {
				h.fail(w, "failed to seal the provider credential", err)
				return
			}
			authEnc = &sealed
		}
	}
	p, err := scanProvider(h.DB.QueryRow(r.Context(), `
		UPDATE guardrail_providers SET
		       name = COALESCE($2, name),
		       kind = COALESCE($3, kind),
		       url = COALESCE($4, url),
		       auth_enc = CASE WHEN $13 THEN NULL WHEN $5 THEN COALESCE(NULLIF($6, ''), auth_enc) ELSE auth_enc END,
		       phases = COALESCE($7::text[], phases),
		       action = COALESCE($8, action),
		       timeout_ms = COALESCE($9, timeout_ms),
		       fail_mode = COALESCE($10, fail_mode),
		       enabled = COALESCE($11, enabled),
		       "order" = COALESCE($12, "order"),
		       updated_at = now()
		 WHERE id = $1
		 RETURNING `+providerColumns,
		id, in.Name, in.Kind, in.URL, in.Auth != nil, authEnc,
		in.phases(), in.Action, in.TimeoutMS, in.FailMode, in.Enabled, in.Order, in.ClearAuth))
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "provider not found"})
		return
	}
	if err != nil {
		h.fail(w, "failed to update the guardrail provider", err)
		return
	}
	h.auditLog(r.Context(), "guardrail_provider_updated", p.ID, map[string]any{"name": p.Name})
	httpx.JSON(w, http.StatusOK, p)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM guardrail_providers WHERE id = $1`, id)
	if err != nil {
		h.fail(w, "failed to delete the guardrail provider", err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "provider not found"})
		return
	}
	h.auditLog(r.Context(), "guardrail_provider_deleted", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// test runs the chain over sample text with the given phase and returns what
// each step would do, without recording anything.
func (h *Handler) test(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phase string `json:"phase"`
		Text  string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		httpx.WriteError(w, httpx.Validation("body must be a JSON object"))
		return
	}
	phase := guardrails.Phase(body.Phase)
	if !validPhases[string(phase)] {
		phase = guardrails.PhaseToolResponse
	}
	chain := guardrails.New(h.DB, h.Secret, nil)
	var payload any
	if phase == guardrails.PhaseToolRequest {
		payload = map[string]any{"text": body.Text}
	} else {
		payload = map[string]any{"content": []map[string]any{{"type": "text", "text": body.Text}}}
	}
	result := chain.Check(r.Context(), guardrails.Subject{
		Phase: phase, AgentName: "test", Text: body.Text, JSON: payload,
	})
	httpx.JSON(w, http.StatusOK, map[string]any{
		"action":   result.Action,
		"text":     result.Text,
		"findings": result.Findings,
	})
}

func (h *Handler) auditLog(ctx context.Context, event, id string, details map[string]any) {
	if h.Audit == nil {
		return
	}
	u := auth.UserFrom(ctx)
	uid := ""
	if u != nil {
		uid = u.ID
	}
	if details == nil {
		details = map[string]any{}
	}
	details["provider_id"] = id
	if err := h.Audit.Log(context.WithoutCancel(ctx), event, uid, details); err != nil && h.Log != nil {
		h.Log.Error("failed to write audit event", "error", err)
	}
}

func (h *Handler) fail(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": message})
}

// Input helpers keeping NULL handling in one place.

func (in *input) kind(def string) string {
	if in.Kind != nil {
		return *in.Kind
	}
	return def
}

func (in *input) action(def string) string {
	if in.Action != nil {
		return *in.Action
	}
	return def
}

func (in *input) failMode(def string) string {
	if in.FailMode != nil {
		return *in.FailMode
	}
	return def
}

func (in *input) timeout(def int) int {
	if in.TimeoutMS != nil {
		return *in.TimeoutMS
	}
	return def
}

func (in *input) phases() []string {
	if in.Phases != nil && len(*in.Phases) > 0 {
		return *in.Phases
	}
	return nil
}
