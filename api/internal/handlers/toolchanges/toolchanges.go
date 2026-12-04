// Package toolchanges exposes the tool pin review queue: every upstream tool is
// pinned by a hash of its name, description and input schema, and a server that
// serves a different definition is listed here until an admin approves it.
package toolchanges

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/toolpins"
)

// Handler serves /api/tool-changes*.
type Handler struct {
	DB    *database.DB
	Auth  *auth.Service
	RBAC  *rbac.Service
	Audit *audit.Service
	Log   *slog.Logger
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	authed := h.Auth.Authenticate
	r.With(authed).Get("/api/tool-changes", h.list)
	r.With(authed, h.RBAC.RequireRegistryManager).Post("/api/tool-changes/{id}/approve", h.approve)
	r.With(authed, h.RBAC.RequireRegistryManager).Post("/api/tool-changes/{id}/reject", h.reject)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	if auth.UserFrom(r.Context()) == nil {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}
	state := httpx.Query(r, "state", toolpins.StateChanged)
	limit, err := httpx.QueryInt(r, "limit", 200)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rows, err := toolpins.List(r.Context(), h.DB, state, limit)
	if err != nil {
		h.fail(w, "Failed to list tool changes", err)
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"id": row.ID, "server_id": row.ServerID, "server_name": row.ServerName,
			"tool_name": row.ToolName, "state": row.State,
			"hash": row.Hash, "approved_hash": row.ApprovedHash,
			"previous": row.Previous, "current": row.Snapshot,
			"approved_by": row.ApprovedBy, "approved_at": httpx.Time(row.ApprovedAt),
			"first_seen_at": httpx.ISOString(row.FirstSeenAt), "changed_at": httpx.Time(row.ChangedAt),
			"rejected_by": row.RejectedBy, "rejected_at": httpx.Time(row.RejectedAt),
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"changes": out})
}

func (h *Handler) approve(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFrom(r.Context())
	if user == nil {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}
	id := httpx.PathParam(r, "id")
	pin, err := toolpins.Approve(r.Context(), h.DB, id, user.ID)
	if errors.Is(err, toolpins.ErrNotChanged) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "No pending change with that id"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to approve tool change", err)
		return
	}
	h.logAudit(r, audit.EventToolReapproved, user.ID, map[string]any{
		"pin_id": pin.ID, "server_id": pin.ServerID, "tool": pin.ToolName, "hash": pin.Hash,
	})
	httpx.JSON(w, http.StatusOK, map[string]any{"id": pin.ID, "tool_name": pin.ToolName,
		"server_id": pin.ServerID, "state": pin.State})
}

func (h *Handler) reject(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFrom(r.Context())
	if user == nil {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}
	id := httpx.PathParam(r, "id")
	pin, err := toolpins.Reject(r.Context(), h.DB, id, user.ID)
	if errors.Is(err, toolpins.ErrNotChanged) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "No pending change with that id"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to reject tool change", err)
		return
	}
	h.logAudit(r, audit.EventToolChangeRejected, user.ID, map[string]any{
		"pin_id": pin.ID, "server_id": pin.ServerID, "tool": pin.ToolName, "hash": pin.Hash,
	})
	httpx.JSON(w, http.StatusOK, map[string]any{"id": pin.ID, "tool_name": pin.ToolName,
		"server_id": pin.ServerID, "state": pin.State})
}

func (h *Handler) logAudit(r *http.Request, event, userID string, details map[string]any) {
	if h.Audit == nil {
		return
	}
	h.Audit.MustLog(r.Context(), event, userID, details)
}

func (h *Handler) fail(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": message})
}
