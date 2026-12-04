// Package policies implements the access policy API of the Agent Gateway.
//
//	GET    /api/policies               policies the caller may see, and the default
//	POST   /api/policies               create
//	GET    /api/policies/{id}
//	PUT    /api/policies/{id}          replace
//	DELETE /api/policies/{id}
//	POST   /api/policies/test          decide a call without running or recording it
//	GET    /api/policies/{id}/hits     recent calls the policy matched
//
// A condition is a CEL boolean expression over:
//
//	agent   id, name, kind, team, owner_email, audience, max_risk, framework
//	user    id, email, roles (list); empty values without an acting user
//	tool    name (as the agent calls it), server, server_id, risk, description
//	args    tool arguments; for A2A: text, metadata, params
//	target  the called agent (A2A), same fields as agent
//	request kind ("tool"|"a2a"), time (RFC3339), hour (0-23, gateway time zone),
//	        trace_id, ip, profile_id, method (A2A)
//
// Examples:
//
//	tool.name.startsWith("ops_") && args.region == "prod"
//	has(args.count) && args.count > 10
//	request.hour < 7
//	"admin" in user.roles
//	request.kind == "a2a" && target.team == "core" && args.text.contains("reboot")
//
// A condition that cannot be evaluated for a call (for example args.count on a
// call without it) counts as matched for deny and require_approval and as not
// matched for allow, so guard optional arguments with has().
//
// Registry managers write policies of every scope. The owner of an agent may
// add deny and require_approval policies of scope agent to it, and change or
// remove only those no manager has written; an owner can narrow what the agent
// may do, never widen it. Changes need a console session: bearer credentials
// are refused.
package policies

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/policy"
	"mcp-relay/api/internal/rbac"
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Handler serves the policy routes.
type Handler struct {
	DB    *database.DB
	Auth  *auth.Service
	RBAC  *rbac.Service
	Audit *audit.Service
	Log   *slog.Logger
}

// NewHandler builds the handler.
func NewHandler(db *database.DB, a *auth.Service, rb *rbac.Service, auditor *audit.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Auth: a, RBAC: rb, Audit: auditor, Log: log}
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	authed := h.Auth.Authenticate
	r.With(authed).Get("/api/policies", h.list)
	r.With(h.humanSession).Post("/api/policies", h.create)
	r.With(authed).Post("/api/policies/test", h.test)
	r.With(authed).Get("/api/policies/{id}", h.get)
	r.With(h.humanSession).Put("/api/policies/{id}", h.update)
	r.With(h.humanSession).Delete("/api/policies/{id}", h.remove)
	r.With(authed).Get("/api/policies/{id}/hits", h.hits)
}

// humanSession refuses bearer credentials: an agent holding a user's token must
// not be able to relax a policy.
func (h *Handler) humanSession(next http.Handler) http.Handler {
	authenticated := h.Auth.Authenticate(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, _, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
		if strings.EqualFold(scheme, "Bearer") {
			httpx.JSON(w, http.StatusForbidden, map[string]any{"error": "policy_changes_require_human_session"})
			return
		}
		authenticated.ServeHTTP(w, r)
	})
}

func (h *Handler) fail(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": message})
}

func notFound(w http.ResponseWriter, what string) {
	httpx.JSON(w, http.StatusNotFound, map[string]any{"error": what + " not found"})
}

func forbidden(w http.ResponseWriter, message string) {
	httpx.JSON(w, http.StatusForbidden, map[string]any{"error": message})
}

type viewer struct {
	id      string
	manager bool
}

func (h *Handler) viewer(ctx context.Context) viewer {
	u := auth.UserFrom(ctx)
	return viewer{id: u.ID, manager: h.RBAC.HasCapability(ctx, u.ID, rbac.ManageRegistry)}
}

