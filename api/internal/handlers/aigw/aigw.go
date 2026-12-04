// Package aigw implements the API that couples agents to the AI Gateway
// (AIGW): connection status, per-agent LLM access, key issue and the token
// introspection endpoint AIGW itself calls.
package aigw

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/aigwsync"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
)

var (
	uuidRe     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	durationRe = regexp.MustCompile(`^[1-9][0-9]{0,4}(s|m|h|d|mo)$`)
)

const (
	maxModels = 100
	maxBudget = 99999999.0 // numeric(12,4)
	maxLimit  = 1_000_000_000
)

// Handler serves the AIGW routes.
type Handler struct {
	DB    *database.DB
	Auth  *auth.Service
	RBAC  *rbac.Service
	Audit *audit.Service
	Sync  *aigwsync.Syncer
	Log   *slog.Logger
}

// Register mounts the routes. Mutations need a human session.
func (h *Handler) Register(r chi.Router) {
	authed := h.Auth.Authenticate
	r.With(authed).Get("/api/aigw/status", h.status)
	r.With(authed).Get("/api/aigw/connections", h.listConnections)
	r.With(h.humanSession).Post("/api/aigw/connections", h.createConnection)
	r.With(h.humanSession).Put("/api/aigw/connections/{id}", h.updateConnection)
	r.With(h.humanSession).Delete("/api/aigw/connections/{id}", h.deleteConnection)
	r.With(authed).Get("/api/aigw/connections/{id}/status", h.connectionStatus)
	r.With(h.humanSession).Post("/api/aigw/connections/{id}/introspect-token", h.rotateIntrospectToken)
	r.With(authed).Get("/api/agents/{id}/llm", h.get)
	r.With(h.humanSession).Put("/api/agents/{id}/llm", h.put)
	r.With(h.humanSession).Post("/api/agents/{id}/llm/key", h.issue)
	r.Post("/api/aigw/introspect", h.introspect) // a connection's service token, never a session
}

func (h *Handler) humanSession(next http.Handler) http.Handler {
	authenticated := h.Auth.Authenticate(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, _, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
		if strings.EqualFold(scheme, "Bearer") {
			reply(w, http.StatusForbidden, "requires_human_session")
			return
		}
		authenticated.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, status int, message string) {
	httpx.JSON(w, status, map[string]any{"error": message})
}

func (h *Handler) fail(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	reply(w, http.StatusInternalServerError, message)
}

func (h *Handler) isManager(ctx context.Context, userID string) bool {
	return h.RBAC.HasCapability(ctx, userID, rbac.ManageRegistry)
}

// visible loads the agent in the path for its owner or a registry manager.
func (h *Handler) visible(w http.ResponseWriter, r *http.Request) (*agents.Agent, bool) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		reply(w, http.StatusNotFound, "Agent not found")
		return nil, false
	}
	a, err := agents.Load(r.Context(), h.DB, id)
	if err != nil {
		h.fail(w, "Failed to fetch agent", err)
		return nil, false
	}
	user := auth.UserFrom(r.Context())
	if a == nil || (a.OwnerID != user.ID && !h.isManager(r.Context(), user.ID)) {
		reply(w, http.StatusNotFound, "Agent not found")
		return nil, false
	}
	return a, true
}

func (h *Handler) warn(message string, err error) {
	if h.Log != nil {
		h.Log.Warn(message, "error", err)
	}
}

// ---------------------------------------------------------------------------
// Per-agent LLM access
// ---------------------------------------------------------------------------

type settings struct {
	Enabled        bool     `json:"enabled"`
	Models         []string `json:"models"`
	BudgetUSD      *float64 `json:"budget_usd"`
	BudgetDuration string   `json:"budget_duration"`
	RPM            *int     `json:"rpm"`
	TPM            *int     `json:"tpm"`
	ConnectionID   *string  `json:"connection_id"`
}

const settingsQuery = `SELECT llm_enabled, llm_models, llm_budget_usd::float8, llm_budget_duration, llm_rpm, llm_tpm,
	llm_connection_id::text FROM agents WHERE id = $1`

func scanSettings(row pgx.Row) (settings, error) {
	var (
		s      settings
		models []byte
	)
	if err := row.Scan(&s.Enabled, &models, &s.BudgetUSD, &s.BudgetDuration, &s.RPM, &s.TPM, &s.ConnectionID); err != nil {
		return s, err
	}
	s.Models = []string{}
	return s, json.Unmarshal(models, &s.Models)
}

