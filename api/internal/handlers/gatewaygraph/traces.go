package gatewaygraph

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/tracectx"
)

// Span kinds.
const (
	spanA2A       = "a2a"
	spanTool      = "tool"
	spanProposal  = "proposal"
	spanApproval  = "approval"
	spanExecution = "execution"
	spanLLM       = "llm"
	spanAgent     = "agent" // written by the agent itself (OTLP)
)

const (
	defaultTraces = 50
	maxTraces     = 200
	maxSpans      = 5000 // per response
)

type spanRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type span struct {
	SpanID       string          `json:"span_id"`
	ParentSpanID *string         `json:"parent_span_id"`
	Kind         string          `json:"kind"`
	Name         string          `json:"name"`
	Caller       string          `json:"caller"`
	Target       string          `json:"target"`
	StartedAt    string          `json:"started_at"`
	DurationMS   int64           `json:"duration_ms"`
	Status       string          `json:"status"`
	Decision     *string         `json:"decision"`
	Risk         *string         `json:"risk"`
	Tokens       *int64          `json:"tokens"`
	SpendUSD     *float64        `json:"spend_usd"`
	Findings     json.RawMessage `json:"findings"`
	Ref          spanRef         `json:"ref"`
}

// spanRow is the common shape of every source of spans.
type spanRow struct {
	TraceID, SpanID, ParentSpanID, Kind, Name string
	CallerAgent, Caller, TargetAgent, Target  string // the *Agent fields are agent ids, or ""
	Started, Ended                            time.Time
	Status                                    string
	Decision, Risk                            *string
	Tokens                                    *int64
	Spend                                     *float64
	Findings                                  []byte
	RefType, RefID                            string
}

