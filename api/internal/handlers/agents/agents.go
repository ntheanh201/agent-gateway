// Package agents implements the agent registry API and the gateway-wide
// settings (kill switch, require registered agents).
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"mcp-relay/api/internal/a2a"
	"mcp-relay/api/internal/agentevents"
	core "mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/aigwsync"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/handlers/grants"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/policy"
	"mcp-relay/api/internal/rbac"
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Handler serves the agent routes.
type Handler struct {
	DB     *database.DB
	Auth   *auth.Service
	RBAC   *rbac.Service
	Audit  *audit.Service
	Log    *slog.Logger
	LLM    *aigwsync.Syncer // nil or without a provider: AIGW integration off
	Config *config.Config

	transport *http.Transport // guarded, for card fetches
}

// Register mounts the routes. Every mutation needs a human session: an agent
// holding a token must never register, approve or unrestrict an agent.
func (h *Handler) Register(r chi.Router) {
	authed := h.Auth.Authenticate
	human := h.humanSession
	h.transport = a2a.NewTransport(func() []string { return h.Config.A2AAllowInternalHosts })
	r.With(human).Post("/api/agents/{id}/card/refresh", h.refreshCard)
	r.With(authed).Get("/api/agents/{id}/a2a", h.getA2A)
	r.With(human).Put("/api/agents/{id}/a2a", h.putA2A)
	r.With(authed).Get("/api/agents", h.list)
	r.With(human).Post("/api/agents", h.create)
	r.With(authed).Get("/api/agents/{id}", h.get)
	r.With(human).Put("/api/agents/{id}", h.update)
	r.With(human).Post("/api/agents/{id}/approve", h.approve)
	r.With(human).Post("/api/agents/{id}/suspend", h.suspend)
	r.With(human).Post("/api/agents/{id}/resume", h.resume)
	r.With(human).Post("/api/agents/{id}/revoke", h.revoke)
	r.With(human).Post("/api/agents/{id}/keys", h.createKey)
	r.With(human).Delete("/api/agents/{id}/keys/{keyId}", h.revokeKey)
	r.With(human).Post("/api/agents/{id}/oauth-clients", h.bindClient)
	r.With(human).Delete("/api/agents/{id}/oauth-clients/{clientId}", h.unbindClient)
	r.With(authed).Get("/api/gateway/settings", h.getSettings)
	r.With(human).Put("/api/gateway/settings", h.putSettings)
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

func (h *Handler) requireManager(w http.ResponseWriter, r *http.Request) bool {
	if h.isManager(r.Context(), auth.UserFrom(r.Context()).ID) {
		return true
	}
	reply(w, http.StatusForbidden, "Forbidden: manage-registry capability required")
	return false
}

func (h *Handler) log(r *http.Request, event string, details map[string]any) {
	if h.Audit == nil {
		return
	}
	userID := auth.UserFrom(r.Context()).ID
	if err := h.Audit.Log(context.WithoutCancel(r.Context()), event, userID, details); err != nil && h.Log != nil {
		h.Log.Error("failed to write audit event", "event", event, "error", err)
	}
}

// ---------------------------------------------------------------------------
// Representation
// ---------------------------------------------------------------------------

type ref struct {
	ID    string `json:"id"`
	Email string `json:"email,omitempty"`
	Name  string `json:"name,omitempty"`
}

type keyView struct {
	ID        string  `json:"id"`
	Prefix    string  `json:"prefix"`
	CreatedAt string  `json:"created_at"`
	ExpiresAt *string `json:"expires_at"`
	RevokedAt *string `json:"revoked_at"`
}

type usageView struct {
	CallsLastMinute int     `json:"calls_last_minute"`
	CallsToday      int     `json:"calls_today"`
	ProposalsToday  int     `json:"proposals_today"`
	BlockedToday    int     `json:"blocked_today"`
	LastUsedAt      *string `json:"last_used_at"`
}

type agentView struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Purpose     *string `json:"purpose"`
	Owner       ref     `json:"owner"`
	Profile     *ref    `json:"profile"` // null: external agent without a profile
	externalView
	Status          string           `json:"status"`
	MaxRisk         string           `json:"max_risk"`
	Audience        string           `json:"audience"`
	Discoverable    bool             `json:"discoverable"`
	GrantsCount     int              `json:"grants_count"` // live grants
	AllowedTools    []string         `json:"allowed_tools"`
	RatePerMinute   int              `json:"rate_per_minute"`
	CallsPerDay     int              `json:"calls_per_day"`
	ProposalsPerDay int              `json:"proposals_per_day"`
	OAuthClientIDs  []string         `json:"oauth_client_ids"`
	Keys            []keyView        `json:"keys"`
	Usage           usageView        `json:"usage"`
	LLM             aigwsync.Summary `json:"llm"`
	ApprovedBy      *string          `json:"approved_by"`
	ApprovedAt      *string          `json:"approved_at"`
	CreatedAt       string           `json:"created_at"`
	UpdatedAt       string           `json:"updated_at"`
}

