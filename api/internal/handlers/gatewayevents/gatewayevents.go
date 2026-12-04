// Package gatewayevents implements the Agent Gateway observability read API:
// GET /api/gateway/events and GET /api/gateway/stats.
package gatewayevents

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Handler serves the gateway events read API.
type Handler struct {
	DB   *database.DB
	Auth *auth.Service
	RBAC *rbac.Service
	Log  *slog.Logger
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	r.With(h.Auth.Authenticate).Get("/api/gateway/events", h.events)
	r.With(h.Auth.Authenticate).Get("/api/gateway/stats", h.stats)
}

func (h *Handler) currentUser(w http.ResponseWriter, r *http.Request) *auth.User {
	u := auth.UserFrom(r.Context())
	if u == nil || u.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return nil
	}
	return u
}

type eventRow struct {
	ID            int64
	TS            *time.Time
	ProfileID     *string
	UserID        *string
	Client        *string
	AgentID       *string
	AgentName     *string
	ToolName      string
	ServerID      *string
	Risk          string
	Decision      string
	ProposalID    *string
	LatencyMS     *int
	Findings      []byte
	ArgsPreview   []byte
	ResultPreview *string

	PolicyID, PolicyName, PolicyEffect *string
	PolicyAudit                        []byte
}

func eventJSON(row eventRow) map[string]any {
	var findings []map[string]any
	if len(row.Findings) > 0 {
		if err := json.Unmarshal(row.Findings, &findings); err != nil {
			findings = []map[string]any{}
		}
	}
	var argsPreview any
	if len(row.ArgsPreview) > 0 {
		var v any
		if err := json.Unmarshal(row.ArgsPreview, &v); err == nil {
			argsPreview = v
		}
	}
	var ts string
	if row.TS != nil {
		ts = httpx.ISOString(*row.TS)
	}
	return map[string]any{
		"id":             row.ID,
		"ts":             ts,
		"profile_id":     nullableStr(row.ProfileID),
		"user_id":        nullableStr(row.UserID),
		"client":         nullableStr(row.Client),
		"agent_id":       nullableStr(row.AgentID),
		"agent_name":     nullableStr(row.AgentName),
		"tool_name":      row.ToolName,
		"server_id":      nullableStr(row.ServerID),
		"risk":           row.Risk,
		"decision":       row.Decision,
		"proposal_id":    nullableStr(row.ProposalID),
		"latency_ms":     nullableInt(row.LatencyMS),
		"findings":       findings,
		"args_preview":   argsPreview,
		"result_preview": nullableStr(row.ResultPreview),
		"policy_id":      nullableStr(row.PolicyID),
		"policy_name":    nullableStr(row.PolicyName),
		"policy_effect":  nullableStr(row.PolicyEffect),
		"policy_audit":   policyHits(row.PolicyAudit),
	}
}

// policyHits are the would-be effects of log-only policies, never null.
func policyHits(raw []byte) []any {
	hits := []any{}
	if len(raw) > 0 && json.Unmarshal(raw, &hits) != nil {
		hits = []any{}
	}
	return hits
}

