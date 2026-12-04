// Package agentevents serves the AAP event stream (§11): SSE, catch-up and ack
// for agents, and an agent's presence for the console.
package agentevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/agentapp"
	core "mcp-relay/api/internal/agentevents"
	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/idempotency"
	"mcp-relay/api/internal/mcpclient"
	"mcp-relay/api/internal/rbac"
)

const (
	defaultLimit = 100
	maxLimit     = 500
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Handler serves the event routes.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Auth   *auth.Service
	RBAC   *rbac.Service
	Events *core.Service
	Log    *slog.Logger
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	r.With(h.agentKey).Get("/agent/v1/events/stream", h.stream)
	r.With(h.agentKey).Get("/agent/v1/events", h.list)
	once := idempotency.Middleware(h.DB, agentapp.IdempotencyRetention, func(r *http.Request) string {
		return agentFrom(r.Context()).Agent.ID
	})
	r.With(h.agentKey, once).Post("/agent/v1/events/{id}/ack", h.ack)
	r.With(h.Auth.Authenticate).Get("/api/agents/{id}/presence", h.presence)
}

type ctxKey struct{}

func agentFrom(ctx context.Context) *agents.KeyAuth {
	k, _ := ctx.Value(ctxKey{}).(*agents.KeyAuth)
	return k
}

func unauthorized(w http.ResponseWriter, detail string) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	httpx.Problem(w, http.StatusUnauthorized, httpx.ProblemUnauthorized, "Unauthorized", detail,
		"Send a valid agent key as Authorization: Bearer agt_…", nil)
}

func disabled(w http.ResponseWriter, detail string) {
	httpx.Problem(w, http.StatusForbidden, httpx.ProblemAgentDisabled, "Agent disabled", detail,
		"Stop reconnecting and ask the agent owner or an administrator to enable the agent.", nil)
}

func (h *Handler) internal(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	httpx.Problem(w, http.StatusInternalServerError, httpx.ProblemInternal, "Internal Server Error",
		message, "Retry with exponential backoff.", nil)
}

// agentKey admits an active agent authenticated by its agt_ key, and nothing
// else (§11.1.2).
func (h *Handler) agentKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
		token = strings.TrimSpace(token)
		if !strings.EqualFold(scheme, "Bearer") || !agents.IsKey(token) {
			unauthorized(w, "an agent key is required")
			return
		}
		k, err := agents.AuthenticateKey(r.Context(), h.DB, token)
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
		reason, err := core.Allowed(r.Context(), h.DB, k.Agent.ID)
		if err != nil {
			h.internal(w, "failed to check the agent", err)
			return
		}
		if reason != "" {
			disabled(w, reason)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, k)))
	})
}