const viewQuery = `
	SELECT a.id::text, a.name, a.description, a.purpose, u.id::text, u.email, p.id::text, p.name,
	       a.kind, a.team, a.framework, a.endpoint_url, a.card_url, a.agent_card, a.card_fetched_at, a.card_error,
	       a.prompt_summary, a.declared, a.upstream_auth_enc IS NOT NULL, a.a2a_callers,
	       a.status, a.max_risk, a.allowed_tools, a.rate_per_minute, a.calls_per_day, a.proposals_per_day,
	       a.oauth_client_ids, a.approved_by::text, a.approved_at, a.last_used_at, a.created_at, a.updated_at,
	       a.audience, a.discoverable,
	       (SELECT count(*) FROM grants g WHERE g.agent_id = a.id AND g.revoked_at IS NULL
	          AND (g.expires_at IS NULL OR g.expires_at > now()))
	  FROM agents a
	  JOIN users u ON u.id = a.owner_id
	  LEFT JOIN profiles p ON p.id = a.profile_id`

func optionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return httpx.Ptr(httpx.ISOString(*t))
}

func (h *Handler) views(ctx context.Context, where string, args ...any) ([]*agentView, error) {
	rows, err := h.DB.Query(ctx, viewQuery+" "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*agentView{}
	for rows.Next() {
		var (
			v                agentView
			tools, clients   []byte
			approved, used   *time.Time
			created, updated time.Time

			profileID, profileName *string
			external               externalRow
		)
		dest := append([]any{&v.ID, &v.Name, &v.Description, &v.Purpose, &v.Owner.ID, &v.Owner.Email,
			&profileID, &profileName}, external.dest(&v)...)
		dest = append(dest, &v.Status, &v.MaxRisk, &tools, &v.RatePerMinute, &v.CallsPerDay,
			&v.ProposalsPerDay, &clients, &v.ApprovedBy, &approved, &used, &created, &updated,
			&v.Audience, &v.Discoverable, &v.GrantsCount)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if profileID != nil && profileName != nil {
			v.Profile = &ref{ID: *profileID, Name: *profileName}
		}
		external.apply(&v, h.Config.CORSOrigin)
		v.AllowedTools, v.OAuthClientIDs, v.Keys = []string{}, []string{}, []keyView{}
		if err := json.Unmarshal(tools, &v.AllowedTools); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(clients, &v.OAuthClientIDs); err != nil {
			return nil, err
		}
		v.ApprovedAt, v.Usage.LastUsedAt = optionalTime(approved), optionalTime(used)
		v.CreatedAt, v.UpdatedAt = httpx.ISOString(created), httpx.ISOString(updated)
		out = append(out, &v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for _, v := range out {
		if err := h.complete(ctx, v); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// complete adds the keys and current usage.
func (h *Handler) complete(ctx context.Context, v *agentView) error {
	rows, err := h.DB.Query(ctx, `
		SELECT id::text, prefix, created_at, expires_at, revoked_at
		  FROM agent_keys WHERE agent_id = $1 ORDER BY created_at DESC`, v.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			k                keyView
			created          time.Time
			expires, revoked *time.Time
		)
		if err := rows.Scan(&k.ID, &k.Prefix, &created, &expires, &revoked); err != nil {
			return err
		}
		k.CreatedAt, k.ExpiresAt, k.RevokedAt = httpx.ISOString(created), optionalTime(expires), optionalTime(revoked)
		v.Keys = append(v.Keys, k)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	usage, err := core.LoadUsage(ctx, h.DB, v.ID)
	if err != nil {
		return err
	}
	v.Usage.CallsLastMinute, v.Usage.CallsToday = usage.CallsLastMinute, usage.CallsToday
	v.Usage.ProposalsToday, v.Usage.BlockedToday = usage.ProposalsToday, usage.BlockedToday
	v.LLM, err = aigwsync.LoadSummary(ctx, h.DB, v.ID)
	return err
}

func (h *Handler) respond(w http.ResponseWriter, r *http.Request, id string) {
	views, err := h.views(r.Context(), `WHERE a.id = $1`, id)
	if err != nil || len(views) != 1 {
		h.fail(w, "Failed to fetch agent", err)
		return
	}
	httpx.JSON(w, http.StatusOK, views[0])
}

// visible loads the agent in the path if the caller is its owner or a registry
// manager; anyone else gets 404.
func (h *Handler) visible(w http.ResponseWriter, r *http.Request) (*core.Agent, bool) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		reply(w, http.StatusNotFound, "Agent not found")
		return nil, false
	}
	a, err := core.Load(r.Context(), h.DB, id)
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

// owned is visible restricted to the owner, for actions that hand out a way to
// act as the owner.
func (h *Handler) owned(w http.ResponseWriter, r *http.Request) (*core.Agent, bool) {
	a, ok := h.visible(w, r)
	if !ok {
		return nil, false
	}
	if a.OwnerID != auth.UserFrom(r.Context()).ID {
		reply(w, http.StatusForbidden, "only_the_owner")
		return nil, false
	}
	return a, true
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	var (
		views []*agentView
		err   error
	)
	switch httpx.Query(r, "scope", "mine") {
	case "mine":
		views, err = h.views(r.Context(), `WHERE a.owner_id = $1 ORDER BY a.created_at DESC`, auth.UserFrom(r.Context()).ID)
	case "all":
		if !h.requireManager(w, r) {
			return
		}
		views, err = h.views(r.Context(), `ORDER BY a.created_at DESC`)
	default:
		httpx.WriteError(w, httpx.Validation("querystring/scope must be one of mine, all"))
		return
	}
	if err != nil {
		h.fail(w, "Failed to fetch agents", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"agents": views})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	if a, ok := h.visible(w, r); ok {
		h.respond(w, r, a.ID)
	}
}

// ---------------------------------------------------------------------------
// Create and update
// ---------------------------------------------------------------------------

type input struct {
	Name            *string   `json:"name"`
	Description     *string   `json:"description"`
	Purpose         *string   `json:"purpose"`
	ProfileID       *string   `json:"profile_id"`
	MaxRisk         *string   `json:"max_risk"`
	AllowedTools    *[]string `json:"allowed_tools"`
	RatePerMinute   *int      `json:"rate_per_minute"`
	CallsPerDay     *int      `json:"calls_per_day"`
	ProposalsPerDay *int      `json:"proposals_per_day"`
	Audience        *string   `json:"audience"`
	Discoverable    *bool     `json:"discoverable"`
	externalInput
}

func (in *input) validate() string {
	if in.Name != nil {
		*in.Name = strings.TrimSpace(*in.Name)
		if n := len([]rune(*in.Name)); n < 1 || n > 100 {
			return "body/name must have between 1 and 100 characters"
		}
	}
	for _, text := range []*string{in.Description, in.Purpose} {
		if text != nil && len([]rune(*text)) > 2000 {
			return "body/description and body/purpose must NOT have more than 2000 characters"
		}
	}
	if in.ProfileID != nil && !uuidRe.MatchString(*in.ProfileID) {
		return `body/profile_id must match format "uuid"`
	}
	if in.MaxRisk != nil && !core.ValidMaxRisk(*in.MaxRisk) {
		return "body/max_risk must be one of read, write, destructive"
	}
	if in.Audience != nil && !core.ValidAudience(*in.Audience) {
		return "body/audience must be one of owner, users"
	}
	if in.AllowedTools != nil {
		if len(*in.AllowedTools) > 500 {
			return "body/allowed_tools must NOT have more than 500 items"
		}
		for _, tool := range *in.AllowedTools {
			if strings.TrimSpace(tool) == "" || len(tool) > 300 {
				return "body/allowed_tools must contain tool names"
			}
		}
	}
	for _, limit := range []struct {
		name     string
		value    *int
		min, max int
	}{
		{"rate_per_minute", in.RatePerMinute, 1, 100000},
		{"calls_per_day", in.CallsPerDay, 1, 10000000},
		{"proposals_per_day", in.ProposalsPerDay, 0, 100000},
	} {
		if limit.value != nil && (*limit.value < limit.min || *limit.value > limit.max) {
			return "body/" + limit.name + " is out of range"
		}
	}
	return in.externalInput.validate()
}

func decodeInput(w http.ResponseWriter, r *http.Request) (*input, bool) {
	in := &input{}
	if err := httpx.DecodeJSON(r, in); err != nil {
		httpx.WriteError(w, err)
		return nil, false
	}
	if message := in.validate(); message != "" {
		httpx.WriteError(w, httpx.Validation(message))
		return nil, false
	}
	return in, true
}

func (in *input) toolsJSON() any {
	if in.AllowedTools == nil {
		return nil
	}
	tools := *in.AllowedTools
	if tools == nil {
		tools = []string{}
	}
	raw, _ := json.Marshal(tools)
	return string(raw)
}

func (h *Handler) ownsProfile(ctx context.Context, profileID, userID string) (bool, error) {
	var owned bool
	err := h.DB.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM profiles WHERE id = $1 AND user_id = $2)`, profileID, userID).Scan(&owned)
	return owned, err
}

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeInput(w, r)
	if !ok {
		return
	}
	kind := core.KindHosted
	if in.Kind != nil {
		kind = *in.Kind
	}
	external := kind == core.KindExternal
	if in.Name == nil || (!external && in.ProfileID == nil) {
		httpx.WriteError(w, httpx.Validation("body must have required properties 'name' and 'profile_id'"))
		return
	}
	if !external && in.setsA2A() {
		httpx.WriteError(w, httpx.Validation("body/endpoint_url, card_url, upstream_auth and a2a_callers apply to external agents only"))
		return
	}
	user := auth.UserFrom(r.Context())
	if in.ProfileID != nil {
		owned, err := h.ownsProfile(r.Context(), *in.ProfileID, user.ID)
		if err != nil {
			h.fail(w, "Failed to create agent", err)
			return
		}
		if !owned {
			reply(w, http.StatusNotFound, "Profile not found")
			return
		}
	}
	var id string
	err := h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			INSERT INTO agents (name, description, purpose, owner_id, profile_id, max_risk, allowed_tools,
			                    rate_per_minute, calls_per_day, proposals_per_day, audience, discoverable, kind)
			VALUES ($1, $2, $3, $4, $5, COALESCE($6, 'write'), COALESCE($7::jsonb, '[]'),
			        COALESCE($8::int, 60), COALESCE($9::int, 1000), COALESCE($10::int, 50),
			        COALESCE($11, 'owner'), COALESCE($12::boolean, false), $13)
			RETURNING id::text`,
			*in.Name, in.Description, in.Purpose, user.ID, in.ProfileID, in.MaxRisk, in.toolsJSON(),
			in.RatePerMinute, in.CallsPerDay, in.ProposalsPerDay, in.Audience, in.Discoverable, kind).Scan(&id); err != nil {
			return err
		}
		return h.saveExternal(r.Context(), tx, id, &in.externalInput)
	})
	if isUniqueViolation(err) {
		reply(w, http.StatusConflict, "agent_name_taken")
		return
	}
	if err != nil {
		h.fail(w, "Failed to create agent", err)
		return
	}
	h.log(r, audit.EventAgentCreated, map[string]any{"agent_id": id, "agent_name": *in.Name, "profile_id": in.ProfileID, "kind": kind})
	h.respond(w, r, id)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	a, ok := h.visible(w, r)
	if !ok {
		return
	}
	in, ok := decodeInput(w, r)
	if !ok {
		return
	}
	if in.Kind != nil && *in.Kind != a.Kind {
		httpx.WriteError(w, httpx.Validation("body/kind cannot be changed"))
		return
	}
	if a.Kind != core.KindExternal && in.setsA2A() {
		httpx.WriteError(w, httpx.Validation("body/endpoint_url, card_url, upstream_auth and a2a_callers apply to external agents only"))
		return
	}
	if in.ProfileID != nil {
		owned, err := h.ownsProfile(r.Context(), *in.ProfileID, a.OwnerID)
		if err != nil {
			h.fail(w, "Failed to update agent", err)
			return
		}
		if !owned {
			reply(w, http.StatusNotFound, "Profile not found")
			return
		}
	}
	manager := h.isManager(r.Context(), auth.UserFrom(r.Context()).ID)
	var reapproval, ownerOnly bool
	err := h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		var status, maxRisk, profileID, audience, endpoint string
		if err := tx.QueryRow(r.Context(), `
			SELECT status, max_risk, COALESCE(profile_id::text, ''), audience, COALESCE(endpoint_url, '')
			  FROM agents WHERE id = $1 FOR UPDATE`, a.ID).
			Scan(&status, &maxRisk, &profileID, &audience, &endpoint); err != nil {
			return err
		}
		if status == core.StatusRevoked {
			return errRevoked
		}
		// Without manage-registry, widening what was approved needs approval again.
		reapproval = !manager &&
			((in.MaxRisk != nil && core.RiskAbove(*in.MaxRisk, maxRisk)) ||
				(in.ProfileID != nil && !strings.EqualFold(*in.ProfileID, profileID)) ||
				(in.Audience != nil && *in.Audience == core.AudienceUsers && audience != core.AudienceUsers) ||
				// What was approved is an agent at this address.
				(in.EndpointURL != nil && *in.EndpointURL != "" && *in.EndpointURL != endpoint))
		ownerOnly = in.Audience != nil && *in.Audience == core.AudienceOwner && audience != core.AudienceOwner
		_, err := tx.Exec(r.Context(), `
			UPDATE agents SET
			       name = COALESCE($2, name), description = COALESCE($3, description), purpose = COALESCE($4, purpose),
			       profile_id = COALESCE($5::uuid, profile_id), max_risk = COALESCE($6, max_risk),
			       allowed_tools = COALESCE($7::jsonb, allowed_tools),
			       rate_per_minute = COALESCE($8::int, rate_per_minute), calls_per_day = COALESCE($9::int, calls_per_day),
			       proposals_per_day = COALESCE($10::int, proposals_per_day),
			       status = CASE WHEN $11 THEN 'pending' ELSE status END,
			       approved_by = CASE WHEN $11 THEN NULL ELSE approved_by END,
			       approved_at = CASE WHEN $11 THEN NULL ELSE approved_at END,
			       audience = COALESCE($12, audience), discoverable = COALESCE($13::boolean, discoverable),
			       updated_at = now()
			 WHERE id = $1`,
			a.ID, in.Name, in.Description, in.Purpose, in.ProfileID, in.MaxRisk, in.toolsJSON(),
			in.RatePerMinute, in.CallsPerDay, in.ProposalsPerDay, reapproval, in.Audience, in.Discoverable)
		if err != nil {
			return err
		}
		// A stored token never follows the agent to another host.
		if in.EndpointURL != nil && in.UpstreamAuth == nil && !sameHost(endpoint, *in.EndpointURL) {
			if _, err := tx.Exec(r.Context(), `UPDATE agents SET upstream_auth_enc = NULL WHERE id = $1`, a.ID); err != nil {
				return err
			}
		}
		return h.saveExternal(r.Context(), tx, a.ID, &in.externalInput)
	})
	switch {
	case errors.Is(err, errRevoked):
		reply(w, http.StatusConflict, "agent_revoked")
		return
	case isUniqueViolation(err):
		reply(w, http.StatusConflict, "agent_name_taken")
		return
	case err != nil:
		h.fail(w, "Failed to update agent", err)
		return
	}
	h.log(r, audit.EventAgentUpdated, map[string]any{"agent_id": a.ID, "changes": in, "requires_approval": reapproval})
	if ownerOnly {
		h.endGrants(r.Context(), a.ID, core.GrantEndAudienceChanged)
	}
	if reapproval {
		agentevents.CloseAgent(a.ID)
	}
	h.LLM.Sync(a.ID)
	h.respond(w, r, a.ID)
}

