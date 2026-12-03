// Package auditlogs implements the audit log HTTP routes.
package auditlogs

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Handler serves audit log routes.
type Handler struct {
	DB    *database.DB
	Auth  *auth.Service
	Audit *audit.Service
	RBAC  *rbac.Service
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	r.With(h.Auth.Authenticate, h.RBAC.RequireAuditor).Get("/api/admin/audit-logs", h.list)
	r.With(h.Auth.Authenticate, h.RBAC.RequireAuditor).Get("/api/admin/audit-logs/stats", h.stats)
	r.With(h.Auth.Authenticate).Get("/api/admin/audit-logs/user/{userId}", h.userLogs)
	r.With(h.Auth.Authenticate).Get("/api/audit-logs/my", h.myLogs)
	r.With(h.Auth.Authenticate, h.RBAC.RequireAuditor).Get("/api/admin/audit-logs/events", h.events)
	r.With(h.Auth.Authenticate, h.RBAC.RequireAuditor).Get("/api/admin/audit-logs/{logId}", h.one)
}

type queryFilters struct {
	UserID    string
	Event     string
	StartDate *time.Time
	EndDate   *time.Time
	Limit     int
	Offset    int
}

// parseFilters applies the same JSON-schema validation as the Fastify routes.
func parseFilters(r *http.Request) (queryFilters, error) {
	f := queryFilters{Limit: 100}
	if v := r.URL.Query().Get("user_id"); v != "" {
		if !uuidRe.MatchString(v) {
			return f, httpx.Validation("querystring/user_id must match format \"uuid\"")
		}
		f.UserID = v
	}
	f.Event = r.URL.Query().Get("event")

	if v := r.URL.Query().Get("start_date"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return f, httpx.Validation("querystring/start_date must match format \"date-time\"")
		}
		f.StartDate = &t
	}
	if v := r.URL.Query().Get("end_date"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return f, httpx.Validation("querystring/end_date must match format \"date-time\"")
		}
		f.EndDate = &t
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return f, httpx.Validation("querystring/limit must be number")
		}
		if n < 1 {
			return f, httpx.Validation("querystring/limit must be >= 1")
		}
		if n > 1000 {
			return f, httpx.Validation("querystring/limit must be <= 1000")
		}
		f.Limit = n
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return f, httpx.Validation("querystring/offset must be number")
		}
		if n < 0 {
			return f, httpx.Validation("querystring/offset must be >= 0")
		}
		f.Offset = n
	}
	return f, nil
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilters(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	logs, err := h.Audit.List(r.Context(), audit.Filters{
		UserID: f.UserID, Event: f.Event, StartDate: f.StartDate, EndDate: f.EndDate,
		Limit: f.Limit, Offset: f.Offset,
	})
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{
			"error":   "Failed to fetch audit logs",
			"details": err.Error(),
		})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"logs": logs,
		"pagination": map[string]any{
			"limit":  f.Limit,
			"offset": f.Offset,
			"total":  len(logs),
		},
	})
}

func (h *Handler) stats(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilters(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	stats, err := h.Audit.Stats(r.Context(), f.UserID, f.StartDate, f.EndDate)
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch audit log stats"})
		return
	}

	var total int64
	_ = h.DB.QueryRow(r.Context(), `SELECT COUNT(*) FROM audit_logs`).Scan(&total)
	var recent int64
	_ = h.DB.QueryRow(r.Context(), `SELECT COUNT(*) FROM audit_logs WHERE timestamp >= NOW() - INTERVAL '24 hours'`).Scan(&recent)

	rows, err := h.DB.Query(r.Context(), `
		SELECT u.email, u.username, COUNT(al.id) as activity_count
		FROM audit_logs al
		JOIN users u ON al.user_id = u.id
		GROUP BY u.id, u.email, u.username
		ORDER BY activity_count DESC
		LIMIT 10`)
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch audit log stats"})
		return
	}
	defer rows.Close()
	topUsers := []map[string]any{}
	for rows.Next() {
		var email, username string
		var count int64
		if err := rows.Scan(&email, &username, &count); err != nil {
			continue
		}
		topUsers = append(topUsers, map[string]any{
			"email":          email,
			"username":       username,
			"activity_count": count,
		})
	}

	httpx.JSON(w, http.StatusOK, map[string]any{
		"event_stats": stats,
		"summary": map[string]any{
			"total_events":  total,
			"recent_events": recent,
			"top_users":     topUsers,
		},
	})
}

