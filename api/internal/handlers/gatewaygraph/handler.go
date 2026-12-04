// Package gatewaygraph serves the map of who calls what through the gateway
// (GET /api/gateway/graph) and the traces that stitch one piece of work
// together (GET /api/gateway/traces).
//
// Visibility: users with manage-registry see everything; others see their own
// agents, those agents' direct neighbours, and the spans they are a party to.
package gatewaygraph

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
)

// Handler serves the graph and traces read API.
type Handler struct {
	DB   *database.DB
	Auth *auth.Service
	RBAC *rbac.Service
	Log  *slog.Logger
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	r.With(h.Auth.Authenticate).Get("/api/gateway/graph", h.graph)
	r.With(h.Auth.Authenticate).Get("/api/gateway/traces", h.traces)
	r.With(h.Auth.Authenticate).Get("/api/gateway/traces/{traceId}", h.trace)
}

// viewer is who is looking.
type viewer struct {
	userID string
	all    bool
}

func (h *Handler) viewer(w http.ResponseWriter, r *http.Request) (viewer, bool) {
	u := auth.UserFrom(r.Context())
	if u == nil || u.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return viewer{}, false
	}
	return viewer{userID: u.ID, all: h.RBAC != nil && h.RBAC.HasCapability(r.Context(), u.ID, rbac.ManageRegistry)}, true
}

var windows = map[string]time.Duration{
	"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour,
}

func window(w http.ResponseWriter, r *http.Request) (string, time.Time, bool) {
	name := r.URL.Query().Get("window")
	if name == "" {
		name = "24h"
	}
	d, ok := windows[name]
	if !ok {
		httpx.WriteError(w, httpx.Validation("querystring/window must be one of 1h, 6h, 24h, 7d"))
		return "", time.Time{}, false
	}
	return name, time.Now().Add(-d), true
}

func (h *Handler) fail(ctx context.Context, w http.ResponseWriter, message string, err error) {
	if h.Log != nil && ctx.Err() == nil {
		h.Log.Error(message, "error", err)
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": message})
}