func types(r *http.Request) []string {
	var out []string
	for _, v := range r.URL.Query()["types"] {
		for _, t := range strings.Split(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	k := agentFrom(r.Context())
	last := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	conn, backlog, err := h.Events.Subscribe(r.Context(), k.Agent.ID, k.KeyID, k.Agent.OwnerID, types(r), last != "", last)
	if err != nil {
		h.internal(w, "failed to open the event stream", err)
		return
	}
	defer h.Events.Unsubscribe(conn)

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache, no-store")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	source := core.Source(h.Config.CORSOrigin)
	write := func(s string) bool {
		if _, err := io.WriteString(w, s); err != nil {
			return false
		}
		mcpclient.Flush(w)
		return true
	}
	send := func(e core.Event) bool {
		body, err := json.Marshal(e.CloudEvent(source)) // one line: Marshal escapes newlines
		if err != nil {
			if h.Log != nil {
				h.Log.Error("failed to encode agent event", "id", e.ID(), "error", err)
			}
			return false
		}
		return write(fmt.Sprintf("id: %s\ndata: %s\n\n", e.ID(), body))
	}

	if !write(": connected\n\n") {
		h.Events.Release(conn, backlog)
		return
	}
	for i, e := range backlog {
		select {
		case <-conn.Done():
			h.Events.Release(conn, backlog[i:])
			return
		default:
		}
		if r.Context().Err() != nil || !send(e) {
			h.Events.Release(conn, backlog[i:])
			return
		}
	}

	// A little under ping_interval, so the gap never exceeds it (§11.4.1).
	ping := time.NewTicker(h.Events.Params.PingInterval * 9 / 10)
	defer ping.Stop()
	for {
		// A closed agent gets nothing more, even with events queued.
		select {
		case <-conn.Done():
			return
		default:
		}
		select {
		case <-r.Context().Done():
			return
		case <-conn.Done():
			return
		case e := <-conn.Events():
			if !send(e) {
				h.Events.Release(conn, []core.Event{e})
				return
			}
			if len(conn.Events()) == 0 {
				conn.Wake()
			}
		case <-ping.C:
			if !write(": ping\n\n") {
				return
			}
			if err := core.Seen(r.Context(), h.DB, k.Agent.ID); err != nil && r.Context().Err() == nil && h.Log != nil {
				h.Log.Warn("failed to record agent presence", "agent_id", k.Agent.ID, "error", err)
			}
		}
	}
}

func badRequest(w http.ResponseWriter, detail, hint string) {
	httpx.Problem(w, http.StatusBadRequest, httpx.ProblemBadRequest, "Bad Request", detail, hint, nil)
}

// list is the catch-up read (§11.7).
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	k := agentFrom(r.Context())
	limit := defaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			badRequest(w, "limit must be a positive integer", fmt.Sprintf("Use a limit between 1 and %d.", maxLimit))
			return
		}
		limit = min(n, maxLimit)
	}
	after := r.URL.Query().Get("after")
	if after == "0" { // "from the start", as clients often send before they hold an id
		after = ""
	}
	events, err := core.List(r.Context(), h.DB, k.Agent.ID, after, types(r), limit)
	switch {
	case errors.Is(err, core.ErrBadID):
		badRequest(w, "after is not an event id", "Send the id of an event you received, or omit after.")
		return
	case errors.Is(err, core.ErrCursorExpired):
		httpx.Problem(w, http.StatusGone, httpx.ProblemCursorExpired, "Cursor expired",
			"events after this id are no longer kept",
			"Read the current state through the API, then call this endpoint without after.", nil)
		return
	case err != nil:
		h.internal(w, "failed to list events", err)
		return
	}
	if err := core.Seen(r.Context(), h.DB, k.Agent.ID); err != nil {
		h.internal(w, "failed to record agent presence", err)
		return
	}
	source := core.Source(h.Config.CORSOrigin)
	out := make([]core.CloudEvent, len(events))
	for i, e := range events {
		out[i] = e.CloudEvent(source)
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]any{"events": out})
}

func (h *Handler) ack(w http.ResponseWriter, r *http.Request) {
	err := core.Ack(r.Context(), h.DB, agentFrom(r.Context()).Agent.ID, chi.URLParam(r, "id"))
	switch {
	case errors.Is(err, core.ErrNotFound):
		httpx.Problem(w, http.StatusNotFound, httpx.ProblemNotFound, "Not Found", "no such event",
			"Acknowledge the id of an event you received.", nil)
	case err != nil:
		h.internal(w, "failed to acknowledge the event", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// presence is the console view of §11.5.3, for the owner or a registry manager
// with a human session.
func (h *Handler) presence(w http.ResponseWriter, r *http.Request) {
	scheme, _, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	if strings.EqualFold(scheme, "Bearer") {
		httpx.JSON(w, http.StatusForbidden, map[string]any{"error": "requires_human_session"})
		return
	}
	id := chi.URLParam(r, "id")
	var a *agents.Agent
	if uuidRe.MatchString(id) {
		var err error
		if a, err = agents.Load(r.Context(), h.DB, id); err != nil {
			h.presenceFailed(w, err)
			return
		}
	}
	user := auth.UserFrom(r.Context())
	if a == nil || (a.OwnerID != user.ID && !h.RBAC.HasCapability(r.Context(), user.ID, rbac.ManageRegistry)) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Agent not found"})
		return
	}
	online, lastSeen, missed, err := core.Presence(r.Context(), h.DB, a.ID)
	if err != nil {
		h.presenceFailed(w, err)
		return
	}
	var seen *string
	if lastSeen != nil {
		seen = httpx.Ptr(httpx.ISOString(*lastSeen))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"online": online, "last_seen": seen, "missed_acks": missed, "open_streams": core.OpenStreams(a.ID),
	})
}

func (h *Handler) presenceFailed(w http.ResponseWriter, err error) {
	if h.Log != nil {
		h.Log.Error("failed to read agent presence", "error", err)
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to read agent presence"})
}