// spansSQL is the union of every source, restricted to what the viewer ($1 all,
// $2 user) may see. where gets the time column of a branch and returns its
// further condition, using $3.
func spansSQL(where func(alias, timeColumn string) string) string {
	name := func(id, otherwise string) string {
		return `COALESCE((SELECT g.name FROM agents g WHERE g.id = ` + id + `), ` + otherwise + `)`
	}
	own := func(column string) string { return column + ` IN (SELECT id FROM agents WHERE owner_id = $2)` }
	callOf := func(a string) string {
		return `($1 OR ` + a + `.user_id = $2 OR ` + a + `.profile_id IN (SELECT id FROM profiles WHERE user_id = $2) OR ` + own(a+".agent_id") + `)`
	}
	server := func(column string) string {
		return `COALESCE((SELECT s.name FROM mcp_servers s WHERE s.id = ` + column + `), '')`
	}
	// A proposal lives until it is executed, decided or expires.
	const proposalEnd = `COALESCE(p.executed_at, p.decided_at, LEAST(p.expires_at, now()))`

	return `
	SELECT c.trace_id, COALESCE(c.span_id, '') AS span_id, COALESCE(c.parent_span_id, '') AS parent_span_id,
	       'a2a' AS kind, c.method AS name,
	       COALESCE(c.caller_agent_id::text, '') AS caller_agent, ` + name("c.caller_agent_id", "''") + ` AS caller,
	       COALESCE(c.target_agent_id::text, '') AS target_agent, ` + name("c.target_agent_id", "''") + ` AS target,
	       c.started_at AS started, c.started_at + make_interval(secs => COALESCE(c.latency_ms, 0) / 1000.0) AS ended,
	       COALESCE(NULLIF(c.task_state, ''), c.decision) AS status, c.decision AS decision, NULL::text AS risk,
	       NULL::bigint AS tokens, NULL::float8 AS spend, c.findings AS findings, 'a2a_call' AS ref_type, c.id::text AS ref_id
	  FROM a2a_calls c
	 WHERE c.trace_id IS NOT NULL AND ($1 OR ` + own("c.caller_agent_id") + ` OR ` + own("c.target_agent_id") + `)
	   AND ` + where("c", "c.started_at") + `
	UNION ALL
	SELECT e.trace_id, COALESCE(e.span_id, ''), COALESCE(e.parent_span_id, ''),
	       CASE WHEN x.id IS NULL THEN 'tool' ELSE 'execution' END, e.tool_name,
	       COALESCE(e.agent_id::text, ''), ` + name("e.agent_id", "COALESCE(e.client, '')") + `,
	       '', ` + server("e.server_id") + `,
	       e.ts - make_interval(secs => COALESCE(e.latency_ms, 0) / 1000.0), e.ts,
	       e.decision, e.decision, e.risk, NULL, NULL, e.findings, 'gateway_event', e.id::text
	  FROM gateway_events e
	  LEFT JOIN proposals x ON x.id = e.proposal_id AND x.span_id = e.parent_span_id
	 WHERE e.trace_id IS NOT NULL AND ` + callOf("e") + ` AND ` + where("e", "e.ts") + `
	UNION ALL
	SELECT p.trace_id, COALESCE(p.span_id, ''), COALESCE(p.parent_span_id, ''), 'proposal', p.tool_name,
	       COALESCE(p.agent_id::text, ''), ` + name("p.agent_id", "''") + `,
	       '', ` + server("p.server_id") + `,
	       p.created_at, ` + proposalEnd + `,
	       CASE WHEN p.state = 'pending' AND p.expires_at <= now() THEN 'expired' ELSE p.state END,
	       'proposal', p.risk, NULL, NULL, '[]'::jsonb, 'proposal', p.id::text
	  FROM proposals p
	 WHERE p.trace_id IS NOT NULL AND ` + callOf("p") + ` AND ` + where("p", "p.created_at") + `
	UNION ALL
	SELECT p.trace_id, p.decision_span_id, COALESCE(p.span_id, ''), 'approval', p.tool_name,
	       '', COALESCE((SELECT u.email FROM users u WHERE u.id = p.decided_by), ''),
	       COALESCE(p.agent_id::text, ''), ` + name("p.agent_id", "''") + `,
	       p.created_at, p.decided_at,
	       CASE WHEN p.state = 'rejected' THEN 'rejected' ELSE 'approved' END,
	       CASE WHEN p.state = 'rejected' THEN 'rejected' ELSE 'approved' END,
	       p.risk, NULL, NULL, '[]'::jsonb, 'proposal', p.id::text
	  FROM proposals p
	 WHERE p.trace_id IS NOT NULL AND p.decision_span_id IS NOT NULL AND p.decided_at IS NOT NULL
	   AND ` + callOf("p") + ` AND ` + where("p", "p.decided_at") + `
	UNION ALL
	SELECT l.trace_id, COALESCE(l.span_id, ''), COALESCE(l.parent_span_id, ''), 'llm', COALESCE(l.model, ''),
	       l.agent_id::text, ` + name("l.agent_id", "''") + `,
	       '', COALESCE((SELECT w.name FROM agent_llm_keys k JOIN aigw_connections w ON w.id = k.connection_id
	                      WHERE k.agent_id = l.agent_id), 'AIGW'),
	       l.started_at, l.started_at + make_interval(secs => COALESCE(l.duration_ms, 0) / 1000.0),
	       COALESCE(l.status, ''), CASE WHEN l.status = 'success' THEN 'allowed' ELSE 'error' END, NULL,
	       (l.prompt_tokens + l.completion_tokens)::bigint, l.spend_usd::float8, '[]'::jsonb, 'llm_call', l.request_id
	  FROM llm_calls l
	 WHERE l.trace_id IS NOT NULL AND ($1 OR ` + own("l.agent_id") + `) AND ` + where("l", "l.started_at")
}

