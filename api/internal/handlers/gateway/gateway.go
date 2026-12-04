// Package gateway implements the Agent Gateway HTTP API: per-tool risk
// policies and the proposals a human approves.
package gateway

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/profilemcp"
	"mcp-relay/api/internal/rbac"
)

const maxTemplateLength = 500

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Handler serves the gateway policy and proposal routes.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Auth   *auth.Service
	RBAC   *rbac.Service
	Gate   *gate.Gate
	Log    *slog.Logger
}

// NewHandler builds the gateway handler.
func NewHandler(db *database.DB, cfg *config.Config, a *auth.Service, rb *rbac.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Config: cfg, Auth: a, RBAC: rb, Gate: gate.New(db, cfg, log), Log: log}
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	authed := h.Auth.Authenticate
	r.With(authed).Get("/api/gateway/policies", h.listPolicies)
	// Decisions and policy changes are for humans only: an agent holding a
	// token must not be able to approve its own call or relax a policy.
	r.With(h.humanSession, h.RBAC.RequireRegistryManager).Put("/api/gateway/policies/{serverId}/{toolName}", h.putPolicy)
	r.With(authed).Get("/api/gateway/proposals", h.listProposals)
	r.With(authed).Get("/api/gateway/proposals/{id}", h.getProposal)
	r.With(h.humanSession).Post("/api/gateway/proposals/{id}/approve", h.approve)
	r.With(h.humanSession).Post("/api/gateway/proposals/{id}/reject", h.reject)
}

