// Package grants implements the portal side of AAP Grants (§7): users decide
// which agents may act for them, and link chat identities (§7.7). Every route
// needs a human session; the agent side lives in handlers/agentapi.
package grants

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"mcp-relay/api/internal/agentevents"
	core "mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
)

// SweepInterval is how often expired grants are ended and reported.
const SweepInterval = 15 * time.Second

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Handler serves the grant and link routes.
type Handler struct {
	DB    *database.DB
	Auth  *auth.Service
	RBAC  *rbac.Service
	Audit *audit.Service
	Log   *slog.Logger

	stop     context.CancelFunc
	stopOnce sync.Once
	done     chan struct{}
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	human := h.humanSession
	r.With(human).Get("/api/grants", h.list)
	r.With(human).Get("/api/grants/agents", h.grantable)
	r.With(human).Post("/api/grants", h.create)
	r.With(human).Delete("/api/grants/{id}", h.revoke)
	r.With(human).Get("/api/agents/{id}/grants", h.ofAgent)
	r.With(human).Post("/api/links/code", h.linkCode)
	r.With(human).Get("/api/links", h.listLinks)
	r.With(human).Delete("/api/links/{id}", h.unlink)
}

// Start ends expired grants in the background until Stop or ctx ends.
func (h *Handler) Start(ctx context.Context) {
	ctx, h.stop = context.WithCancel(ctx)
	h.done = make(chan struct{})
	go func() {
		defer close(h.done)
		ticker := time.NewTicker(SweepInterval)
		defer ticker.Stop()
		for {
			if err := Expire(ctx, h.DB, h.Log); err != nil && ctx.Err() == nil && h.Log != nil {
				h.Log.Warn("failed to end expired grants", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// Stop ends the background sweep.
func (h *Handler) Stop() {
	h.stopOnce.Do(func() {
		if h.stop != nil {
			h.stop()
			<-h.done
		}
	})
}

// ---------------------------------------------------------------------------
// Ending grants
// ---------------------------------------------------------------------------

// Ended is a grant that just stopped being usable.
type Ended struct {
	ID, AgentID, UserID, Reason string
}

// end marks the live grants matching where as ended and tells their agents
// (AAP §7.4). where refers to the grants table as g; $1 is the reason.
func end(ctx context.Context, db *database.DB, log *slog.Logger, reason, set, where string, args ...any) ([]Ended, error) {
	rows, err := db.Query(ctx, `
		UPDATE grants g SET revoked_at = `+set+`, ended_reason = $1
		 WHERE g.revoked_at IS NULL AND `+where+`
		 RETURNING g.id::text, g.agent_id::text, g.user_id::text`, append([]any{reason}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Ended{}
	for rows.Next() {
		e := Ended{Reason: reason}
		if err := rows.Scan(&e.ID, &e.AgentID, &e.UserID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for _, e := range out {
		emit(ctx, db, log, e.AgentID, e.UserID, agentevents.GrantRevoked,
			map[string]any{"id": e.ID, "grant_id": e.ID, "reason": e.Reason})
	}
	return out, nil
}

// EndOfAgent ends every live grant of an agent.
func EndOfAgent(ctx context.Context, db *database.DB, log *slog.Logger, agentID, reason string) error {
	_, err := end(context.WithoutCancel(ctx), db, log, reason, "now()", `g.agent_id = $2`, agentID)
	return err
}

// Expire ends the grants whose end date passed.
func Expire(ctx context.Context, db *database.DB, log *slog.Logger) error {
	_, err := end(ctx, db, log, core.GrantEndExpired, "g.expires_at", `g.expires_at <= now()`)
	return err
}

func emit(ctx context.Context, db *database.DB, log *slog.Logger, agentID, userID, eventType string, data map[string]any) {
	if err := agentevents.Emit(context.WithoutCancel(ctx), db, agentID, userID, eventType, data); err != nil && log != nil {
		log.Warn("failed to emit grant event", "agent_id", agentID, "type", eventType, "error", err)
	}
}

// ---------------------------------------------------------------------------
// HTTP plumbing
// ---------------------------------------------------------------------------

func (h *Handler) humanSession(next http.Handler) http.Handler {
	authenticated := h.Auth.Authenticate(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, _, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
		if strings.EqualFold(scheme, "Bearer") {
			reply(w, http.StatusForbidden, "requires_human_session")
			return
		}
		authenticated.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, status int, code string) {
	httpx.JSON(w, status, map[string]any{"error": code})
}

func (h *Handler) fail(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	reply(w, http.StatusInternalServerError, message)
}

func (h *Handler) isManager(r *http.Request) bool {
	return h.RBAC.HasCapability(r.Context(), auth.UserFrom(r.Context()).ID, rbac.ManageRegistry)
}

func (h *Handler) log(r *http.Request, event string, details map[string]any) {
	if h.Audit == nil {
		return
	}
	if err := h.Audit.Log(context.WithoutCancel(r.Context()), event, auth.UserFrom(r.Context()).ID, details); err != nil && h.Log != nil {
		h.Log.Error("failed to write audit event", "event", event, "error", err)
	}
}

// ---------------------------------------------------------------------------
// Grants
// ---------------------------------------------------------------------------

type grantView struct {
	ID           string   `json:"id"`
	AgentID      string   `json:"agent_id"`
	AgentName    string   `json:"agent_name"`
	AgentPurpose *string  `json:"agent_purpose"`
	AgentStatus  string   `json:"agent_status"`
	UserID       string   `json:"user_id"`
	UserEmail    string   `json:"user_email"`
	ProfileID    string   `json:"profile_id"`
	ProfileName  string   `json:"profile_name"`
	MaxRisk      string   `json:"max_risk"`
	AllowedTools []string `json:"allowed_tools"`
	ExpiresAt    *string  `json:"expires_at"`
	CreatedAt    string   `json:"created_at"`
	LastUsedAt   *string  `json:"last_used_at"`
	RevokedAt    *string  `json:"revoked_at"`
	EndedReason  *string  `json:"ended_reason"`
}

const viewQuery = `
	SELECT g.id::text, a.id::text, a.name, a.purpose, a.status, u.id::text, u.email, p.id::text, p.name,
	       g.max_risk, g.allowed_tools, g.expires_at, g.created_at, g.last_used_at, g.revoked_at, g.ended_reason
	  FROM grants g
	  JOIN agents a ON a.id = g.agent_id
	  JOIN users u ON u.id = g.user_id
	  JOIN profiles p ON p.id = g.profile_id`

func optionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return httpx.Ptr(httpx.ISOString(*t))
}

func (h *Handler) views(ctx context.Context, where string, args ...any) ([]*grantView, error) {
	if err := Expire(ctx, h.DB, h.Log); err != nil {
		return nil, err
	}
	rows, err := h.DB.Query(ctx, viewQuery+" "+where+" ORDER BY g.created_at DESC LIMIT 500", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*grantView{}
	for rows.Next() {
		var (
			v                      grantView
			tools                  []byte
			created                time.Time
			expires, used, revoked *time.Time
		)
		if err := rows.Scan(&v.ID, &v.AgentID, &v.AgentName, &v.AgentPurpose, &v.AgentStatus, &v.UserID, &v.UserEmail,
			&v.ProfileID, &v.ProfileName, &v.MaxRisk, &tools, &expires, &created, &used, &revoked, &v.EndedReason); err != nil {
			return nil, err
		}
		v.AllowedTools = []string{}
		if err := json.Unmarshal(tools, &v.AllowedTools); err != nil {
			return nil, err
		}
		v.CreatedAt = httpx.ISOString(created)
		v.ExpiresAt, v.LastUsedAt, v.RevokedAt = optionalTime(expires), optionalTime(used), optionalTime(revoked)
		out = append(out, &v)
	}
	return out, rows.Err()
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	grants, err := h.views(r.Context(), `WHERE g.user_id = $1`, auth.UserFrom(r.Context()).ID)
	if err != nil {
		h.fail(w, "Failed to fetch grants", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"grants": grants})
}

func (h *Handler) ofAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var agent *core.Agent
	if uuidRe.MatchString(id) {
		var err error
		if agent, err = core.Load(r.Context(), h.DB, id); err != nil {
			h.fail(w, "Failed to fetch grants", err)
			return
		}
	}
	if agent == nil || (agent.OwnerID != auth.UserFrom(r.Context()).ID && !h.isManager(r)) {
		reply(w, http.StatusNotFound, "agent_not_found")
		return
	}
	grants, err := h.views(r.Context(), `WHERE g.agent_id = $1`, agent.ID)
	if err != nil {
		h.fail(w, "Failed to fetch grants", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"grants": grants})
}

type ref struct {
	ID    string `json:"id"`
	Email string `json:"email,omitempty"`
	Name  string `json:"name,omitempty"`
}

type grantableView struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Purpose      *string  `json:"purpose"`
	Description  *string  `json:"description"`
	Owner        ref      `json:"owner"`
	Profile      ref      `json:"profile"`
	Status       string   `json:"status"`
	MaxRisk      string   `json:"max_risk"`
	AllowedTools []string `json:"allowed_tools"`
}

// grantable lists what a user may grant: what each agent does and the scopes it
// can ask for (AAP §7.1).
func (h *Handler) grantable(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Query(r.Context(), `
		SELECT a.id::text, a.name, a.purpose, a.description, u.id::text, u.email, COALESCE(p.id::text, ''), COALESCE(p.name, ''),
		       a.status, a.max_risk, a.allowed_tools
		  FROM agents a JOIN users u ON u.id = a.owner_id LEFT JOIN profiles p ON p.id = a.profile_id
		 WHERE a.audience = 'users' AND a.status = 'active'
		 ORDER BY a.name LIMIT 500`)
	if err != nil {
		h.fail(w, "Failed to fetch agents", err)
		return
	}
	defer rows.Close()
	out := []grantableView{}
	for rows.Next() {
		var (
			v     grantableView
			tools []byte
		)
		if err := rows.Scan(&v.ID, &v.Name, &v.Purpose, &v.Description, &v.Owner.ID, &v.Owner.Email,
			&v.Profile.ID, &v.Profile.Name, &v.Status, &v.MaxRisk, &tools); err != nil {
			h.fail(w, "Failed to fetch agents", err)
			return
		}
		v.AllowedTools = []string{}
		if err := json.Unmarshal(tools, &v.AllowedTools); err != nil {
			h.fail(w, "Failed to fetch agents", err)
			return
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		h.fail(w, "Failed to fetch agents", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"agents": out})
}

type input struct {
	AgentID      string   `json:"agent_id"`
	ProfileID    string   `json:"profile_id"`
	MaxRisk      string   `json:"max_risk"`
	AllowedTools []string `json:"allowed_tools"`
	ExpiresAt    *string  `json:"expires_at"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var in input
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !uuidRe.MatchString(in.AgentID) || !uuidRe.MatchString(in.ProfileID) {
		httpx.WriteError(w, httpx.Validation(`body/agent_id and body/profile_id must match format "uuid"`))
		return
	}
	if in.MaxRisk != "" && !core.ValidMaxRisk(in.MaxRisk) {
		httpx.WriteError(w, httpx.Validation("body/max_risk must be one of read, write, destructive"))
		return
	}
	if len(in.AllowedTools) > 500 {
		httpx.WriteError(w, httpx.Validation("body/allowed_tools must NOT have more than 500 items"))
		return
	}
	for _, tool := range in.AllowedTools {
		if strings.TrimSpace(tool) == "" || len(tool) > 300 {
			httpx.WriteError(w, httpx.Validation("body/allowed_tools must contain tool names"))
			return
		}
	}
	var expires *time.Time
	if in.ExpiresAt != nil && *in.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, *in.ExpiresAt)
		if err != nil || !t.After(time.Now()) {
			httpx.WriteError(w, httpx.Validation("body/expires_at must be a future date-time"))
			return
		}
		expires = &t
	}
	ctx := r.Context()
	user := auth.UserFrom(ctx)
	agent, err := core.Load(ctx, h.DB, in.AgentID)
	if err != nil {
		h.fail(w, "Failed to create grant", err)
		return
	}
	if agent == nil || agent.Audience != core.AudienceUsers || agent.Status != core.StatusActive {
		reply(w, http.StatusNotFound, "agent_not_grantable")
		return
	}
	var owned bool
	if err := h.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM profiles WHERE id = $1 AND user_id = $2)`,
		in.ProfileID, user.ID).Scan(&owned); err != nil {
		h.fail(w, "Failed to create grant", err)
		return
	}
	if !owned {
		reply(w, http.StatusNotFound, "profile_not_owned")
		return
	}
	if in.MaxRisk == "" {
		in.MaxRisk = agent.MaxRisk
	}
	if core.RiskAbove(in.MaxRisk, agent.MaxRisk) {
		reply(w, http.StatusBadRequest, "risk_above_agent_max")
		return
	}
	if len(agent.AllowedTools) > 0 {
		for _, tool := range in.AllowedTools {
			if !slices.Contains(agent.AllowedTools, tool) {
				reply(w, http.StatusBadRequest, "tool_not_allowed")
				return
			}
		}
	}
	if in.AllowedTools == nil {
		in.AllowedTools = []string{}
	}
	tools, _ := json.Marshal(in.AllowedTools)

	// An expired grant still holds the (agent, user) slot until it is ended.
	if err := Expire(ctx, h.DB, h.Log); err != nil {
		h.fail(w, "Failed to create grant", err)
		return
	}
	var id string
	err = h.DB.Transaction(ctx, func(tx pgx.Tx) error {
		// Re-checked under lock: a concurrent revoke or audience change wins.
		var ok bool
		if err := tx.QueryRow(ctx,
			`SELECT audience = 'users' AND status = 'active' FROM agents WHERE id = $1 FOR SHARE`, agent.ID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return errNotGrantable
		}
		return tx.QueryRow(ctx, `
			INSERT INTO grants (agent_id, user_id, profile_id, max_risk, allowed_tools, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`,
			agent.ID, user.ID, in.ProfileID, in.MaxRisk, string(tools), expires).Scan(&id)
	})
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, errNotGrantable):
		reply(w, http.StatusNotFound, "agent_not_grantable")
		return
	case errors.As(err, &pg) && pg.Code == "23505":
		reply(w, http.StatusConflict, "grant_exists")
		return
	case err != nil:
		h.fail(w, "Failed to create grant", err)
		return
	}
	h.log(r, audit.EventGrantCreated, map[string]any{
		"grant_id": id, "agent_id": agent.ID, "agent_name": agent.Name, "profile_id": in.ProfileID,
		"max_risk": in.MaxRisk, "allowed_tools": in.AllowedTools, "expires_at": optionalTime(expires),
	})
	emit(ctx, h.DB, h.Log, agent.ID, user.ID, agentevents.GrantCreated, map[string]any{
		"id": id, "grant_id": id, "max_risk": in.MaxRisk, "allowed_tools": in.AllowedTools, "expires_at": optionalTime(expires),
	})
	views, err := h.views(ctx, `WHERE g.id = $1`, id)
	if err != nil || len(views) != 1 {
		h.fail(w, "Failed to fetch grant", err)
		return
	}
	httpx.JSON(w, http.StatusCreated, views[0])
}

var errNotGrantable = errors.New("agent is not grantable")

// revoke ends a grant: its user, or a registry manager.
func (h *Handler) revoke(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		reply(w, http.StatusNotFound, "grant_not_found")
		return
	}
	ended, err := end(context.WithoutCancel(r.Context()), h.DB, h.Log, core.GrantEndRevoked, "now()",
		`g.id = $2 AND (g.user_id = $3 OR $4)`, id, auth.UserFrom(r.Context()).ID, h.isManager(r))
	if err != nil {
		h.fail(w, "Failed to revoke grant", err)
		return
	}
	if len(ended) == 0 {
		reply(w, http.StatusNotFound, "grant_not_found")
		return
	}
	h.log(r, audit.EventGrantRevoked, map[string]any{
		"grant_id": id, "agent_id": ended[0].AgentID, "grant_user_id": ended[0].UserID,
	})
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

// ---------------------------------------------------------------------------
// Chat identity links
// ---------------------------------------------------------------------------

func (h *Handler) linkCode(w http.ResponseWriter, r *http.Request) {
	code, expires, err := core.CreateLinkCode(r.Context(), h.DB, auth.UserFrom(r.Context()).ID)
	if err != nil {
		h.fail(w, "Failed to create link code", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"code": code, "expires_at": httpx.ISOString(expires)})
}

type linkView struct {
	ID         string `json:"id"`
	UserID     string `json:"user_id"`
	System     string `json:"system"`
	ExternalID string `json:"external_id"`
	AgentID    string `json:"agent_id"`
	AgentName  string `json:"agent_name"`
	CreatedAt  string `json:"created_at"`
}

func (h *Handler) listLinks(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Query(r.Context(), `
		SELECT l.id::text, l.user_id::text, l.system, l.external_id, l.linked_by_agent_id::text,
		       COALESCE(a.name, ''), l.created_at
		  FROM user_links l LEFT JOIN agents a ON a.id = l.linked_by_agent_id
		 WHERE l.user_id = $1 ORDER BY l.created_at DESC`, auth.UserFrom(r.Context()).ID)
	if err != nil {
		h.fail(w, "Failed to fetch links", err)
		return
	}
	defer rows.Close()
	out := []linkView{}
	for rows.Next() {
		var (
			v       linkView
			created time.Time
		)
		if err := rows.Scan(&v.ID, &v.UserID, &v.System, &v.ExternalID, &v.AgentID, &v.AgentName, &created); err != nil {
			h.fail(w, "Failed to fetch links", err)
			return
		}
		v.CreatedAt = httpx.ISOString(created)
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		h.fail(w, "Failed to fetch links", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"links": out})
}

func (h *Handler) unlink(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		reply(w, http.StatusNotFound, "link_not_found")
		return
	}
	var system, external string
	err := h.DB.QueryRow(r.Context(), `
		DELETE FROM user_links WHERE id = $1 AND user_id = $2 RETURNING system, external_id`,
		id, auth.UserFrom(r.Context()).ID).Scan(&system, &external)
	if database.IsNoRows(err) {
		reply(w, http.StatusNotFound, "link_not_found")
		return
	}
	if err != nil {
		h.fail(w, "Failed to unlink", err)
		return
	}
	h.log(r, audit.EventChatIdentityUnlinked, map[string]any{"link_id": id, "system": system, "external_id": external})
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}