// agentSpansSQL selects, in the shape of spansSQL, the spans agents wrote about
// the traces $3. Only the agent's owner (or $1, everyone) sees them. They are
// merged into the gateway's own spans of the same trace; a trace made only of
// them (an agent that reports traces before routing calls through the
// gateway) is listed too, for the same viewers.
const agentSpansSQL = `
	SELECT s.trace_id, s.span_id, COALESCE(s.parent_span_id, '') AS parent_span_id, 'agent' AS kind, s.name,
	       s.agent_id::text AS caller_agent, a.name AS caller, '' AS target_agent, '' AS target,
	       s.started_at AS started, s.ended_at AS ended, s.status, NULL::text AS decision, NULL::text AS risk,
	       NULL::bigint AS tokens, NULL::float8 AS spend, s.findings, 'agent_span' AS ref_type, s.id::text AS ref_id
	  FROM agent_spans s JOIN agents a ON a.id = s.agent_id
	 WHERE s.trace_id = ANY($3) AND ($1 OR a.owner_id = $2)
	 ORDER BY s.started_at, s.id LIMIT 2000`

// kindOrder breaks ties between spans that start together: causes first.
var kindOrder = map[string]int{spanA2A: 0, spanLLM: 1, spanTool: 2, spanProposal: 3, spanApproval: 4, spanExecution: 5, spanAgent: 6}

func (h *Handler) spans(ctx context.Context, v viewer, traceIDs []string) ([]spanRow, error) {
	rows, err := query[spanRow](ctx, h, `SELECT * FROM (`+
		spansSQL(func(alias, _ string) string { return alias + `.trace_id = ANY($3)` })+
		`) s ORDER BY started, ended DESC LIMIT `+strconv.Itoa(maxSpans), v.all, v.userID, traceIDs)
	if err != nil {
		return nil, err
	}
	own, err := query[spanRow](ctx, h, agentSpansSQL, v.all, v.userID, traceIDs)
	if err != nil {
		return nil, err
	}
	rows = append(rows, own...)
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].Started.Equal(rows[j].Started) {
			return rows[i].Started.Before(rows[j].Started)
		}
		return kindOrder[rows[i].Kind] < kindOrder[rows[j].Kind]
	})
	return rows, nil
}