func (h *Handler) respond(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	s, err := scanSettings(h.DB.QueryRow(ctx, settingsQuery, id))
	if err != nil {
		h.fail(w, "Failed to fetch LLM access", err)
		return
	}
	key, err := aigwsync.LoadKey(ctx, h.DB, id)
	if err != nil {
		h.fail(w, "Failed to fetch LLM access", err)
		return
	}
	usage, calls, err := aigwsync.LoadUsage(ctx, h.DB, id)
	if err != nil {
		h.fail(w, "Failed to fetch LLM access", err)
		return
	}
	var connection any
	public := ""
	if s.ConnectionID != nil {
		c, err := h.Sync.Connection(ctx, *s.ConnectionID)
		if err != nil {
			h.fail(w, "Failed to fetch LLM access", err)
			return
		}
		if c != nil {
			public = c.PublicURL()
			connection = map[string]any{"id": c.ID, "name": c.Name, "public_base_url": public}
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"enabled": s.Enabled, "models": s.Models, "budget_usd": s.BudgetUSD, "budget_duration": s.BudgetDuration,
		"rpm": s.RPM, "tpm": s.TPM, "key": key, "usage": usage, "recent_calls": calls, "public_base_url": public,
		"connection_id": s.ConnectionID, "connection": connection,
	})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	if a, ok := h.visible(w, r); ok {
		h.respond(w, r, a.ID)
	}
}

// merge applies the body on top of the stored settings: an absent property is
// unchanged, null removes a cap.
func merge(s settings, body map[string]json.RawMessage) (settings, string) {
	s.Models = slices.Clone(s.Models)
	for name, raw := range body {
		null := strings.TrimSpace(string(raw)) == "null"
		var target any
		switch name {
		case "enabled":
			target = &s.Enabled
		case "models":
			s.Models, target = nil, &s.Models
		case "budget_usd":
			s.BudgetUSD, target = nil, &s.BudgetUSD
		case "budget_duration":
			target = &s.BudgetDuration
		case "rpm":
			s.RPM, target = nil, &s.RPM
		case "tpm":
			s.TPM, target = nil, &s.TPM
		case "connection_id":
			s.ConnectionID, target = nil, &s.ConnectionID
		default:
			continue
		}
		if null && (name == "enabled" || name == "budget_duration") {
			return s, "body/" + name + " must not be null"
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return s, "body/" + name + " has the wrong type"
		}
	}
	if s.ConnectionID != nil {
		if *s.ConnectionID == "" {
			s.ConnectionID = nil
		} else if !uuidRe.MatchString(*s.ConnectionID) {
			return s, `body/connection_id must match format "uuid"`
		} else {
			s.ConnectionID = new(strings.ToLower(*s.ConnectionID))
		}
	}
	models := []string{}
	for _, model := range s.Models {
		model = strings.TrimSpace(model)
		if model == "" || len(model) > 200 {
			return s, "body/models must contain model names"
		}
		if !slices.Contains(models, model) {
			models = append(models, model)
		}
	}
	slices.Sort(models)
	s.Models = models
	switch {
	case len(models) > maxModels:
		return s, "body/models must NOT have more than " + strconv.Itoa(maxModels) + " items"
	case s.BudgetUSD != nil && (*s.BudgetUSD < 0 || *s.BudgetUSD > maxBudget):
		return s, "body/budget_usd is out of range"
	case !durationRe.MatchString(s.BudgetDuration):
		return s, "body/budget_duration must look like 30d, 12h or 1mo"
	case s.RPM != nil && (*s.RPM < 1 || *s.RPM > maxLimit):
		return s, "body/rpm is out of range"
	case s.TPM != nil && (*s.TPM < 1 || *s.TPM > maxLimit):
		return s, "body/tpm is out of range"
	}
	return s, ""
}

func durationSeconds(d string) int {
	number := strings.TrimRight(d, "smhdo")
	n, _ := strconv.Atoi(number)
	return n * map[string]int{"s": 1, "m": 60, "h": 3600, "d": 86400, "mo": 30 * 86400}[d[len(number):]]
}

// raised reports a higher cap; nil is no cap (or the AIGW default).
func raised[T int | float64](before, after *T) bool {
	return before != nil && (after == nil || *after > *before)
}

func changedConnection(before, after settings) bool {
	return (before.ConnectionID == nil) != (after.ConnectionID == nil) ||
		(before.ConnectionID != nil && *before.ConnectionID != *after.ConnectionID)
}