func (h *Handler) ownsAgent(ctx context.Context, userID, agentID string) (bool, error) {
	if !uuidRe.MatchString(agentID) {
		return false, nil
	}
	var ok bool
	err := h.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agents WHERE id = $1 AND owner_id = $2)`, agentID, userID).Scan(&ok)
	return ok, err
}

// ---------------------------------------------------------------------------
// CRUD
// ---------------------------------------------------------------------------

type view struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Scope       string  `json:"scope"`
	ScopeID     *string `json:"scope_id"`
	ScopeName   *string `json:"scope_name"`
	AppliesTo   string  `json:"applies_to"`
	Condition   string  `json:"condition"`
	Effect      string  `json:"effect"`
	Mode        string  `json:"mode"`
	Priority    int     `json:"priority"`
	Enabled     bool    `json:"enabled"`
	CanEdit     bool    `json:"can_edit"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`

	managed    bool
	ownedAgent bool
}

// selectViews reads policies; $1 is the viewer.
const selectViews = `
	SELECT p.id::text, p.name, COALESCE(p.description, ''), p.scope, p.scope_id::text,
	       CASE p.scope WHEN 'agent' THEN (SELECT name FROM agents WHERE id = p.scope_id)
	                    WHEN 'profile' THEN (SELECT name FROM profiles WHERE id = p.scope_id)
	                    WHEN 'server' THEN (SELECT name FROM mcp_servers WHERE id = p.scope_id) END,
	       p.applies_to, p.condition, p.effect, p.mode, p.priority, p.enabled, p.created_at, p.updated_at, p.managed,
	       p.scope = 'agent' AND EXISTS (SELECT 1 FROM agents WHERE id = p.scope_id AND owner_id = $1)
	  FROM policies p`

// visibleTo limits a non-manager to what can apply to them; $1 is the viewer.
const visibleTo = `(p.scope = 'global'
	OR (p.scope = 'agent' AND EXISTS (SELECT 1 FROM agents WHERE id = p.scope_id AND owner_id = $1))
	OR (p.scope = 'profile' AND EXISTS (SELECT 1 FROM profiles WHERE id = p.scope_id AND user_id = $1))
	OR (p.scope = 'server' AND EXISTS (SELECT 1 FROM mcp_servers WHERE id = p.scope_id AND submitter_id = $1)))`

func scanView(row pgx.Row, v viewer) (*view, error) {
	var p view
	var created, updated time.Time
	if err := row.Scan(&p.ID, &p.Name, &p.Description, &p.Scope, &p.ScopeID, &p.ScopeName, &p.AppliesTo,
		&p.Condition, &p.Effect, &p.Mode, &p.Priority, &p.Enabled, &created, &updated, &p.managed, &p.ownedAgent); err != nil {
		return nil, err
	}
	p.CreatedAt, p.UpdatedAt = httpx.ISOString(created), httpx.ISOString(updated)
	p.CanEdit = v.manager || (p.ownedAgent && !p.managed)
	return &p, nil
}

// load returns the policy in the path if the viewer may see it.
func (h *Handler) load(w http.ResponseWriter, r *http.Request, v viewer) (*view, bool) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		notFound(w, "Policy")
		return nil, false
	}
	query := selectViews + ` WHERE p.id = $2`
	if !v.manager {
		query += ` AND ` + visibleTo
	}
	p, err := scanView(h.DB.QueryRow(r.Context(), query, v.id, id), v)
	if database.IsNoRows(err) {
		notFound(w, "Policy")
		return nil, false
	}
	if err != nil {
		h.fail(w, "Failed to fetch the policy", err)
		return nil, false
	}
	return p, true
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	v := h.viewer(r.Context())
	query := selectViews + ` WHERE $1::uuid IS NOT NULL`
	if !v.manager {
		query += ` AND ` + visibleTo
	}
	rows, err := h.DB.Query(r.Context(), query+` ORDER BY p.priority DESC, p.created_at, p.id`, v.id)
	if err != nil {
		h.fail(w, "Failed to fetch policies", err)
		return
	}
	defer rows.Close()
	out := []*view{}
	for rows.Next() {
		p, err := scanView(rows, v)
		if err != nil {
			h.fail(w, "Failed to fetch policies", err)
			return
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		h.fail(w, "Failed to fetch policies", err)
		return
	}
	mode, err := policy.DefaultMode(r.Context(), h.DB)
	if err != nil {
		h.fail(w, "Failed to fetch policies", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"policies": out, "default": mode})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	if p, ok := h.load(w, r, h.viewer(r.Context())); ok {
		httpx.JSON(w, http.StatusOK, p)
	}
}

type input struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Scope       string  `json:"scope"`
	ScopeID     *string `json:"scope_id"`
	AppliesTo   string  `json:"applies_to"`
	Condition   string  `json:"condition"`
	Effect      string  `json:"effect"`
	Mode        string  `json:"mode"`
	Priority    int     `json:"priority"`
	Enabled     *bool   `json:"enabled"`
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

func invalid(w http.ResponseWriter, message string) { httpx.WriteError(w, httpx.Validation(message)) }

func compileError(w http.ResponseWriter, err error) {
	var ce *policy.CompileError
	if !errors.As(err, &ce) {
		ce = &policy.CompileError{Message: err.Error()}
	}
	httpx.JSON(w, http.StatusBadRequest, map[string]any{
		"error": "invalid_condition", "message": ce.Error(), "line": ce.Line, "column": ce.Column,
	})
}

// check normalises and validates a body, writing the response when it is bad.
func (h *Handler) check(w http.ResponseWriter, r *http.Request, in *input) bool {
	in.Name, in.Condition = strings.TrimSpace(in.Name), strings.TrimSpace(in.Condition)
	if in.Mode == "" {
		in.Mode = policy.ModeEnforce
	}
	if in.AppliesTo == "" {
		in.AppliesTo = policy.AppliesAll
		if in.Effect == string(policy.RequireApproval) {
			in.AppliesTo = policy.KindTool
		}
	}
	if in.Enabled == nil {
		in.Enabled = httpx.Ptr(true)
	}
	if in.ScopeID != nil && *in.ScopeID == "" {
		in.ScopeID = nil
	}
	switch {
	case in.Name == "" || len([]rune(in.Name)) > 100:
		invalid(w, "body/name must have 1 to 100 characters")
	case len([]rune(in.Description)) > 1000:
		invalid(w, "body/description must NOT have more than 1000 characters")
	case !oneOf(in.Scope, policy.ScopeGlobal, policy.ScopeAgent, policy.ScopeProfile, policy.ScopeServer):
		invalid(w, "body/scope must be one of global, agent, profile, server")
	case !oneOf(in.Effect, string(policy.Allow), string(policy.Deny), string(policy.RequireApproval)):
		invalid(w, "body/effect must be one of allow, deny, require_approval")
	case !oneOf(in.Mode, policy.ModeEnforce, policy.ModeAudit):
		invalid(w, "body/mode must be one of enforce, audit")
	case !oneOf(in.AppliesTo, policy.KindTool, policy.KindA2A, policy.AppliesAll):
		invalid(w, "body/applies_to must be one of tool, a2a, all")
	case in.AppliesTo == policy.KindA2A && in.Effect == string(policy.RequireApproval):
		invalid(w, "body/effect require_approval is not available for A2A calls")
	case in.Priority < -1000000 || in.Priority > 1000000:
		invalid(w, "body/priority is out of range")
	case (in.Scope == policy.ScopeGlobal) != (in.ScopeID == nil):
		invalid(w, "body/scope_id is required for every scope but global, and only then")
	case in.ScopeID != nil && !uuidRe.MatchString(*in.ScopeID):
		invalid(w, `body/scope_id must match format "uuid"`)
	default:
		if err := policy.Compile(in.Condition); err != nil {
			compileError(w, err)
			return false
		}
		if in.ScopeID == nil {
			return true
		}
		table := map[string]string{policy.ScopeAgent: "agents", policy.ScopeProfile: "profiles", policy.ScopeServer: "mcp_servers"}[in.Scope]
		var exists bool
		if err := h.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = $1)`, *in.ScopeID).Scan(&exists); err != nil {
			h.fail(w, "Failed to save the policy", err)
			return false
		}
		if !exists {
			invalid(w, "body/scope_id names no "+in.Scope)
			return false
		}
		return true
	}
	return false
}