// humanSession authenticates with the session cookie only. Any bearer
// credential (API key or OAuth access token) is refused.
func (h *Handler) humanSession(next http.Handler) http.Handler {
	authenticated := h.Auth.Authenticate(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, _, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
		if strings.EqualFold(scheme, "Bearer") {
			httpx.JSON(w, http.StatusForbidden, map[string]any{"error": "approval_requires_human_session"})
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

// ---------------------------------------------------------------------------
// Policies
// ---------------------------------------------------------------------------

type policy struct {
	ToolName       string  `json:"tool_name"`
	Risk           string  `json:"risk"`
	EffectTemplate *string `json:"effect_template"`
	Source         string  `json:"source"`
}

type server struct {
	name      string
	status    string
	submitter string
	metadata  []byte
}

func (h *Handler) loadServer(ctx context.Context, id string) (*server, error) {
	if !uuidRe.MatchString(id) {
		return nil, nil
	}
	s := &server{}
	err := h.DB.QueryRow(ctx,
		`SELECT name, status, submitter_id::text, tools_metadata FROM mcp_servers WHERE id = $1`, id).
		Scan(&s.name, &s.status, &s.submitter, &s.metadata)
	if database.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (h *Handler) listPolicies(w http.ResponseWriter, r *http.Request) {
	serverID := r.URL.Query().Get("server_id")
	if !uuidRe.MatchString(serverID) {
		httpx.WriteError(w, httpx.Validation(`querystring/server_id must match format "uuid"`))
		return
	}
	s, err := h.loadServer(r.Context(), serverID)
	if err != nil {
		h.fail(w, "Failed to fetch policies", err)
		return
	}
	user := auth.UserFrom(r.Context())
	if s == nil || (s.status != "published" && s.submitter != user.ID &&
		!h.RBAC.HasCapability(r.Context(), user.ID, rbac.ManageRegistry)) {
		notFound(w, "Server")
		return
	}
	rules, err := gate.LoadRules(r.Context(), h.DB, []string{serverID})
	if err != nil {
		h.fail(w, "Failed to fetch policies", err)
		return
	}
	var serverRules gate.ServerRules
	for _, v := range rules {
		serverRules = v
	}
	policies := []policy{}
	for _, tool := range gate.ToolsFromMetadata(s.name, s.metadata) {
		rule := serverRules.Resolve(tool.Name)
		p := policy{ToolName: tool.Name, Risk: rule.Risk, Source: rule.Source}
		if rule.EffectTemplate != "" {
			p.EffectTemplate = &rule.EffectTemplate
		}
		policies = append(policies, p)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"policies": policies})
}

func (h *Handler) putPolicy(w http.ResponseWriter, r *http.Request) {
	serverID := chi.URLParam(r, "serverId")
	toolName := chi.URLParam(r, "toolName")
	if decoded, err := url.PathUnescape(toolName); err == nil {
		toolName = decoded
	}
	var body struct {
		Risk           string  `json:"risk"`
		EffectTemplate *string `json:"effect_template"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !gate.ValidRisk(body.Risk) {
		httpx.WriteError(w, httpx.Validation("body/risk must be one of read, write, destructive, blocked"))
		return
	}
	var template *string
	if body.EffectTemplate != nil {
		if t := strings.TrimSpace(*body.EffectTemplate); t != "" {
			if len([]rune(t)) > maxTemplateLength {
				httpx.WriteError(w, httpx.Validation("body/effect_template must NOT have more than 500 characters"))
				return
			}
			template = &t
		}
	}
	s, err := h.loadServer(r.Context(), serverID)
	if err != nil {
		h.fail(w, "Failed to save policy", err)
		return
	}
	if s == nil {
		notFound(w, "Server")
		return
	}
	// Policies are keyed by upstream name; accept the discovery-prefixed form.
	known := map[string]bool{}
	for _, tool := range gate.ToolsFromMetadata(s.name, s.metadata) {
		known[tool.Name] = true
	}
	if trimmed := strings.TrimPrefix(toolName, gate.ServerToolPrefix(s.name)); !known[toolName] && known[trimmed] {
		toolName = trimmed
	}
	user := auth.UserFrom(r.Context())
	if _, err := h.DB.Exec(r.Context(), `
		INSERT INTO tool_policies (server_id, tool_name, risk, effect_template, updated_by, updated_at)
		VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (server_id, tool_name) DO UPDATE
		   SET risk = EXCLUDED.risk, effect_template = EXCLUDED.effect_template,
		       updated_by = EXCLUDED.updated_by, updated_at = now()`,
		serverID, toolName, body.Risk, template, user.ID); err != nil {
		h.fail(w, "Failed to save policy", err)
		return
	}
	httpx.JSON(w, http.StatusOK, policy{ToolName: toolName, Risk: body.Risk, EffectTemplate: template, Source: gate.SourcePolicy})
}

// ---------------------------------------------------------------------------
// Proposals
// ---------------------------------------------------------------------------

func (h *Handler) listProposals(w http.ResponseWriter, r *http.Request) {
	state := httpx.Query(r, "state", "pending")
	if state != "pending" && state != "all" {
		httpx.WriteError(w, httpx.Validation("querystring/state must be one of pending, all"))
		return
	}
	proposals, err := h.Gate.List(r.Context(), auth.UserFrom(r.Context()).ID, state == "pending")
	if err != nil {
		h.fail(w, "Failed to fetch proposals", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"proposals": proposals})
}

// visible loads the proposal named in the path if the caller may see and
// decide it: its own user, or a registry manager.
func (h *Handler) visible(w http.ResponseWriter, r *http.Request) (*gate.Proposal, bool) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		notFound(w, "Proposal")
		return nil, false
	}
	p, err := h.Gate.Get(r.Context(), id)
	if errors.Is(err, gate.ErrNotFound) {
		notFound(w, "Proposal")
		return nil, false
	}
	if err != nil {
		h.fail(w, "Failed to fetch proposal", err)
		return nil, false
	}
	user := auth.UserFrom(r.Context())
	if p.UserID != user.ID && !h.RBAC.HasCapability(r.Context(), user.ID, rbac.ManageRegistry) {
		notFound(w, "Proposal")
		return nil, false
	}
	return p, true
}

func (h *Handler) getProposal(w http.ResponseWriter, r *http.Request) {
	if p, ok := h.visible(w, r); ok {
		httpx.JSON(w, http.StatusOK, p)
	}
}

func (h *Handler) decisionError(w http.ResponseWriter, r *http.Request, id string, err error) {
	switch {
	case errors.Is(err, gate.ErrNotFound):
		notFound(w, "Proposal")
	case errors.Is(err, gate.ErrNotPending):
		body := map[string]any{"error": "proposal_not_pending"}
		if p, getErr := h.Gate.Get(r.Context(), id); getErr == nil {
			body["state"] = p.State
		}
		httpx.JSON(w, http.StatusConflict, body)
	default:
		h.fail(w, "Failed to decide proposal", err)
	}
}

func (h *Handler) approve(w http.ResponseWriter, r *http.Request) {
	p, ok := h.visible(w, r)
	if !ok {
		return
	}
	// Refuse while the proposal could not run, leaving it pending: the kill
	// switch may be lifted or the agent resumed before it expires.
	if p.State == gate.StatePending {
		reason, err := h.Gate.ExecutionBlock(r.Context(), p, p.Risk)
		if err != nil {
			h.fail(w, "Failed to decide proposal", err)
			return
		}
		if reason != "" {
			httpx.JSON(w, http.StatusConflict, map[string]any{"error": "execution_blocked", "reason": reason})
			return
		}
	}
	claimed, err := h.Gate.Claim(r.Context(), p.ID, auth.UserFrom(r.Context()).ID)
	if err != nil {
		h.decisionError(w, r, p.ID, err)
		return
	}
	// Run as the proposal's user, whoever approved it.
	session := profilemcp.NewSession(h.DB, h.Config, h.Log, claimed.ProfileID, claimed.UserID)
	defer func() { _ = session.Close(context.Background()) }()
	done, err := session.ExecuteApproved(r.Context(), claimed)
	if err != nil {
		h.fail(w, "Proposal was approved but its outcome could not be saved", err)
		return
	}
	httpx.JSON(w, http.StatusOK, done)
}

func (h *Handler) reject(w http.ResponseWriter, r *http.Request) {
	p, ok := h.visible(w, r)
	if !ok {
		return
	}
	rejected, err := h.Gate.Reject(r.Context(), p.ID, auth.UserFrom(r.Context()).ID)
	if err != nil {
		h.decisionError(w, r, p.ID, err)
		return
	}
	httpx.JSON(w, http.StatusOK, rejected)
}
