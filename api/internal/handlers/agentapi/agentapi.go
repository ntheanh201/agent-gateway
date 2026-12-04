// Package agentapi serves the agent-facing AAP surface under /agent/v1: the MCP
// endpoint, direct tool calls, proposals, the agent's own identity and chat
// identity linking. Only agent keys authenticate here, the acting user comes
// from Act-For, and errors are problem details (AAP §14).
package agentapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/agentapp"
	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/handlers/grants"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/idempotency"
	"mcp-relay/api/internal/profilemcp"
	"mcp-relay/api/internal/tracectx"
)

// minRequestsPerMinute is the floor of the per-agent budget for requests that
// are not tool calls (tool calls are charged by the gate).
const minRequestsPerMinute = 60

// linkAttemptsPerMinute bounds guessing of link codes per agent.
const linkAttemptsPerMinute = 10

// Handler serves the agent API.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Audit  *audit.Service
	Log    *slog.Logger

	requests window
	links    window
}

// Register mounts the routes.
func (h *Handler) Register(router chi.Router) {
	// Every request has a W3C trace context (tracectx).
	r := router.With(tracectx.Middleware)
	once := idempotency.Middleware(h.DB, agentapp.IdempotencyRetention, func(r *http.Request) string {
		return principalFrom(r.Context()).agent.ID
	})
	// The grant is checked before a stored response is replayed, so a revoked
	// grant fails the very next request.
	acting := []func(http.Handler) http.Handler{h.authenticate, h.actFor}
	r.With(append(acting, once)...).Post("/agent/v1/mcp", h.mcp)
	r.With(h.authenticate).Get("/agent/v1/mcp", mcpNoStream)
	r.With(h.authenticate).Delete("/agent/v1/mcp", mcpNoStream)
	r.With(append(acting, once)...).Post("/agent/v1/tools/{name}", h.tool)
	r.With(append(acting, once)...).Post("/agent/v1/proposals", h.createProposal)
	r.With(acting...).Get("/agent/v1/proposals/{id}", h.getProposal)
	r.With(h.authenticate).Get("/agent/v1/me", h.me)
	r.With(h.authenticate, once).Post("/agent/v1/links", h.link)
}

// ---------------------------------------------------------------------------
// Authentication and Act-For
// ---------------------------------------------------------------------------

// principal is the agent behind a request and, after actFor, who it acts for.
type principal struct {
	key   *agents.KeyAuth
	agent *agents.Agent // after actFor: the effective view (key ∩ grant)

	userID    string
	userEmail string
	profileID string
}

type ctxKey struct{}

func principalFrom(ctx context.Context) *principal {
	p, _ := ctx.Value(ctxKey{}).(*principal)
	return p
}

func (h *Handler) internal(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	httpx.Problem(w, http.StatusInternalServerError, httpx.ProblemInternal, "Internal Server Error",
		message, "Retry with exponential backoff.", nil)
}

func unauthorized(w http.ResponseWriter, detail string) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	httpx.Problem(w, http.StatusUnauthorized, httpx.ProblemUnauthorized, "Unauthorized", detail,
		"Send a valid agent key as Authorization: Bearer agt_…", nil)
}

func disabled(w http.ResponseWriter, detail string) {
	httpx.Problem(w, http.StatusForbidden, httpx.ProblemAgentDisabled, "Agent disabled", detail,
		"Stop and ask the agent owner or an administrator to enable the agent.", nil)
}

func badRequest(w http.ResponseWriter, detail, hint string) {
	httpx.Problem(w, http.StatusBadRequest, httpx.ProblemBadRequest, "Bad Request", detail, hint, nil)
}

func notFound(w http.ResponseWriter, detail string) {
	httpx.Problem(w, http.StatusNotFound, httpx.ProblemNotFound, "Not Found", detail,
		"List the tools you may use with tools/list on /agent/v1/mcp.", nil)
}

func rateLimited(w http.ResponseWriter, detail string, seconds int) {
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	httpx.Problem(w, http.StatusTooManyRequests, httpx.ProblemRateLimited, "Too Many Requests", detail,
		"Wait at least the Retry-After seconds before sending this request again.", nil)
}