var errRevoked = errors.New("agent is revoked")

// endGrants ends every grant of an agent and tells it.
func (h *Handler) endGrants(ctx context.Context, agentID, reason string) {
	if err := grants.EndOfAgent(ctx, h.DB, h.Log, agentID, reason); err != nil && h.Log != nil {
		h.Log.Error("failed to end grants", "agent_id", agentID, "error", err)
	}
}

// ---------------------------------------------------------------------------
// Lifecycle
// ---------------------------------------------------------------------------

// transition applies a guarded status change; update must return no row when
// the current state does not allow it.
func (h *Handler) transition(w http.ResponseWriter, r *http.Request, a *core.Agent, event, update string, args ...any) {
	tag, err := h.DB.Exec(r.Context(), update, append([]any{a.ID}, args...)...)
	if err != nil {
		h.fail(w, "Failed to change agent status", err)
		return
	}
	if tag.RowsAffected() == 0 {
		current, err := core.Load(r.Context(), h.DB, a.ID)
		if err != nil || current == nil {
			h.fail(w, "Failed to change agent status", err)
			return
		}
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": "invalid_status", "status": current.Status})
		return
	}
	h.log(r, event, map[string]any{"agent_id": a.ID, "agent_name": a.Name})
	if event == audit.EventAgentRevoked {
		h.endGrants(r.Context(), a.ID, core.GrantEndAgentRevoked)
	}
	if event == audit.EventAgentSuspended || event == audit.EventAgentRevoked {
		agentevents.CloseAgent(a.ID) // AAP §6.6
	}
	h.LLM.Sync(a.ID) // approve, suspend, resume, revoke
	h.respond(w, r, a.ID)
}

