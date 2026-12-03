// Package rbac implements /api/rbac routes.
package rbacapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
)

// Handler serves RBAC routes.
type Handler struct {
	Auth *auth.Service
	RBAC *rbac.Service
}

// Register mounts /api/rbac.
func (h *Handler) Register(r chi.Router) {
	r.Route("/api/rbac", func(r chi.Router) {
		r.With(h.Auth.Authenticate).Get("/me", h.me)
		r.With(h.Auth.Authenticate, h.RBAC.RequireAnyAdmin).Get("/roles", h.roles)
		r.With(h.Auth.Authenticate, h.RBAC.RequireRoleManager).Post("/assign-role", h.assign)
		r.With(h.Auth.Authenticate, h.RBAC.RequireRoleManager).Post("/revoke-role", h.revoke)
		r.With(h.Auth.Authenticate, h.RBAC.RequireRoleManager).Get("/users/{user_id}/roles", h.userRoles)
		r.With(h.Auth.Authenticate, h.RBAC.RequireRoleManager).Post("/bulk-assign-roles", h.bulkAssign)
	})
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Authentication required"})
		return
	}
	caps := h.RBAC.UserCapabilities(r.Context(), u.ID)
	roles := h.RBAC.UserRoles(r.Context(), u.ID)
	httpx.JSON(w, http.StatusOK, map[string]any{
		"user_id":      u.ID,
		"capabilities": caps,
		"roles":        roles,
		"timestamp":    httpx.NowISO(),
	})
}

func (h *Handler) roles(w http.ResponseWriter, r *http.Request) {
	roles, err := h.RBAC.AllRoles(r.Context())
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch roles"})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"roles": roles})
}

type roleBody struct {
	UserID string `json:"user_id"`
	RoleID string `json:"role_id"`
}

func (h *Handler) assign(w http.ResponseWriter, r *http.Request) {
	var body roleBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if body.UserID == "" || body.RoleID == "" {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "user_id and role_id are required"})
		return
	}
	actor := auth.UserFrom(r.Context())
	if err := h.RBAC.AssignRole(r.Context(), actor.ID, body.UserID, body.RoleID); err != nil {
		status := http.StatusInternalServerError
		switch err {
		case rbac.ErrInsufficientPrivileges:
			status = http.StatusForbidden
		case rbac.ErrAlreadyHasRole:
			status = http.StatusConflict
		}
		httpx.JSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true, "message": "Role assigned successfully"})
}

func (h *Handler) revoke(w http.ResponseWriter, r *http.Request) {
	var body roleBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if body.UserID == "" || body.RoleID == "" {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "user_id and role_id are required"})
		return
	}
	actor := auth.UserFrom(r.Context())
	if err := h.RBAC.RevokeRole(r.Context(), actor.ID, body.UserID, body.RoleID); err != nil {
		status := http.StatusInternalServerError
		switch err {
		case rbac.ErrInsufficientPrivileges:
			status = http.StatusForbidden
		case rbac.ErrRoleNotActive:
			status = http.StatusNotFound
		}
		httpx.JSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true, "message": "Role revoked successfully"})
}

func (h *Handler) userRoles(w http.ResponseWriter, r *http.Request) {
	userID := httpx.PathParam(r, "user_id")
	roles := h.RBAC.UserRoles(r.Context(), userID)
	caps := h.RBAC.UserCapabilities(r.Context(), userID)
	httpx.JSON(w, http.StatusOK, map[string]any{
		"user_id":      userID,
		"roles":        roles,
		"capabilities": caps,
	})
}

type assignment struct {
	UserID string `json:"user_id"`
	RoleID string `json:"role_id"`
}

func (h *Handler) bulkAssign(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Assignments []assignment `json:"assignments"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(body.Assignments) == 0 {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "assignments array is required"})
		return
	}
	actor := auth.UserFrom(r.Context())
	results := []map[string]any{}
	errs := []map[string]any{}
	for _, a := range body.Assignments {
		if err := h.RBAC.AssignRole(r.Context(), actor.ID, a.UserID, a.RoleID); err != nil {
			errs = append(errs, map[string]any{
				"user_id": a.UserID,
				"role_id": a.RoleID,
				"success": false,
				"error":   err.Error(),
			})
		} else {
			results = append(results, map[string]any{
				"user_id": a.UserID,
				"role_id": a.RoleID,
				"success": true,
			})
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"success":                len(errs) == 0,
		"successful_assignments": len(results),
		"failed_assignments":     len(errs),
		"results":                results,
		"errors":                 errs,
	})
}