// mayWrite says whether v may write this body.
func (h *Handler) mayWrite(w http.ResponseWriter, r *http.Request, v viewer, in *input) bool {
	if v.manager {
		return true
	}
	if in.Scope != policy.ScopeAgent || in.ScopeID == nil {
		forbidden(w, "Registry management privileges required: owners may only write policies of scope agent")
		return false
	}
	owns, err := h.ownsAgent(r.Context(), v.id, *in.ScopeID)
	if err != nil {
		h.fail(w, "Failed to save the policy", err)
		return false
	}
	if !owns {
		forbidden(w, "Only the agent's owner or a registry manager may write its policies")
		return false
	}
	if in.Effect == string(policy.Allow) {
		forbidden(w, "Owners may only deny or require approval; allow policies need registry management privileges")
		return false
	}
	return true
}

func (h *Handler) decode(w http.ResponseWriter, r *http.Request) (*input, bool) {
	var in input
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteError(w, err)
		return nil, false
	}
	return &in, h.check(w, r, &in)
}

func duplicate(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	v := h.viewer(r.Context())
	in, ok := h.decode(w, r)
	if !ok || !h.mayWrite(w, r, v, in) {
		return
	}
	var id string
	err := h.DB.QueryRow(r.Context(), `
		INSERT INTO policies (name, description, scope, scope_id, applies_to, condition, effect, mode, priority, enabled,
		                      managed, created_by, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12) RETURNING id::text`,
		in.Name, in.Description, in.Scope, in.ScopeID, in.AppliesTo, in.Condition, in.Effect, in.Mode, in.Priority,
		*in.Enabled, v.manager, v.id).Scan(&id)
	h.saved(w, r, v, id, in, audit.EventAccessPolicyCreated, http.StatusCreated, err)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	v := h.viewer(r.Context())
	p, ok := h.load(w, r, v)
	if !ok {
		return
	}
	if !p.CanEdit {
		forbidden(w, "You may not change this policy")
		return
	}
	in, ok := h.decode(w, r)
	if !ok || !h.mayWrite(w, r, v, in) {
		return
	}
	// The managed condition repeats can_edit against a concurrent change.
	tag, err := h.DB.Exec(r.Context(), `
		UPDATE policies SET name = $2, description = $3, scope = $4, scope_id = $5, applies_to = $6, condition = $7,
		       effect = $8, mode = $9, priority = $10, enabled = $11, managed = $12, updated_by = $13, updated_at = now()
		 WHERE id = $1 AND ($12 OR NOT managed)`,
		p.ID, in.Name, in.Description, in.Scope, in.ScopeID, in.AppliesTo, in.Condition, in.Effect, in.Mode, in.Priority,
		*in.Enabled, v.manager, v.id)
	if err == nil && tag.RowsAffected() == 0 {
		forbidden(w, "You may not change this policy")
		return
	}
	h.saved(w, r, v, p.ID, in, audit.EventAccessPolicyUpdated, http.StatusOK, err)
}

