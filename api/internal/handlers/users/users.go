// Package users implements /api/users routes.
package users

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
)

// Handler serves user routes.
type Handler struct {
	DB   *database.DB
	Auth *auth.Service
	RBAC *rbac.Service
}

// Register mounts /api/users.
func (h *Handler) Register(r chi.Router) {
	r.Route("/api/users", func(r chi.Router) {
		r.With(h.Auth.Authenticate).Get("/me", h.me)
		r.With(h.Auth.Authenticate, h.RBAC.RequireUserProfileManager).Get("/", h.list)
		r.With(h.Auth.Authenticate, h.RBAC.RequireUserProfileManager).Get("/{userId}", h.get)
	})
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil || u.ID == "" {
		httpx.JSON(w, http.StatusOK, u)
		return
	}
	var (
		id, email, username string
		metaRaw             []byte
		created, modified   time.Time
	)
	err := h.DB.QueryRow(r.Context(),
		`SELECT id, email, username, meta, created_at, modified_at FROM users WHERE id = $1`, u.ID).
		Scan(&id, &email, &username, &metaRaw, &created, &modified)
	if err != nil {
		httpx.JSON(w, http.StatusOK, u)
		return
	}
	var meta map[string]any
	_ = json.Unmarshal(metaRaw, &meta)
	name := ""
	if v, ok := meta["name"].(string); ok {
		name = v
	}
	picture := ""
	if v, ok := meta["picture"].(string); ok {
		picture = v
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"id":         id,
		"email":      email,
		"username":   username,
		"name":       name,
		"picture":    picture,
		"created_at": httpx.ISOString(created),
		"updated_at": httpx.ISOString(modified),
	})
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Query(r.Context(), `
		SELECT
			u.id, u.email, u.username, u.meta, u.created_at, u.modified_at,
			COALESCE(p.profile_count, 0) as profile_count,
			COALESCE(ps.total_server_installations, 0) as total_server_installations,
			COALESCE(r.role_count, 0) as role_count
		FROM users u
		LEFT JOIN (
			SELECT user_id, COUNT(*) as profile_count FROM profiles GROUP BY user_id
		) p ON u.id = p.user_id
		LEFT JOIN (
			SELECT profiles.user_id, COUNT(profile_servers.id) as total_server_installations
			FROM profiles
			LEFT JOIN profile_servers ON profiles.id = profile_servers.profile_id
			GROUP BY profiles.user_id
		) ps ON u.id = ps.user_id
		LEFT JOIN (
			SELECT user_id, COUNT(*) as role_count FROM user_roles WHERE is_active = true GROUP BY user_id
		) r ON u.id = r.user_id
		ORDER BY u.created_at DESC`)
	if err != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
		return
	}
	defer rows.Close()

	users := []map[string]any{}
	for rows.Next() {
		var (
			id, email, username string
			metaRaw             []byte
			created, modified   time.Time
			profileCount        int64
			totalServers        int64
			roleCount           int64
		)
		if err := rows.Scan(&id, &email, &username, &metaRaw, &created, &modified, &profileCount, &totalServers, &roleCount); err != nil {
			httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
			return
		}
		var meta map[string]any
		_ = json.Unmarshal(metaRaw, &meta)
		name := ""
		if v, ok := meta["name"].(string); ok {
			name = v
		}
		picture := ""
		if v, ok := meta["picture"].(string); ok {
			picture = v
		}
		users = append(users, map[string]any{
			"id":                         id,
			"email":                      email,
			"username":                   username,
			"name":                       name,
			"picture":                    picture,
			"created_at":                 httpx.ISOString(created),
			"updated_at":                 httpx.ISOString(modified),
			"profile_count":              profileCount,
			"total_server_installations": totalServers,
			"role_count":                 roleCount,
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"users": users})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	userID := httpx.PathParam(r, "userId")
	var (
		id, email, username string
		metaRaw             []byte
		created, modified   time.Time
	)
	err := h.DB.QueryRow(r.Context(),
		`SELECT id, email, username, meta, created_at, modified_at FROM users WHERE id = $1`, userID).
		Scan(&id, &email, &username, &metaRaw, &created, &modified)
	if err != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "User not found"))
		return
	}
	var meta map[string]any
	_ = json.Unmarshal(metaRaw, &meta)

	name := ""
	if v, ok := meta["name"].(string); ok {
		name = v
	}
	picture := ""
	if v, ok := meta["picture"].(string); ok {
		picture = v
	}

	profRows, err := h.DB.Query(r.Context(), `
		SELECT
			p.id, p.name, p.description, p.is_public, p.created_at, p.modified_at,
			COUNT(ps.id) as server_count,
			COUNT(CASE WHEN ps.status = 'active' THEN 1 END) as enabled_server_count
		FROM profiles p
		LEFT JOIN profile_servers ps ON p.id = ps.profile_id
		WHERE p.user_id = $1
		GROUP BY p.id, p.name, p.description, p.is_public, p.created_at, p.modified_at
		ORDER BY p.created_at DESC`, userID)
	if err != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
		return
	}
	defer profRows.Close()

	type prof struct {
		id, name       string
		description    *string
		isPublic       bool
		created        time.Time
		modified       time.Time
		serverCount    int64
		enabledServers int64
	}
	profs := []prof{}
	for profRows.Next() {
		var p prof
		if err := profRows.Scan(&p.id, &p.name, &p.description, &p.isPublic, &p.created, &p.modified, &p.serverCount, &p.enabledServers); err != nil {
			httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
			return
		}
		profs = append(profs, p)
	}

	profiles := []map[string]any{}
	for _, p := range profs {
		srvRows, err := h.DB.Query(r.Context(), `
			SELECT ps.id, ps.name, ms.name as server_name, ps.status, ps.created_at
			FROM profile_servers ps
			JOIN mcp_servers ms ON ps.server_id = ms.id
			WHERE ps.profile_id = $1
			ORDER BY ps.created_at DESC`, p.id)
		if err != nil {
			httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
			return
		}
		servers := []map[string]any{}
		for srvRows.Next() {
			var (
				sid, sname, serverName, status string
				screated                       time.Time
			)
			if err := srvRows.Scan(&sid, &sname, &serverName, &status, &screated); err != nil {
				srvRows.Close()
				httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "Internal Server Error"))
				return
			}
			servers = append(servers, map[string]any{
				"id":          sid,
				"name":        sname,
				"server_name": serverName,
				"status":      status,
				"created_at":  httpx.ISOString(screated),
			})
		}
		srvRows.Close()
		description := ""
		if p.description != nil {
			description = *p.description
		}
		profiles = append(profiles, map[string]any{
			"id":                   p.id,
			"name":                 p.name,
			"description":          description,
			"is_public":            p.isPublic,
			"created_at":           httpx.ISOString(p.created),
			"modified_at":          httpx.ISOString(p.modified),
			"server_count":         p.serverCount,
			"enabled_server_count": p.enabledServers,
			"servers":              servers,
		})
	}

	httpx.JSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id":         id,
			"email":      email,
			"username":   username,
			"name":       name,
			"picture":    picture,
			"created_at": httpx.ISOString(created),
			"updated_at": httpx.ISOString(modified),
			"profiles":   profiles,
		},
	})
}