func (h *Handler) userLogs(w http.ResponseWriter, r *http.Request) {
	userID := httpx.PathParam(r, "userId")
	if !uuidRe.MatchString(userID) {
		httpx.WriteError(w, httpx.Validation("params/userId must match format \"uuid\""))
		return
	}
	f, err := parseFilters(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var email, username string
	if err := h.DB.QueryRow(r.Context(), `SELECT email, username FROM users WHERE id = $1`, userID).Scan(&email, &username); err != nil {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "User not found"})
		return
	}
	logs, err := h.Audit.List(r.Context(), audit.Filters{
		UserID: userID, Event: f.Event, StartDate: f.StartDate, EndDate: f.EndDate,
		Limit: f.Limit, Offset: f.Offset,
	})
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch user audit logs"})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{"id": userID, "email": email, "username": username},
		"logs": logs,
		"pagination": map[string]any{
			"limit":  f.Limit,
			"offset": f.Offset,
			"total":  len(logs),
		},
	})
}

func (h *Handler) myLogs(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilters(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	u := auth.UserFrom(r.Context())
	logs, err := h.Audit.List(r.Context(), audit.Filters{
		UserID: u.ID, Event: f.Event, StartDate: f.StartDate, EndDate: f.EndDate,
		Limit: f.Limit, Offset: f.Offset,
	})
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch your audit logs"})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"logs": logs,
		"pagination": map[string]any{
			"limit":  f.Limit,
			"offset": f.Offset,
			"total":  len(logs),
		},
	})
}

func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Query(r.Context(), `
		SELECT DISTINCT event, COUNT(*) as count FROM audit_logs GROUP BY event ORDER BY count DESC`)
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch audit event types"})
		return
	}
	defer rows.Close()
	events := []map[string]any{}
	for rows.Next() {
		var event string
		var count int64
		if err := rows.Scan(&event, &count); err != nil {
			continue
		}
		events = append(events, map[string]any{
			"event":       event,
			"count":       count,
			"description": eventDescription(event),
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"events": events})
}

func (h *Handler) one(w http.ResponseWriter, r *http.Request) {
	logID := httpx.PathParam(r, "logId")
	if !uuidRe.MatchString(logID) {
		httpx.WriteError(w, httpx.Validation("params/logId must match format \"uuid\""))
		return
	}
	var (
		id, event, userID string
		ts, createdAt     time.Time
		details           []byte
		userEmail         string
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT al.id, al.event, al.user_id, al.timestamp, al.details, al.created_at, u.email
		FROM audit_logs al JOIN users u ON al.user_id = u.id
		WHERE al.id = $1`, logID).
		Scan(&id, &event, &userID, &ts, &details, &createdAt, &userEmail)
	if err != nil {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Audit log not found"})
		return
	}
	var detailMap map[string]any
	if len(details) > 0 {
		_ = jsonUnmarshal(details, &detailMap)
	}
	if detailMap == nil {
		detailMap = map[string]any{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"audit_log": map[string]any{
			"id":         id,
			"event":      event,
			"user_id":    userID,
			"user_email": userEmail,
			"timestamp":  httpx.ISOString(ts),
			"details":    detailMap,
			"created_at": httpx.ISOString(createdAt),
		},
	})
}

func eventDescription(event string) string {
	descriptions := map[string]string{
		"server_registration_submitted":     "MCP server registration submitted for review",
		"server_registration_updated":       "MCP server registration updated",
		"server_registration_approved":      "MCP server registration approved",
		"server_registration_rejected":      "MCP server registration rejected",
		"profile_created":                   "User profile created",
		"profile_updated":                   "User profile updated",
		"profile_deleted":                   "User profile deleted",
		"profile_template_created":          "Profile template created",
		"server_installed_into_profile":     "MCP server installed into profile",
		"profile_server_enabled":            "Profile server enabled",
		"profile_server_disabled":           "Profile server disabled",
		"auth_client_registered":            "OAuth client registered",
		"auth_client_updated":               "OAuth client updated",
		"auth_client_deleted":               "OAuth client deleted",
		"auth_client_authorization_revoked": "OAuth client authorization revoked",
		"api_key_created":                   "API key created",
		"api_key_deleted":                   "API key deleted",
		"tool_call_executed":                "MCP tool call executed",
	}
	if d, ok := descriptions[event]; ok {
		return d
	}
	return "Unknown event: " + event
}

func jsonUnmarshal(b []byte, v any) error {
	return json.Unmarshal(b, v)
}