func (h *Handler) approve(w http.ResponseWriter, r *http.Request) {
	if !h.requireManager(w, r) {
		return
	}
	if a, ok := h.visible(w, r); ok {
		h.transition(w, r, a, audit.EventAgentApproved, `
			UPDATE agents SET status = 'active', approved_by = $2, approved_at = now(), updated_at = now()
			 WHERE id = $1 AND status IN ('pending', 'suspended')`, auth.UserFrom(r.Context()).ID)
	}
}

func (h *Handler) suspend(w http.ResponseWriter, r *http.Request) {
	if a, ok := h.visible(w, r); ok {
		h.transition(w, r, a, audit.EventAgentSuspended, `
			UPDATE agents SET status = 'suspended', updated_at = now()
			 WHERE id = $1 AND status IN ('pending', 'active')`)
	}
}

func (h *Handler) resume(w http.ResponseWriter, r *http.Request) {
	if a, ok := h.visible(w, r); ok {
		h.transition(w, r, a, audit.EventAgentResumed, `
			UPDATE agents SET status = 'active', updated_at = now()
			 WHERE id = $1 AND status = 'suspended' AND approved_at IS NOT NULL`)
	}
}

func (h *Handler) revoke(w http.ResponseWriter, r *http.Request) {
	if a, ok := h.visible(w, r); ok {
		h.transition(w, r, a, audit.EventAgentRevoked, `
			WITH keys AS (
				UPDATE agent_keys SET revoked_at = now() WHERE agent_id = $1 AND revoked_at IS NULL
			)
			UPDATE agents SET status = 'revoked', updated_at = now() WHERE id = $1 AND status <> 'revoked'`)
	}
}