func (h *Handler) saved(w http.ResponseWriter, r *http.Request, v viewer, id string, in *input, event string, status int, err error) {
	if duplicate(err) {
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": "a policy with this name already exists"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to save the policy", err)
		return
	}
	h.log(r, event, map[string]any{
		"policy_id": id, "policy_name": in.Name, "scope": in.Scope, "scope_id": in.ScopeID, "applies_to": in.AppliesTo,
		"condition": in.Condition, "effect": in.Effect, "mode": in.Mode, "enabled": *in.Enabled,
	})
	p, err := scanView(h.DB.QueryRow(r.Context(), selectViews+` WHERE p.id = $2`, v.id, id), v)
	if err != nil {
		h.fail(w, "Failed to fetch the policy", err)
		return
	}
	httpx.JSON(w, status, p)
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	v := h.viewer(r.Context())
	p, ok := h.load(w, r, v)
	if !ok {
		return
	}
	if !p.CanEdit {
		forbidden(w, "You may not delete this policy")
		return
	}
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM policies WHERE id = $1 AND ($2 OR NOT managed)`, p.ID, v.manager)
	if err != nil {
		h.fail(w, "Failed to delete the policy", err)
		return
	}
	if tag.RowsAffected() == 0 {
		forbidden(w, "You may not delete this policy")
		return
	}
	h.log(r, audit.EventAccessPolicyDeleted, map[string]any{
		"policy_id": p.ID, "policy_name": p.Name, "condition": p.Condition, "effect": p.Effect, "mode": p.Mode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) log(r *http.Request, event string, details map[string]any) {
	if err := h.Audit.Log(context.WithoutCancel(r.Context()), event, auth.UserFrom(r.Context()).ID, details); err != nil && h.Log != nil {
		h.Log.Error("failed to write audit event", "event", event, "error", err)
	}
}

// ---------------------------------------------------------------------------
// Dry run
// ---------------------------------------------------------------------------

type testBody struct {
	Input         *json.RawMessage `json:"input"`
	Kind          string           `json:"kind"`
	AgentID       string           `json:"agent_id"`
	UserID        string           `json:"user_id"`
	TargetAgentID string           `json:"target_agent_id"`
	Tool          string           `json:"tool"`
	ServerID      string           `json:"server_id"`
	Method        string           `json:"method"`
	Args          json.RawMessage  `json:"args"`
	Draft         *input           `json:"draft"`
}

// test decides a call against the stored policies, plus an unsaved draft.
func (h *Handler) test(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := h.viewer(ctx)
	var body testBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	engine := policy.New(h.DB)
	var in policy.Input
	if body.Input != nil {
		if !v.manager {
			forbidden(w, "Registry management privileges required to test a raw input")
			return
		}
		dec := json.NewDecoder(strings.NewReader(string(*body.Input)))
		dec.UseNumber()
		if err := dec.Decode(&in); err != nil {
			invalid(w, "body/input must be an object")
			return
		}
		if in.Kind == "" {
			in.Kind = policy.KindTool
		}
		if !oneOf(in.Kind, policy.KindTool, policy.KindA2A) {
			invalid(w, "body/input/kind must be tool or a2a")
			return
		}
	} else {
		var ok bool
		if in, ok = h.buildTest(w, r, v, engine, &body); !ok {
			return
		}
	}

	mode, err := policy.DefaultMode(ctx, h.DB)
	if err != nil {
		h.fail(w, "Failed to test the policies", err)
		return
	}
	policies, err := engine.Load(ctx, in.Kind)
	if err != nil {
		h.fail(w, "Failed to test the policies", err)
		return
	}
	if d := body.Draft; d != nil {
		if d.Name == "" {
			d.Name = "(draft)"
		}
		if !h.check(w, r, d) || !h.mayWrite(w, r, v, d) {
			return
		}
		draft := policy.Policy{
			ID: "draft", Name: d.Name, Scope: d.Scope, AppliesTo: d.AppliesTo, Condition: d.Condition,
			Effect: policy.Effect(d.Effect), Mode: d.Mode, Priority: d.Priority,
		}
		if d.ScopeID != nil {
			draft.ScopeID = *d.ScopeID
		}
		if *d.Enabled {
			policies = append([]policy.Policy{draft}, policies...)
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"decision": policy.Decide(policies, mode, in), "default": mode, "input": in})
}

// buildTest assembles the input from ids, as the gate would.
func (h *Handler) buildTest(w http.ResponseWriter, r *http.Request, v viewer, engine *policy.Engine, body *testBody) (policy.Input, bool) {
	ctx := r.Context()
	var none policy.Input
	call := policy.Call{
		Kind: body.Kind, AgentID: body.AgentID, UserID: body.UserID, TargetID: body.TargetAgentID,
		ToolName: body.Tool, ServerID: body.ServerID, Method: body.Method, IP: policy.IPFrom(ctx),
	}
	if call.Kind == "" {
		call.Kind = policy.KindTool
		if call.TargetID != "" {
			call.Kind = policy.KindA2A
		}
	}
	if !oneOf(call.Kind, policy.KindTool, policy.KindA2A) {
		invalid(w, "body/kind must be tool or a2a")
		return none, false
	}
	for name, id := range map[string]string{
		"agent_id": call.AgentID, "user_id": call.UserID, "target_agent_id": call.TargetID, "server_id": call.ServerID,
	} {
		if id != "" && !uuidRe.MatchString(id) {
			invalid(w, "body/"+name+` must match format "uuid"`)
			return none, false
		}
	}
	if call.Kind == policy.KindTool && call.ToolName == "" {
		invalid(w, "body/tool is required")
		return none, false
	}
	if !v.manager {
		owns, err := h.ownsAgent(ctx, v.id, call.AgentID)
		if err != nil {
			h.fail(w, "Failed to test the policies", err)
			return none, false
		}
		if !owns || (call.UserID != "" && !strings.EqualFold(call.UserID, v.id)) {
			forbidden(w, "You may only test your own agents, acting for yourself")
			return none, false
		}
		call.ServerID = "" // resolved from the agent's profile
	}
	_, args, err := gate.CanonicalArgs(body.Args)
	if err != nil {
		invalid(w, "body/args must be an object")
		return none, false
	}
	call.Args = args
	if call.AgentID != "" {
		if err := h.DB.QueryRow(ctx, `SELECT COALESCE(profile_id::text, '') FROM agents WHERE id = $1`, call.AgentID).
			Scan(&call.ProfileID); err != nil {
			if database.IsNoRows(err) {
				notFound(w, "Agent")
				return none, false
			}
			h.fail(w, "Failed to test the policies", err)
			return none, false
		}
		// An agent without a user of its own acts for its owner.
		if call.UserID == "" && call.Kind == policy.KindTool {
			if err := h.DB.QueryRow(ctx, `SELECT CASE WHEN audience = 'owner' THEN owner_id::text ELSE '' END FROM agents WHERE id = $1`,
				call.AgentID).Scan(&call.UserID); err != nil {
				h.fail(w, "Failed to test the policies", err)
				return none, false
			}
		}
	}
	if call.Kind == policy.KindTool {
		if err := h.resolveTool(ctx, &call); err != nil {
			h.fail(w, "Failed to test the policies", err)
			return none, false
		}
	}
	in, err := engine.Build(ctx, call)
	if err != nil {
		h.fail(w, "Failed to test the policies", err)
		return none, false
	}
	return in, true
}

// resolveTool finds the server and risk of a prefixed tool name through the
// installations of the profile, or through server_id.
func (h *Handler) resolveTool(ctx context.Context, call *policy.Call) error {
	upstream := call.ToolName
	if call.ServerID == "" {
		var serverID, prefix string
		err := h.DB.QueryRow(ctx, `
			SELECT server_id::text, name || '_' FROM profile_servers
			 WHERE profile_id = NULLIF($1, '')::uuid AND status = 'active' AND starts_with($2, name || '_')
			 ORDER BY length(name) DESC LIMIT 1`, call.ProfileID, call.ToolName).Scan(&serverID, &prefix)
		if database.IsNoRows(err) {
			return nil // unknown tool: server and risk stay empty
		}
		if err != nil {
			return err
		}
		call.ServerID, upstream = serverID, strings.TrimPrefix(call.ToolName, prefix)
	} else {
		var name string
		err := h.DB.QueryRow(ctx, `SELECT name FROM mcp_servers WHERE id = $1`, call.ServerID).Scan(&name)
		if err != nil && !database.IsNoRows(err) {
			return err
		}
		upstream = strings.TrimPrefix(call.ToolName, gate.ServerToolPrefix(name))
	}
	rules, err := gate.LoadRules(ctx, h.DB, []string{call.ServerID})
	if err != nil {
		return err
	}
	for _, r := range rules {
		call.Risk = r.Resolve(upstream).Risk
	}
	return nil
}

// ---------------------------------------------------------------------------
// Hits
// ---------------------------------------------------------------------------

type hit struct {
	Source    string  `json:"source"` // gateway | a2a
	ID        string  `json:"id"`
	TS        string  `json:"ts"`
	AgentID   *string `json:"agent_id"`
	AgentName *string `json:"agent_name"`
	ToolName  string  `json:"tool_name"` // A2A: target agent and method
	Decision  string  `json:"decision"`
	Mode      string  `json:"mode"`   // enforce | audit, as it was on that call
	Effect    string  `json:"effect"` // what the policy said or would have said
	TraceID   *string `json:"trace_id"`
}

// hits lists recent calls the policy matched. Without access-audit or registry
// management, only the caller's own calls and agents.
func (h *Handler) hits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := h.viewer(ctx)
	p, ok := h.load(w, r, v)
	if !ok {
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			invalid(w, "querystring/limit must be a number between 1 and 200")
			return
		}
		limit = n
	}
	all := v.manager || h.RBAC.HasCapability(ctx, v.id, rbac.AccessAudit)
	match, _ := json.Marshal([]map[string]string{{"policy_id": p.ID}})
	rows, err := h.DB.Query(ctx, `
		SELECT source, id, ts, agent_id, agent_name, tool_name, decision, mode,
		       COALESCE((SELECT x->>'effect' FROM jsonb_array_elements(hits) x WHERE x->>'policy_id' = $1 LIMIT 1), ''), trace_id
		  FROM (
		       (SELECT 'gateway' AS source, e.id::text AS id, e.ts, e.agent_id::text AS agent_id, a.name AS agent_name,
		               e.tool_name, e.decision,
		               CASE WHEN e.policy_matched @> $2::jsonb THEN 'enforce' ELSE 'audit' END AS mode,
		               CASE WHEN e.policy_matched @> $2::jsonb THEN e.policy_matched ELSE e.policy_audit END AS hits,
		               e.trace_id
		          FROM gateway_events e LEFT JOIN agents a ON a.id = e.agent_id
		         WHERE (e.policy_matched @> $2::jsonb OR e.policy_audit @> $2::jsonb)
		           AND ($3 OR e.user_id = $4 OR a.owner_id = $4)
		         ORDER BY e.id DESC LIMIT $5)
		       UNION ALL
		       (SELECT 'a2a', c.id::text, c.started_at, c.caller_agent_id::text, a.name,
		               COALESCE(t.name, '') || ' ' || c.method, c.decision,
		               CASE WHEN c.policy_matched @> $2::jsonb THEN 'enforce' ELSE 'audit' END,
		               CASE WHEN c.policy_matched @> $2::jsonb THEN c.policy_matched ELSE c.policy_audit END,
		               c.trace_id
		          FROM a2a_calls c
		          LEFT JOIN agents a ON a.id = c.caller_agent_id
		          LEFT JOIN agents t ON t.id = c.target_agent_id
		         WHERE (c.policy_matched @> $2::jsonb OR c.policy_audit @> $2::jsonb)
		           AND ($3 OR a.owner_id = $4 OR t.owner_id = $4)
		         ORDER BY c.started_at DESC LIMIT $5)
		  ) u
		 ORDER BY ts DESC LIMIT $5`, p.ID, string(match), all, v.id, limit)
	if err != nil {
		h.fail(w, "Failed to fetch the policy hits", err)
		return
	}
	defer rows.Close()
	out := []hit{}
	for rows.Next() {
		var x hit
		var ts time.Time
		if err := rows.Scan(&x.Source, &x.ID, &ts, &x.AgentID, &x.AgentName, &x.ToolName, &x.Decision, &x.Mode, &x.Effect, &x.TraceID); err != nil {
			h.fail(w, "Failed to fetch the policy hits", err)
			return
		}
		x.TS = httpx.ISOString(ts)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		h.fail(w, "Failed to fetch the policy hits", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"hits": out})
}