type traceSummary struct {
	TraceID    string `json:"trace_id"`
	StartedAt  string `json:"started_at"`
	DurationMS int64  `json:"duration_ms"`
	Root       struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"root"`
	Agents    []string `json:"agents"`
	Spans     int      `json:"spans"`
	A2ACalls  int      `json:"a2a_calls"`
	ToolCalls int      `json:"tool_calls"`
	LLMCalls  int      `json:"llm_calls"`
	Proposals int      `json:"proposals"`
	Blocked   int      `json:"blocked"` // blocked or rate limited
	Errors    int      `json:"errors"`
}

// summarize folds the spans of one trace, ordered by start.
func summarize(rows []spanRow) traceSummary {
	t := traceSummary{TraceID: rows[0].TraceID, Agents: []string{}, Spans: len(rows)}
	start, end := rows[0].Started, rows[0].Ended
	known := map[string]bool{}
	for _, r := range rows {
		known[r.SpanID] = true
	}
	// The root is the first span whose parent the gateway did not record.
	root := rows[0]
	for _, r := range rows {
		if !known[r.ParentSpanID] {
			root = r
			break
		}
	}
	t.Root.Kind, t.Root.Name = root.Kind, root.Name
	if root.Kind == spanA2A {
		t.Root.Name = root.Caller + " → " + root.Target
	}
	addAgent := func(id, name string) {
		if id != "" && name != "" && !slices.Contains(t.Agents, name) {
			t.Agents = append(t.Agents, name)
		}
	}
	for _, r := range rows {
		if r.Ended.After(end) {
			end = r.Ended
		}
		addAgent(r.CallerAgent, r.Caller)
		addAgent(r.TargetAgent, r.Target)
		switch r.Kind {
		case spanA2A:
			t.A2ACalls++
		case spanTool:
			t.ToolCalls++
		case spanLLM:
			t.LLMCalls++
		case spanProposal:
			t.Proposals++
		}
		if r.Kind == spanAgent && r.Status == "error" {
			t.Errors++
		}
		if r.Decision != nil {
			switch *r.Decision {
			case "blocked", "rate_limited":
				t.Blocked++
			case "error":
				t.Errors++
			}
		}
	}
	t.StartedAt = httpx.ISOString(start)
	t.DurationMS = max(end.Sub(start).Milliseconds(), 0)
	return t
}

// traces lists the traces with a span in the window, newest first.
func (h *Handler) traces(w http.ResponseWriter, r *http.Request) {
	v, ok := h.viewer(w, r)
	if !ok {
		return
	}
	_, since, ok := window(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := defaultTraces
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxTraces {
			httpx.WriteError(w, httpx.Validation("querystring/limit must be a number between 1 and 200"))
			return
		}
		limit = n
	}
	// agent is an agent id or name.
	agentID := ""
	if agent := q.Get("agent"); agent != "" {
		err := h.DB.QueryRow(r.Context(),
			`SELECT id::text FROM agents WHERE id::text = lower($1) OR name = $1 ORDER BY (name = $1) LIMIT 1`, agent).Scan(&agentID)
		if err != nil {
			agentID = "none" // matches nothing
		}
	}
	type candidate struct{ TraceID string }
	found, err := query[candidate](r.Context(), h, `SELECT trace_id FROM (
		  SELECT trace_id, started, caller_agent, target_agent FROM (`+
		spansSQL(func(_, column string) string { return column + ` >= $3` })+`) g
		  UNION ALL
		  SELECT s.trace_id, s.started_at, s.agent_id::text, ''
		    FROM agent_spans s JOIN agents a ON a.id = s.agent_id
		   WHERE ($1 OR a.owner_id = $2) AND s.started_at >= $3
		) s GROUP BY trace_id
		   HAVING $4 = '' OR bool_or(caller_agent = $4 OR target_agent = $4)
		   ORDER BY min(started) DESC, trace_id LIMIT $5`, v.all, v.userID, since, agentID, limit)
	if err != nil {
		h.fail(r.Context(), w, "Failed to list traces", err)
		return
	}
	out := []traceSummary{}
	if len(found) > 0 {
		ids := make([]string, len(found))
		for i, c := range found {
			ids[i] = c.TraceID
		}
		rows, err := h.spans(r.Context(), v, ids)
		if err != nil {
			h.fail(r.Context(), w, "Failed to list traces", err)
			return
		}
		byTrace := map[string][]spanRow{}
		for _, s := range rows {
			byTrace[s.TraceID] = append(byTrace[s.TraceID], s)
		}
		for _, id := range ids {
			if len(byTrace[id]) > 0 {
				out = append(out, summarize(byTrace[id]))
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt > out[j].StartedAt })
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"traces": out})
}

// trace returns the spans of one trace that the viewer may see, by start.
func (h *Handler) trace(w http.ResponseWriter, r *http.Request) {
	v, ok := h.viewer(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "traceId")
	var rows []spanRow
	if tracectx.ValidTraceID(id) {
		var err error
		if rows, err = h.spans(r.Context(), v, []string{id}); err != nil {
			h.fail(r.Context(), w, "Failed to fetch the trace", err)
			return
		}
	}
	if len(rows) == 0 {
		httpx.WriteError(w, httpx.NotFound("Trace not found"))
		return
	}
	spans := make([]span, 0, len(rows))
	for _, s := range rows {
		out := span{
			SpanID: s.SpanID, Kind: s.Kind, Name: s.Name, Caller: s.Caller, Target: s.Target,
			StartedAt: httpx.ISOString(s.Started), DurationMS: max(s.Ended.Sub(s.Started).Milliseconds(), 0),
			Status: s.Status, Decision: s.Decision, Risk: s.Risk, Tokens: s.Tokens, SpendUSD: s.Spend,
			Findings: s.Findings, Ref: spanRef{Type: s.RefType, ID: s.RefID},
		}
		if s.ParentSpanID != "" {
			out.ParentSpanID = &s.ParentSpanID
		}
		if len(out.Findings) == 0 {
			out.Findings = json.RawMessage("[]")
		}
		spans = append(spans, out)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"trace_id": id, "spans": spans})
}