// authenticate admits an active agent identified by its agt_ key (AAP §8.2).
// A disabled agent, or any agent under the kill switch, gets 403 (§6.6).
func (h *Handler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		scheme, token, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
		token = strings.TrimSpace(token)
		if !strings.EqualFold(scheme, "Bearer") || !agents.IsKey(token) {
			unauthorized(w, "an agent key is required")
			return
		}
		key, err := agents.AuthenticateKey(r.Context(), h.DB, token)
		var denial *agents.Denial
		switch {
		case errors.As(err, &denial) && denial.Status == http.StatusForbidden:
			disabled(w, denial.Message)
			return
		case errors.As(err, &denial):
			unauthorized(w, denial.Message)
			return
		case err != nil:
			h.internal(w, "failed to authenticate the agent", err)
			return
		}
		settings, err := agents.LoadSettings(r.Context(), h.DB)
		if err != nil {
			h.internal(w, "failed to check the gateway settings", err)
			return
		}
		switch {
		case settings.KillSwitch:
			disabled(w, "gateway kill switch is on")
			return
		case key.Agent.Status == agents.StatusPending:
			disabled(w, "agent is pending approval")
			return
		case key.Agent.Status != agents.StatusActive:
			disabled(w, "agent is "+key.Agent.Status)
			return
		}
		p := &principal{key: key, agent: key.Agent}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

func (h *Handler) portalURL() string { return h.Config.CORSOrigin + "/grants" }

func (h *Handler) grantURL(agentID string) string {
	return h.portalURL() + "?agent=" + url.QueryEscape(agentID)
}

func (h *Handler) noGrant(w http.ResponseWriter, a *agents.Agent) {
	httpx.Problem(w, http.StatusForbidden, httpx.ProblemNoGrant, "No grant",
		"this user has not granted the agent access",
		"Ask the user to grant access at grant_url, then retry.",
		map[string]any{"portal_url": h.portalURL(), "grant_url": h.grantURL(a.ID)})
}

// actFor finds who the agent acts for and what it may do for them (AAP §6.7,
// §7.6, §8.3, §8.4). It reads the database every time.
func (h *Handler) actFor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		p := principalFrom(ctx)
		a := p.key.Agent
		value := strings.TrimSpace(r.Header.Get("Act-For"))
		var userID string
		if value != "" {
			var err error
			if userID, err = agents.ResolveActFor(ctx, h.DB, a.ID, value); err != nil {
				h.internal(w, "failed to resolve Act-For", err)
				return
			}
		}
		switch a.Audience {
		case agents.AudienceUsers:
			if value == "" {
				httpx.Problem(w, http.StatusBadRequest, httpx.ProblemActForRequired, "Act-For required",
					"this agent acts for users and the request names none",
					"Send Act-For with a user id, an email or external:<system>:<id>.", nil)
				return
			}
			var grant *agents.Grant
			if userID != "" {
				var err error
				if grant, err = agents.LiveGrant(ctx, h.DB, a.ID, userID); err != nil {
					h.internal(w, "failed to check the grant", err)
					return
				}
			}
			if grant == nil {
				// An unknown user and a missing grant look the same.
				if err := grants.Expire(ctx, h.DB, h.Log); err != nil && h.Log != nil {
					h.Log.Warn("failed to end expired grants", "error", err)
				}
				h.noGrant(w, a)
				return
			}
			if err := agents.TouchGrant(ctx, h.DB, grant.ID); err != nil && h.Log != nil {
				h.Log.Warn("failed to update grant last use", "grant_id", grant.ID, "error", err)
			}
			p.agent, p.userID, p.profileID = agents.Effective(a, grant), userID, grant.ProfileID
		default:
			if value != "" && userID != a.OwnerID {
				httpx.Problem(w, http.StatusForbidden, httpx.ProblemActForForbidden, "Act-For not allowed",
					"this agent acts only for its owner",
					"Omit Act-For, or use an agent that users can grant.",
					map[string]any{"portal_url": h.portalURL()})
				return
			}
			if a.ProfileID == "" {
				httpx.Problem(w, http.StatusForbidden, httpx.ProblemForbidden, "No MCP access",
					"this agent has no profile, so it has no tools",
					"Ask the agent owner to give it a profile.", nil)
				return
			}
			p.userID, p.profileID = a.OwnerID, a.ProfileID
		}
		if err := h.DB.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, p.userID).Scan(&p.userEmail); err != nil {
			h.internal(w, "failed to load the user", err)
			return
		}
		if err := agents.Touch(ctx, h.DB, a.ID); err != nil && h.Log != nil {
			h.Log.Warn("failed to update agent last use", "agent_id", a.ID, "error", err)
		}
		// The gate re-resolves this caller, and the grant, on every tool call.
		ctx = agents.WithCaller(ctx, agents.Caller{KeyID: p.key.KeyID, AgentAPI: true})
		ctx = gate.WithClient(ctx, "agent:"+keyLabel(r))
		ctx = gate.WithTrace(ctx, traceID(r))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func keyLabel(r *http.Request) string {
	_, token, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	token = strings.TrimSpace(token)
	return token[:min(len(token), len(agents.KeyPrefix)+6)]
}