// widens reports whether after grants more than before. A shorter budget
// period with a cap spends the same amount more often, and another AI Gateway
// is access that was not approved.
func widens(before, after settings) bool {
	if after.ConnectionID != nil && changedConnection(before, after) {
		return true
	}
	for _, model := range after.Models {
		if !slices.Contains(before.Models, model) {
			return true
		}
	}
	return (after.Enabled && !before.Enabled) ||
		raised(before.BudgetUSD, after.BudgetUSD) || raised(before.RPM, after.RPM) || raised(before.TPM, after.TPM) ||
		(after.BudgetUSD != nil && durationSeconds(after.BudgetDuration) < durationSeconds(before.BudgetDuration))
}

var (
	errRevoked  = errors.New("agent is revoked")
	errRejected = errors.New("rejected")
	errStale    = errors.New("agent changed")
)

func (h *Handler) put(w http.ResponseWriter, r *http.Request) {
	a, ok := h.visible(w, r)
	if !ok {
		return
	}
	body := map[string]json.RawMessage{}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	current, err := scanSettings(h.DB.QueryRow(r.Context(), settingsQuery, a.ID))
	if err != nil {
		h.fail(w, "Failed to save LLM access", err)
		return
	}
	next, message := merge(current, body)
	if message != "" {
		httpx.WriteError(w, httpx.Validation(message))
		return
	}
	var connection *aigwsync.Connection
	if next.ConnectionID != nil {
		if connection, err = h.Sync.Connection(r.Context(), *next.ConnectionID); err != nil {
			h.fail(w, "Failed to save LLM access", err)
			return
		}
		if connection == nil {
			httpx.WriteError(w, httpx.Validation("body/connection_id: unknown AIGW connection"))
			return
		}
	}
	if next.Enabled && (connection == nil || !connection.Enabled) {
		httpx.WriteError(w, httpx.Validation("body/connection_id: LLM access needs an enabled AIGW connection"))
		return
	}
	// Only new models are checked (all of them on another connection), so
	// access can always be narrowed or switched off while AIGW is down.
	var added []string
	for _, model := range next.Models {
		if changedConnection(current, next) || !slices.Contains(current.Models, model) {
			added = append(added, model)
		}
	}
	if len(added) > 0 && connection != nil {
		if !connection.Enabled {
			httpx.WriteError(w, httpx.Validation("body/models: the AIGW connection is disabled; cannot validate models"))
			return
		}
		available, err := h.available(r.Context(), connection.ID)
		if err != nil {
			h.warn("failed to list AIGW models", err)
			reply(w, http.StatusBadGateway, "AIGW is unreachable; cannot validate models")
			return
		}
		for _, model := range added {
			if !slices.Contains(available, model) {
				httpx.WriteError(w, httpx.Validation("body/models: "+model+" is not available in AIGW connection "+connection.Name))
				return
			}
		}
	}
	manager := h.isManager(r.Context(), auth.UserFrom(r.Context()).ID)
	var reapproval bool
	err = h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(r.Context(), `SELECT status FROM agents WHERE id = $1 FOR UPDATE`, a.ID).Scan(&status); err != nil {
			return err
		}
		if status == agents.StatusRevoked {
			return errRevoked
		}
		locked, err := scanSettings(tx.QueryRow(r.Context(), settingsQuery, a.ID))
		if err != nil {
			return err
		}
		next, message = merge(locked, body)
		if message != "" {
			return errRejected
		}
		// As with max_risk: without manage-registry, widening needs approval
		// again, also for a suspended agent the owner could otherwise resume.
		reapproval = !manager && status != agents.StatusPending && widens(locked, next)
		if changedConnection(current, locked) {
			return errStale // validated against settings that are gone
		}
		if changedConnection(locked, next) {
			// The key belongs to the old AIGW: retire it there (the reconciler
			// deletes it, retrying while that AIGW is down).
			if _, err := tx.Exec(r.Context(), `
				WITH old AS (
					DELETE FROM agent_llm_keys WHERE agent_id = $1 AND connection_id IS DISTINCT FROM $2::uuid
					RETURNING external_id, connection_id, agent_id, state
				)
				INSERT INTO llm_retired_keys (external_id, connection_id, agent_id, owner_id, deleted_at)
				SELECT external_id, connection_id, agent_id, $3::uuid, CASE WHEN state = 'deleted' THEN now() END FROM old
				ON CONFLICT (external_id) DO NOTHING`, a.ID, next.ConnectionID, a.OwnerID); err != nil {
				return err
			}
		}
		models, _ := json.Marshal(next.Models)
		_, err = tx.Exec(r.Context(), `
			UPDATE agents SET llm_enabled = $2, llm_models = $3::jsonb, llm_budget_usd = $4::float8,
			       llm_budget_duration = $5, llm_rpm = $6, llm_tpm = $7, llm_connection_id = $9::uuid,
			       status = CASE WHEN $8 THEN 'pending' ELSE status END,
			       approved_by = CASE WHEN $8 THEN NULL ELSE approved_by END,
			       approved_at = CASE WHEN $8 THEN NULL ELSE approved_at END,
			       updated_at = now()
			 WHERE id = $1`,
			a.ID, next.Enabled, string(models), next.BudgetUSD, next.BudgetDuration, next.RPM, next.TPM, reapproval, next.ConnectionID)
		return err
	})
	switch {
	case errors.Is(err, errRevoked):
		reply(w, http.StatusConflict, "agent_revoked")
		return
	case errors.Is(err, errStale):
		reply(w, http.StatusConflict, "agent_changed_try_again")
		return
	case errors.Is(err, errRejected):
		httpx.WriteError(w, httpx.Validation(message))
		return
	case err != nil:
		h.fail(w, "Failed to save LLM access", err)
		return
	}
	if h.Audit != nil {
		h.Audit.MustLog(context.WithoutCancel(r.Context()), audit.EventAgentUpdated, auth.UserFrom(r.Context()).ID,
			map[string]any{"agent_id": a.ID, "llm": next, "requires_approval": reapproval})
	}
	h.Sync.Sync(a.ID)
	h.respond(w, r, a.ID)
}