// ---------------------------------------------------------------------------
// Keys
// ---------------------------------------------------------------------------

var errTooManyKeys = errors.New("too many active keys")

func (h *Handler) createKey(w http.ResponseWriter, r *http.Request) {
	a, ok := h.owned(w, r)
	if !ok {
		return
	}
	var body struct {
		ExpiresAt *string `json:"expires_at"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(r, &body); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	var expires *time.Time
	if body.ExpiresAt != nil && *body.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, *body.ExpiresAt)
		if err != nil || !t.After(time.Now()) {
			httpx.WriteError(w, httpx.Validation("body/expires_at must be a future date-time"))
			return
		}
		expires = &t
	}
	key, prefix, hash := core.NewKey()
	var (
		id      string
		created time.Time
	)
	err := h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(r.Context(), `SELECT status FROM agents WHERE id = $1 FOR UPDATE`, a.ID).Scan(&status); err != nil {
			return err
		}
		if status == core.StatusRevoked {
			return errRevoked
		}
		var active int
		if err := tx.QueryRow(r.Context(), `
			SELECT count(*) FROM agent_keys
			 WHERE agent_id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())`, a.ID).
			Scan(&active); err != nil {
			return err
		}
		if active >= core.MaxActiveKeys {
			return errTooManyKeys
		}
		return tx.QueryRow(r.Context(), `
			INSERT INTO agent_keys (agent_id, prefix, key_hash, expires_at)
			VALUES ($1, $2, $3, $4) RETURNING id::text, created_at`, a.ID, prefix, hash, expires).Scan(&id, &created)
	})
	switch {
	case errors.Is(err, errRevoked):
		reply(w, http.StatusConflict, "agent_revoked")
		return
	case errors.Is(err, errTooManyKeys):
		reply(w, http.StatusConflict, "too_many_active_keys")
		return
	case err != nil:
		h.fail(w, "Failed to create agent key", err)
		return
	}
	h.log(r, audit.EventAgentKeyCreated, map[string]any{"agent_id": a.ID, "key_id": id, "prefix": prefix})
	httpx.JSON(w, http.StatusOK, map[string]any{
		"id": id, "prefix": prefix, "key": key, "created_at": httpx.ISOString(created), "expires_at": optionalTime(expires),
	})
}

func (h *Handler) revokeKey(w http.ResponseWriter, r *http.Request) {
	a, ok := h.visible(w, r)
	if !ok {
		return
	}
	keyID := chi.URLParam(r, "keyId")
	if !uuidRe.MatchString(keyID) {
		reply(w, http.StatusNotFound, "Key not found")
		return
	}
	tag, err := h.DB.Exec(r.Context(),
		`UPDATE agent_keys SET revoked_at = now() WHERE id = $1 AND agent_id = $2 AND revoked_at IS NULL`, keyID, a.ID)
	if err != nil {
		h.fail(w, "Failed to revoke agent key", err)
		return
	}
	if tag.RowsAffected() == 0 {
		reply(w, http.StatusNotFound, "Key not found")
		return
	}
	h.log(r, audit.EventAgentKeyRevoked, map[string]any{"agent_id": a.ID, "key_id": keyID})
	agentevents.CloseAgent(a.ID) // it reconnects with a key that still works
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

// ---------------------------------------------------------------------------
// OAuth client binding
// ---------------------------------------------------------------------------

var errBound = errors.New("oauth client already bound")

func (h *Handler) bindClient(w http.ResponseWriter, r *http.Request) {
	a, ok := h.owned(w, r)
	if !ok {
		return
	}
	var body struct {
		ClientID string `json:"client_id"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if body.ClientID == "" {
		httpx.WriteError(w, httpx.Validation("body must have required property 'client_id'"))
		return
	}
	var authorized bool
	if err := h.DB.QueryRow(r.Context(), `
		SELECT EXISTS (
			SELECT 1 FROM oauth_clients c
			 WHERE c.client_id = $1
			   AND (EXISTS (SELECT 1 FROM oauth_authorizations z WHERE z.client_id = c.id AND z.user_id = $2)
			     OR EXISTS (SELECT 1 FROM oauth_tokens t WHERE t.client_id = c.id AND t.user_id = $2 AND t.revoked_at IS NULL)))`,
		body.ClientID, a.OwnerID).Scan(&authorized); err != nil {
		h.fail(w, "Failed to bind OAuth client", err)
		return
	}
	if !authorized {
		reply(w, http.StatusNotFound, "oauth_client_not_authorized")
		return
	}
	err := h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		// One owner binds one client to at most one live agent.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('agent-oauth:' || $1))`, a.OwnerID); err != nil {
			return err
		}
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM agents WHERE id = $1 FOR UPDATE`, a.ID).Scan(&status); err != nil {
			return err
		}
		if status == core.StatusRevoked {
			return errRevoked
		}
		var taken bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM agents WHERE owner_id = $1 AND id <> $2 AND status <> 'revoked'
			                 AND oauth_client_ids ? $3::text)`, a.OwnerID, a.ID, body.ClientID).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return errBound
		}
		if _, err := tx.Exec(ctx, `
			UPDATE agents SET oauth_client_ids = oauth_client_ids - $3::text
			 WHERE owner_id = $1 AND id <> $2 AND oauth_client_ids ? $3::text`, a.OwnerID, a.ID, body.ClientID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			UPDATE agents SET oauth_client_ids = (oauth_client_ids - $2::text) || to_jsonb($2::text), updated_at = now()
			 WHERE id = $1`, a.ID, body.ClientID)
		return err
	})
	switch {
	case errors.Is(err, errRevoked):
		reply(w, http.StatusConflict, "agent_revoked")
		return
	case errors.Is(err, errBound):
		reply(w, http.StatusConflict, "oauth_client_already_bound")
		return
	case err != nil:
		h.fail(w, "Failed to bind OAuth client", err)
		return
	}
	h.log(r, audit.EventAgentOAuthClientBound, map[string]any{"agent_id": a.ID, "client_id": body.ClientID})
	h.respond(w, r, a.ID)
}

func (h *Handler) unbindClient(w http.ResponseWriter, r *http.Request) {
	a, ok := h.visible(w, r)
	if !ok {
		return
	}
	clientID := httpx.PathParam(r, "clientId")
	tag, err := h.DB.Exec(r.Context(), `
		UPDATE agents SET oauth_client_ids = oauth_client_ids - $2::text, updated_at = now()
		 WHERE id = $1 AND oauth_client_ids ? $2::text`, a.ID, clientID)
	if err != nil {
		h.fail(w, "Failed to unbind OAuth client", err)
		return
	}
	if tag.RowsAffected() == 0 {
		reply(w, http.StatusNotFound, "OAuth client is not bound to this agent")
		return
	}
	h.log(r, audit.EventAgentOAuthClientUnbound, map[string]any{"agent_id": a.ID, "client_id": clientID})
	h.respond(w, r, a.ID)
}

// closeAllStreams disconnects every agent: the kill switch disables all of them
// (AAP §6.6).
func (h *Handler) closeAllStreams(ctx context.Context) {
	rows, err := h.DB.Query(context.WithoutCancel(ctx), `SELECT id::text FROM agents`)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to close agent streams", "error", err)
		}
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			agentevents.CloseAgent(id)
		}
	}
}

// ---------------------------------------------------------------------------
// Gateway settings
// ---------------------------------------------------------------------------

func (h *Handler) getSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := core.LoadSettings(r.Context(), h.DB)
	if err != nil {
		h.fail(w, "Failed to fetch gateway settings", err)
		return
	}
	httpx.JSON(w, http.StatusOK, settings)
}

func (h *Handler) putSettings(w http.ResponseWriter, r *http.Request) {
	if !h.requireManager(w, r) {
		return
	}
	var body struct {
		KillSwitch              *bool   `json:"kill_switch"`
		RequireRegisteredAgents *bool   `json:"require_registered_agents"`
		PolicyDefault           *string `json:"policy_default"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	changes := map[string]any{}
	if v := body.PolicyDefault; v != nil {
		if *v != policy.DefaultLegacy && *v != policy.DefaultDeny {
			httpx.WriteError(w, httpx.Validation("body/policy_default must be one of legacy, deny"))
			return
		}
		changes[policy.SettingDefault] = *v
	}
	for key, value := range map[string]*bool{
		core.SettingKillSwitch:        body.KillSwitch,
		core.SettingRequireRegistered: body.RequireRegisteredAgents,
	} {
		if value != nil {
			changes[key] = *value
		}
	}
	err := h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		for key, value := range changes {
			raw, _ := json.Marshal(value)
			if _, err := tx.Exec(r.Context(), `
				INSERT INTO gateway_settings (key, value, updated_by, updated_at) VALUES ($1, $2::jsonb, $3, now())
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`,
				key, string(raw), auth.UserFrom(r.Context()).ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		h.fail(w, "Failed to save gateway settings", err)
		return
	}
	h.log(r, audit.EventGatewaySettingsUpdated, changes)
	h.LLM.SyncAll() // the kill switch blocks and unblocks LLM keys
	if body.KillSwitch != nil && *body.KillSwitch {
		h.closeAllStreams(r.Context())
	}
	h.getSettings(w, r)
}