// traceID is the agent's trace id (AAP §16.3): X-Trace-Id, else Traceparent.
func traceID(r *http.Request) string {
	id := r.Header.Get("X-Trace-Id")
	if id == "" {
		id = r.Header.Get("Traceparent")
	}
	return id[:min(len(id), 128)]
}

// ---------------------------------------------------------------------------
// Rate limits for requests that are not tool calls
// ---------------------------------------------------------------------------

// window is an in-memory sliding minute per key.
type window struct {
	mu   sync.Mutex
	seen map[string][]time.Time
}

// admit counts a request, or returns the seconds to wait.
func (w *window) admit(key string, limit int) (bool, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen == nil {
		w.seen = map[string][]time.Time{}
	}
	now := time.Now()
	kept := w.seen[key][:0]
	for _, t := range w.seen[key] {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		w.seen[key] = kept
		return false, max(1, int((time.Minute-now.Sub(kept[0])+time.Second-1)/time.Second))
	}
	w.seen[key] = append(kept, now)
	return true, 0
}

func (h *Handler) admitRequest(w http.ResponseWriter, a *agents.Agent) bool {
	ok, wait := h.requests.admit(a.ID, max(a.RatePerMinute, minRequestsPerMinute))
	if !ok {
		rateLimited(w, "agent request limit per minute reached", wait)
	}
	return ok
}

// ---------------------------------------------------------------------------
// The agent itself
// ---------------------------------------------------------------------------

type scopes struct {
	MaxRisk      string   `json:"max_risk"`
	AllowedTools []string `json:"allowed_tools"` // empty: every tool, unless no_tools
	NoTools      bool     `json:"no_tools,omitempty"`
}

func scopesOf(a *agents.Agent) scopes {
	risk, tools, none := a.Scopes()
	return scopes{MaxRisk: risk, AllowedTools: tools, NoTools: none}
}

type userScopes struct {
	ID      string  `json:"id"`
	Email   string  `json:"email"`
	GrantID *string `json:"grant_id"` // null: implicit grant of the owner
	scopes
	ExpiresAt *string `json:"expires_at"`
}

