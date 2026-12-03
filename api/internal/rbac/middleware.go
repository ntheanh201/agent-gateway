package rbac

import (
	"net/http"

	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/httpx"
)

// Middleware builds a capability-checking middleware.
func (s *Service) Middleware(caps []string, requireAll bool, errorMessage string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u := auth.UserFrom(r.Context())
			if u == nil || u.ID == "" {
				httpx.JSON(w, http.StatusUnauthorized, map[string]any{
					"error": "Authentication required",
					"code":  "UNAUTHORIZED",
				})
				return
			}

			hasAccess := false
			if requireAll {
				hasAccess = true
				for _, c := range caps {
					if !s.HasCapability(r.Context(), u.ID, c) {
						hasAccess = false
						break
					}
				}
			} else {
				hasAccess = s.HasAnyCapability(r.Context(), u.ID, caps)
			}

			if !hasAccess {
				s.LogUnauthorizedAccess(r.Context(), u.ID, caps, httpx.ClientIP(r))
				httpx.JSON(w, http.StatusForbidden, map[string]any{
					"error":                 errorMessage,
					"code":                  "FORBIDDEN",
					"required_capabilities": caps,
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireRegistryManager requires manage-registry.
func (s *Service) RequireRegistryManager(next http.Handler) http.Handler {
	return s.Middleware([]string{ManageRegistry}, false, "Registry management privileges required")(next)
}

// RequireAuditor requires access-audit.
func (s *Service) RequireAuditor(next http.Handler) http.Handler {
	return s.Middleware([]string{AccessAudit}, false, "Audit access privileges required")(next)
}

// RequireUserProfileManager requires manage-user-profiles.
func (s *Service) RequireUserProfileManager(next http.Handler) http.Handler {
	return s.Middleware([]string{ManageUserProfiles}, false, "User profile management privileges required")(next)
}

// RequireRoleManager requires manage-roles.
func (s *Service) RequireRoleManager(next http.Handler) http.Handler {
	return s.Middleware([]string{ManageRoles}, false, "Role management privileges required")(next)
}

// RequireModelProviderManager requires manage-model-providers.
func (s *Service) RequireModelProviderManager(next http.Handler) http.Handler {
	return s.Middleware([]string{ManageModelProviders}, false, "Model provider management privileges required")(next)
}

// RequireAnyAdmin requires any administrative capability.
func (s *Service) RequireAnyAdmin(next http.Handler) http.Handler {
	return s.Middleware(AllCapabilities, false, "Administrative privileges required")(next)
}
