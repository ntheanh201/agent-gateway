// Package agentopenapi serves GET /agent/v1/openapi.json (AAP §12): the OpenAPI
// 3.1 description of the agent API and, for a caller with an agent key, of the
// tools it may use.
package agentopenapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/agentevents"
	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/profilemcp"
)

// Handler serves the document.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Log    *slog.Logger

	requests window
}

// minRequestsPerMinute is the floor of the per-agent budget, as on the other
// /agent/v1 reads.
const minRequestsPerMinute = 60

// window is an in-memory sliding minute per key.
type window struct {
	mu   sync.Mutex
	seen map[string][]time.Time
}

// admit counts a request and returns 0, or the seconds to wait.
func (w *window) admit(key string, limit int) int {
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
		return max(1, int((time.Minute-now.Sub(kept[0])+time.Second-1)/time.Second))
	}
	w.seen[key] = append(kept, now)
	return 0
}

// Register mounts the route.
func (h *Handler) Register(r chi.Router) {
	r.Get("/agent/v1/openapi.json", h.serve)
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "Authorization, Act-For")
	origin := h.Config.CORSOrigin
	authorization := r.Header.Get("Authorization")
	if authorization == "" {
		httpx.JSON(w, http.StatusOK, document(origin, nil,
			"Send an agent key to also list the tools the agent may use."))
		return
	}
	scheme, token, _ := strings.Cut(strings.TrimSpace(authorization), " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(scheme, "Bearer") || !agents.IsKey(token) {
		unauthorized(w, "only an agent key is accepted here")
		return
	}
	ctx := r.Context()
	key, err := agents.AuthenticateKey(ctx, h.DB, token)
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	agent := key.Agent
	reason, err := agentevents.Allowed(ctx, h.DB, agent.ID)
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	if reason != "" {
		disabled(w, reason)
		return
	}
	// Listing tools opens upstream sessions, so it is limited per agent (AAP §15).
	if wait := h.requests.admit(agent.ID, max(agent.RatePerMinute, minRequestsPerMinute)); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(wait))
		httpx.Problem(w, http.StatusTooManyRequests, httpx.ProblemRateLimited, "Too Many Requests",
			"agent request limit per minute reached", "Wait at least the Retry-After seconds before retrying.", nil)
		return
	}

	actFor := strings.TrimSpace(r.Header.Get("Act-For"))
	userID, profileID := agent.OwnerID, agent.ProfileID
	if actFor == "" && agent.Audience == agents.AudienceUsers {
		httpx.JSON(w, http.StatusOK, document(origin, nil,
			"This agent acts for users: send Act-For to list the tools it may use for that user."))
		return
	}
	if actFor != "" {
		id, err := agents.ResolveActFor(ctx, h.DB, agent.ID, actFor)
		if err != nil {
			h.refuse(w, r, err)
			return
		}
		if agent.Audience == agents.AudienceOwner {
			if id != agent.OwnerID {
				httpx.Problem(w, http.StatusForbidden, httpx.ProblemActForForbidden, "Act-For not allowed",
					"this agent acts only for its owner", "Omit Act-For or name the agent's owner.",
					map[string]any{"portal_url": origin + "/grants"})
				return
			}
		} else {
			var grant *agents.Grant
			if id != "" {
				if grant, err = agents.LiveGrant(ctx, h.DB, agent.ID, id); err != nil {
					h.refuse(w, r, err)
					return
				}
			}
			if grant == nil {
				httpx.Problem(w, http.StatusForbidden, httpx.ProblemNoGrant, "No grant",
					"the user has not granted this agent access",
					"Ask the user to open grant_url and grant access, then retry.", map[string]any{
						"portal_url": origin + "/grants",
						"grant_url":  origin + "/grants?agent=" + agent.ID,
					})
				return
			}
			userID, profileID = grant.UserID, grant.ProfileID
		}
	}

	if profileID == "" { // an external agent without a profile has no tools
		httpx.JSON(w, http.StatusOK, document(origin, nil, "This agent has no profile, so it has no tools."))
		return
	}

	tools, err := h.tools(ctx, key.KeyID, userID, profileID)
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, document(origin, tools, ""))
}

// tools lists what the agent may use for the user, through the same session
// code that answers its MCP tools/list.
func (h *Handler) tools(ctx context.Context, keyID, userID, profileID string) ([]Tool, error) {
	ctx = agents.WithCaller(ctx, agents.Caller{KeyID: keyID, AgentAPI: true})
	session := profilemcp.NewSession(h.DB, h.Config, h.Log, profileID, userID)
	if err := session.Initialize(ctx); err != nil {
		return nil, err
	}
	defer func() { _ = session.Close(ctx) }()
	listed, err := session.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Tool, 0, len(listed))
	for _, t := range listed {
		name, _ := t["name"].(string)
		call, err := session.Inspect(name)
		if err != nil {
			continue // not callable, so not described
		}
		description, _ := t["description"].(string)
		out = append(out, Tool{Name: name, Description: description, InputSchema: t["inputSchema"], Risk: call.Rule.Risk})
	}
	return out, nil
}

func unauthorized(w http.ResponseWriter, detail string) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	httpx.Problem(w, http.StatusUnauthorized, httpx.ProblemUnauthorized, "Unauthorized", detail,
		"Send a valid agent key as Authorization: Bearer agt_…, or no Authorization header.", nil)
}

func disabled(w http.ResponseWriter, detail string) {
	httpx.Problem(w, http.StatusForbidden, httpx.ProblemAgentDisabled, "Agent disabled", detail,
		"Ask the agent owner or an administrator to enable the agent.", nil)
}

func (h *Handler) refuse(w http.ResponseWriter, r *http.Request, err error) {
	var denial *agents.Denial
	switch {
	case errors.As(err, &denial) && denial.Status == http.StatusUnauthorized:
		unauthorized(w, denial.Message)
	case errors.As(err, &denial):
		disabled(w, denial.Message)
	default:
		if h.Log != nil {
			h.Log.Error("agent openapi failed", "error", err, "url", r.URL.String())
		}
		httpx.Problem(w, http.StatusInternalServerError, httpx.ProblemInternal, "Internal Server Error",
			"the document could not be built", "Retry with exponential backoff.", nil)
	}
}
