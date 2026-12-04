package mcpprofiles

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/httpx"
)

// JSON-RPC error codes of the gateway.
const (
	codeDenied      = -32001
	codeRateLimited = -32029
)

// Agent keys (agt_…) are authenticated here and nowhere else: auth.Service
// rejects them, so they only reach the profile MCP endpoints.
func (h *Handler) authenticateAgentKey(w http.ResponseWriter, r *http.Request, token string) (*auth.User, agents.Caller, bool) {
	key, err := agents.AuthenticateKey(r.Context(), h.DB, token)
	if err != nil {
		h.refuse(w, err)
		return nil, agents.Caller{}, false
	}
	// A key of an agent that acts for its owner must not claim another user
	// (AAP §6.7). Agents that act for users are refused by admit below.
	if actFor := r.Header.Get("Act-For"); actFor != "" && key.Agent.Audience == agents.AudienceOwner {
		id, err := agents.ResolveActFor(r.Context(), h.DB, key.Agent.ID, actFor)
		if err != nil {
			h.refuse(w, err)
			return nil, agents.Caller{}, false
		}
		if id != key.Agent.OwnerID {
			h.writeJSONRPCError(w, http.StatusForbidden, nil, codeDenied, "agent acts only for its owner")
			return nil, agents.Caller{}, false
		}
	}
	now := httpx.NowISO()
	user := &auth.User{ID: key.Agent.OwnerID, Username: key.Username, Email: key.Email, CreatedAt: now, UpdatedAt: now}
	return user, agents.Caller{KeyID: key.KeyID}, true
}

// admit refuses callers the gateway does not accept on this profile and returns
// the request marked with the caller, for the session and the gate.
func (h *Handler) admit(w http.ResponseWriter, r *http.Request, caller agents.Caller, userID, profileID string) (*http.Request, *agents.Agent, bool) {
	agent, denial, err := agents.Admit(r.Context(), h.DB, caller, userID, profileID)
	if err == nil && denial != nil {
		err = denial
	}
	if err != nil {
		h.refuse(w, err)
		return r, nil, false
	}
	return r.WithContext(agents.WithCaller(r.Context(), caller)), agent, true
}

func (h *Handler) refuse(w http.ResponseWriter, err error) {
	var denial *agents.Denial
	switch {
	case !errors.As(err, &denial):
		h.fail(w, "Failed to verify the caller", err)
	case denial.Status == http.StatusUnauthorized:
		httpx.JSON(w, denial.Status, map[string]any{"error": denial.Message})
	default:
		h.writeJSONRPCError(w, denial.Status, nil, codeDenied, denial.Message)
	}
}

// streamAuth authenticates the streamable/SSE routes: agent keys, else the
// usual API key or session.
func (h *Handler) streamAuth(next http.Handler) http.Handler {
	proceed := func(w http.ResponseWriter, r *http.Request, caller agents.Caller) {
		user := auth.UserFrom(r.Context())
		if r, _, ok := h.admit(w, r, caller, user.ID, chi.URLParam(r, "profileId")); ok {
			next.ServeHTTP(w, r)
		}
	}
	personal := h.Auth.Authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proceed(w, r, agents.Caller{})
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !bearer || !agents.IsKey(token) {
			personal.ServeHTTP(w, r)
			return
		}
		user, caller, ok := h.authenticateAgentKey(w, r, token)
		if !ok {
			return
		}
		proceed(w, r.WithContext(auth.WithUser(r.Context(), user)), caller)
	})
}