// issue creates or rotates the key. Like agent keys, only the owner gets one.
func (h *Handler) issue(w http.ResponseWriter, r *http.Request) {
	a, ok := h.visible(w, r)
	if !ok {
		return
	}
	user := auth.UserFrom(r.Context())
	if a.OwnerID != user.ID {
		reply(w, http.StatusForbidden, "only_the_owner")
		return
	}
	issued, err := h.Sync.Issue(r.Context(), a.ID, user.ID)
	var refused *aigwsync.Refused
	switch {
	case errors.As(err, &refused):
		reply(w, http.StatusConflict, refused.Reason)
		return
	case err != nil:
		h.warn("failed to issue an LLM key", err)
		reply(w, http.StatusBadGateway, "AIGW could not issue the key; try again")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]any{
		"key": issued.Secret, "prefix": issued.Prefix, "public_base_url": issued.PublicBaseURL,
	})
}

// ---------------------------------------------------------------------------
// Introspection
// ---------------------------------------------------------------------------

// introspect lets an AIGW validate an agt_ key. Only a connection's service
// token authenticates it (sessions and API keys are never looked at), and it
// only learns about agents that use that connection.
func (h *Handler) introspect(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	scheme, got, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		got = ""
	}
	connections, configured, err := h.Sync.MatchIntrospectToken(ctx, got)
	if err != nil {
		h.fail(w, "Introspection failed", err)
		return
	}
	if !configured {
		reply(w, http.StatusNotFound, "Not found")
		return
	}
	if len(connections) == 0 {
		reply(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	identity, err := h.identity(ctx, body.Token, connections)
	if err != nil {
		h.fail(w, "Introspection failed", err)
		return
	}
	httpx.JSON(w, http.StatusOK, identity)
}

func (h *Handler) identity(ctx context.Context, token string, connections []string) (map[string]any, error) {
	inactive := map[string]any{"active": false}
	if !agents.IsKey(token) {
		return inactive, nil
	}
	key, err := agents.AuthenticateKey(ctx, h.DB, token)
	var denial *agents.Denial
	if errors.As(err, &denial) {
		return inactive, nil
	}
	if err != nil {
		return nil, err
	}
	global, err := agents.LoadSettings(ctx, h.DB)
	if err != nil {
		return nil, err
	}
	s, err := scanSettings(h.DB.QueryRow(ctx, settingsQuery, key.Agent.ID))
	if err != nil {
		return nil, err
	}
	// No model means no LLM access, so such an agent is not active either.
	if global.KillSwitch || key.Agent.Status != agents.StatusActive || !s.Enabled || len(s.Models) == 0 ||
		s.ConnectionID == nil || !slices.Contains(connections, *s.ConnectionID) {
		return inactive, nil
	}
	return map[string]any{
		"active": true, "agent_id": key.Agent.ID, "agent_name": key.Agent.Name, "owner_email": key.Email,
		"status": key.Agent.Status, "models": s.Models, "budget_usd": s.BudgetUSD, "budget_duration": s.BudgetDuration,
		"rpm": s.RPM, "tpm": s.TPM, "profile_id": key.Agent.ProfileID,
	}, nil
}