// me describes the agent: identity, audience, maximum scopes and the users who
// granted it with their effective scopes.
func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := principalFrom(ctx).key.Agent
	if !h.admitRequest(w, a) {
		return
	}
	users := []userScopes{}
	add := func(userID string, effective *agents.Agent, grant *agents.Grant) error {
		u := userScopes{ID: userID, scopes: scopesOf(effective)}
		if grant != nil {
			u.GrantID = &grant.ID
			if grant.ExpiresAt != nil {
				u.ExpiresAt = httpx.Ptr(httpx.ISOString(*grant.ExpiresAt))
			}
		}
		if err := h.DB.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, userID).Scan(&u.Email); err != nil {
			return err
		}
		users = append(users, u)
		return nil
	}
	var err error
	if a.Audience == agents.AudienceUsers {
		var live []*agents.Grant
		if live, err = agents.LiveGrants(ctx, h.DB, a.ID); err == nil {
			for _, g := range live {
				if err = add(g.UserID, agents.Effective(a, g), g); err != nil {
					break
				}
			}
		}
	} else if a.ProfileID != "" {
		err = add(a.OwnerID, a, nil)
	}
	var description, purpose *string
	if err == nil {
		err = h.DB.QueryRow(ctx, `SELECT description, purpose FROM agents WHERE id = $1`, a.ID).Scan(&description, &purpose)
	}
	if err != nil {
		h.internal(w, "failed to describe the agent", err)
		return
	}
	maxScopes := scopesOf(a)
	httpx.JSON(w, http.StatusOK, map[string]any{
		"agent": map[string]any{
			"id": a.ID, "name": a.Name, "description": description, "purpose": purpose,
			"status": a.Status, "audience": a.Audience,
			"owner": map[string]any{"id": a.OwnerID, "email": principalFrom(ctx).key.Email},
		},
		"audience":   a.Audience,
		"max_scopes": maxScopes,
		"users":      users,
		"portal_url": h.portalURL(),
		"grant_url":  h.grantURL(a.ID),
	})
}

// link redeems a one-time code a user sent in chat (AAP §7.7.2).
func (h *Handler) link(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := principalFrom(ctx).key.Agent
	if ok, wait := h.links.admit(a.ID, linkAttemptsPerMinute); !ok {
		rateLimited(w, "too many link attempts", wait)
		return
	}
	var body struct {
		Code     string `json:"code"`
		External string `json:"external"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		badRequest(w, "the body must be a JSON object", `Send {"code":"…","external":"external:<system>:<id>"}.`)
		return
	}
	system, id, ok := agents.ParseExternal(body.External)
	if !ok || body.Code == "" {
		badRequest(w, "code and external are required", `Send {"code":"…","external":"external:<system>:<id>"}.`)
		return
	}
	link, err := agents.RedeemLinkCode(ctx, h.DB, body.Code, system, id, a.ID)
	switch {
	case errors.Is(err, agents.ErrBadCode):
		badRequest(w, err.Error(), "Ask the user for a new code from the portal.")
		return
	case errors.Is(err, agents.ErrLinkTaken):
		httpx.Problem(w, http.StatusConflict, httpx.ProblemConflict, "Conflict", err.Error(),
			"The user holding that link must remove it in the portal first.", nil)
		return
	case err != nil:
		h.internal(w, "failed to link the identity", err)
		return
	}
	external := "external:" + system + ":" + id
	if h.Audit != nil {
		if err := h.Audit.Log(context.WithoutCancel(ctx), audit.EventChatIdentityLinked, link.UserID,
			map[string]any{"link_id": link.ID, "agent_id": a.ID, "external": external, "trace_id": traceID(r)}); err != nil && h.Log != nil {
			h.Log.Error("failed to write audit event", "event", audit.EventChatIdentityLinked, "error", err)
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"id": link.ID, "external": external, "user": map[string]any{"id": link.UserID}})
}

// session opens the acting user's profile. The caller must close it.
func (h *Handler) session(w http.ResponseWriter, r *http.Request) (*profilemcp.Session, string, bool) {
	p := principalFrom(r.Context())
	var name string
	err := h.DB.QueryRow(r.Context(),
		`SELECT name FROM profiles WHERE id = $1 AND user_id = $2`, p.profileID, p.userID).Scan(&name)
	if database.IsNoRows(err) {
		notFound(w, "the profile no longer exists")
		return nil, "", false
	}
	if err != nil {
		h.internal(w, "failed to open the profile", err)
		return nil, "", false
	}
	s := profilemcp.NewSession(h.DB, h.Config, h.Log, p.profileID, p.userID)
	if err := s.Initialize(r.Context()); err != nil {
		_ = s.Close(context.Background())
		h.internal(w, "failed to open the profile", err)
		return nil, "", false
	}
	return s, name, true
}

func chiParam(r *http.Request, name string) string {
	v := chi.URLParam(r, name)
	if decoded, err := url.PathUnescape(v); err == nil {
		return decoded
	}
	return v
}