func nullableStr(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullableInt(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

const eventColumns = `e.id, e.ts, e.profile_id, e.user_id, e.client, e.agent_id, a.name AS agent_name,
	e.tool_name, e.server_id, e.risk, e.decision, e.proposal_id, e.latency_ms, e.findings,
	e.args_preview, e.result_preview,
	e.policy_id::text, e.policy_name, e.policy_effect, e.policy_audit`

// events lists gateway events, newest first, with keyset pagination on id.
// Regular users see their own events; users with access-audit see all.
func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	u := h.currentUser(w, r)
	if u == nil {
		return
	}
	q := r.URL.Query()

	profileID := q.Get("profile_id")
	if profileID != "" && !uuidRe.MatchString(profileID) {
		httpx.WriteError(w, httpx.Validation(`querystring/profile_id must match format "uuid"`))
		return
	}
	decision := q.Get("decision")
	switch decision {
	case "", "allowed", "proposal", "blocked", "error", "executed", "rate_limited":
	default:
		httpx.WriteError(w, httpx.Validation(`querystring/decision must be one of allowed, proposal, blocked, error, executed, rate_limited`))
		return
	}
	agentID := q.Get("agent_id")
	if agentID != "" && agentID != "unregistered" && !uuidRe.MatchString(agentID) {
		httpx.WriteError(w, httpx.Validation(`querystring/agent_id must be a uuid or "unregistered"`))
		return
	}
	limit := 50
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			httpx.WriteError(w, httpx.Validation("querystring/limit must be a number between 1 and 200"))
			return
		}
		limit = n
	}
	before := int64(0)
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			httpx.WriteError(w, httpx.Validation("querystring/before must be a positive integer"))
			return
		}
		before = n
	}

	seeAll := h.RBAC != nil && h.RBAC.HasCapability(r.Context(), u.ID, rbac.AccessAudit)

	where := "WHERE 1=1"
	args := []any{}
	if !seeAll {
		where += " AND (e.user_id = $1 OR e.profile_id IN (SELECT id FROM profiles WHERE user_id = $1))"
		args = append(args, u.ID)
	}
	if profileID != "" {
		args = append(args, profileID)
		where += " AND e.profile_id = $" + strconv.Itoa(len(args))
	}
	if agentID == "unregistered" {
		where += " AND e.agent_id IS NULL"
	} else if agentID != "" {
		args = append(args, agentID)
		where += " AND e.agent_id = $" + strconv.Itoa(len(args))
	}
	if decision != "" {
		args = append(args, decision)
		where += " AND e.decision = $" + strconv.Itoa(len(args))
	}
	if before > 0 {
		args = append(args, before)
		where += " AND e.id < $" + strconv.Itoa(len(args))
	}
	args = append(args, limit+1)

	rows, err := h.DB.Query(r.Context(), `
		SELECT `+eventColumns+`
		FROM gateway_events e
		LEFT JOIN agents a ON a.id = e.agent_id
		`+where+`
		ORDER BY e.id DESC
		LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch gateway events"})
		return
	}
	defer rows.Close()

	events := []map[string]any{}
	nextBefore := int64(0)
	lastID := int64(0)
	for rows.Next() {
		var row eventRow
		if err := rows.Scan(&row.ID, &row.TS, &row.ProfileID, &row.UserID, &row.Client,
			&row.AgentID, &row.AgentName,
			&row.ToolName, &row.ServerID, &row.Risk, &row.Decision, &row.ProposalID,
			&row.LatencyMS, &row.Findings, &row.ArgsPreview, &row.ResultPreview,
			&row.PolicyID, &row.PolicyName, &row.PolicyEffect, &row.PolicyAudit); err != nil {
			httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to scan gateway events"})
			return
		}
		if int64(len(events)) >= int64(limit) {
			// One extra row exists: paginate from the last returned row's id.
			nextBefore = lastID
			break
		}
		events = append(events, eventJSON(row))
		lastID = row.ID
	}
	if err := rows.Err(); err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to read gateway events"})
		return
	}

	body := map[string]any{"events": events}
	if nextBefore > 0 {
		body["next_before"] = nextBefore
	}
	httpx.JSON(w, http.StatusOK, body)
}

// stats aggregates the last N hours of gateway activity in one round of SQL.
func (h *Handler) stats(w http.ResponseWriter, r *http.Request) {
	u := h.currentUser(w, r)
	if u == nil {
		return
	}
	hours := 24
	if v := r.URL.Query().Get("hours"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 720 {
			httpx.WriteError(w, httpx.Validation("querystring/hours must be a number between 1 and 720"))
			return
		}
		hours = n
	}

	seeAll := h.RBAC != nil && h.RBAC.HasCapability(r.Context(), u.ID, rbac.AccessAudit)

	scope := ""
	llmScope := ""
	args := []any{hours}
	propScope := ""
	if !seeAll {
		scope = " AND (e.user_id = $2 OR e.profile_id IN (SELECT id FROM profiles WHERE user_id = $2))"
		propScope = " AND (p.user_id = $2 OR p.profile_id IN (SELECT id FROM profiles WHERE user_id = $2))"
		llmScope = " AND (ag.owner_id = $2 OR ag.profile_id IN (SELECT id FROM profiles WHERE user_id = $2))"
		args = append(args, u.ID)
	}

	// One round trip: decision/risk/tool/hour aggregates from gateway_events,
	// proposal state counts and finding-kind sums via CTEs.
	rows, err := h.DB.Query(r.Context(), `
		WITH ev AS (
			SELECT decision, risk, tool_name, ts, findings, agent_id
			FROM gateway_events e
			WHERE e.ts >= NOW() - make_interval(hours => $1)`+scope+`
		),
		dec AS (SELECT decision, COUNT(*)::bigint AS n FROM ev GROUP BY decision),
		rsk AS (SELECT risk, COUNT(*)::bigint AS n FROM ev GROUP BY risk),
		tool AS (SELECT tool_name, COUNT(*)::bigint AS n FROM ev GROUP BY tool_name ORDER BY n DESC, tool_name LIMIT 10),
		agent AS (
			SELECT ev.agent_id, COALESCE(a.name, 'Unregistered') AS agent_name,
				COUNT(*)::bigint AS calls,
				COUNT(*) FILTER (WHERE ev.decision IN ('allowed', 'executed'))::bigint AS allowed,
				COUNT(*) FILTER (WHERE ev.decision = 'proposal')::bigint AS proposals,
				COUNT(*) FILTER (WHERE ev.decision = 'blocked')::bigint AS blocked,
				COUNT(*) FILTER (WHERE ev.decision = 'rate_limited')::bigint AS rate_limited
			FROM ev
			LEFT JOIN agents a ON a.id = ev.agent_id
			GROUP BY ev.agent_id, a.name
		),
		llm AS (
			SELECT c.agent_id, COALESCE(ag.name, 'Deleted agent') AS agent_name, COUNT(*)::bigint AS requests,
				SUM(c.prompt_tokens + c.completion_tokens)::bigint AS tokens, SUM(c.spend_usd)::float8 AS spend
			FROM llm_calls c
			LEFT JOIN agents ag ON ag.id = c.agent_id
			WHERE c.started_at >= NOW() - make_interval(hours => $1)`+llmScope+`
			GROUP BY c.agent_id, ag.name
		),
		per_agent AS (
			SELECT COALESCE(t.agent_id, l.agent_id) AS agent_id, COALESCE(t.agent_name, l.agent_name) AS agent_name,
				COALESCE(t.calls, 0) AS calls, COALESCE(t.allowed, 0) AS allowed, COALESCE(t.proposals, 0) AS proposals,
				COALESCE(t.blocked, 0) AS blocked, COALESCE(t.rate_limited, 0) AS rate_limited,
				COALESCE(l.requests, 0) AS llm_requests, COALESCE(l.tokens, 0) AS llm_tokens, COALESCE(l.spend, 0) AS llm_spend_usd
			FROM agent t
			FULL OUTER JOIN llm l ON l.agent_id = t.agent_id
		),
		hourly AS (
			SELECT date_trunc('hour', ts) AS hour, decision, COUNT(*)::bigint AS n
			FROM ev GROUP BY 1, 2
		),
		prop AS (
			SELECT state, COUNT(*)::bigint AS n
			FROM proposals p
			WHERE p.created_at >= NOW() - make_interval(hours => $1)`+propScope+`
			GROUP BY state
		),
		fnd AS (
			SELECT e.value ->> 'kind' AS kind, SUM((e.value ->> 'count')::int)::bigint AS n
			FROM ev, jsonb_array_elements(ev.findings) WITH ORDINALITY AS e(value)
			GROUP BY 1
		)
		SELECT
			(SELECT COALESCE(jsonb_object_agg(decision, n), '{}'::jsonb) FROM dec),
			(SELECT COALESCE(jsonb_object_agg(risk, n), '{}'::jsonb) FROM rsk),
			(SELECT COALESCE(jsonb_agg(jsonb_build_object('tool_name', tool_name, 'count', n)), '[]'::jsonb) FROM tool),
			(SELECT COALESCE(jsonb_object_agg(state, n), '{}'::jsonb) FROM prop),
			(SELECT COALESCE(jsonb_object_agg(kind, n), '{}'::jsonb) FROM fnd),
			(SELECT COALESCE(jsonb_agg(jsonb_build_object(
				'agent_id', agent_id, 'agent_name', agent_name, 'calls', calls, 'allowed', allowed,
				'proposals', proposals, 'blocked', blocked, 'rate_limited', rate_limited,
				'llm_requests', llm_requests, 'llm_tokens', llm_tokens, 'llm_spend_usd', llm_spend_usd
			) ORDER BY calls DESC, llm_requests DESC, agent_name), '[]'::jsonb) FROM per_agent),
			(SELECT COALESCE(jsonb_agg(jsonb_build_object('hour', hour, 'decision', decision, 'count', n) ORDER BY hour), '[]'::jsonb) FROM hourly)`,
		args...)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("gateway stats query failed", "error", err)
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch gateway stats"})
		return
	}
	defer rows.Close()

	if !rows.Next() {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch gateway stats"})
		return
	}
	var byDecision, byRisk, topTools, proposals, findings, byAgent, hourly json.RawMessage
	if err := rows.Scan(&byDecision, &byRisk, &topTools, &proposals, &findings, &byAgent, &hourly); err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to scan gateway stats"})
		return
	}
	if err := rows.Err(); err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to read gateway stats"})
		return
	}

	httpx.JSON(w, http.StatusOK, map[string]any{
		"by_decision": json.RawMessage(byDecision),
		"by_risk":     json.RawMessage(byRisk),
		"top_tools":   json.RawMessage(topTools),
		"proposals":   json.RawMessage(proposals),
		"findings":    json.RawMessage(findings),
		"by_agent":    json.RawMessage(byAgent),
		"hourly":      json.RawMessage(hourly),
	})
}
