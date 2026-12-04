package gatewayevents_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"mcp-relay/api/internal/testutil"
)

const (
	aliceID = "22222222-2222-2222-2222-222222222222"
	// A different user whose rows must not leak to alice.
	bobID = "33333333-3333-3333-3333-333333333333"
)

// seed inserts a user plus rows directly into the test database.
func seed(t *testing.T, e *testutil.Env, userID string) {
	t.Helper()
	e.SeedUser(userID, userID+"@example.com", "user-"+userID[:4], "User")
}

func insertEvent(t *testing.T, e *testutil.Env, userID, tool, decision, risk string, latency int, findings string) {
	t.Helper()
	_, err := e.DB.Exec(context.Background(), `
		INSERT INTO gateway_events (user_id, client, tool_name, risk, decision, latency_ms, findings, args_preview, result_preview)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9)`,
		userID, "session", tool, risk, decision, latency, findings,
		`{"service":"SVC_042"}`, "ok")
	if err != nil {
		t.Fatalf("insert gateway_event: %v", err)
	}
}

func TestEventsListScopingAndKeyset(t *testing.T) {
	e := testutil.New(t)
	seed(t, e, aliceID)
	seed(t, e, bobID)

	insertEvent(t, e, aliceID, "ops_get_metrics", "allowed", "read", 12, `[]`)
	insertEvent(t, e, aliceID, "ops_restart_service", "proposal", "destructive", 5, `[]`)
	insertEvent(t, e, bobID, "other_tool", "allowed", "read", 1, `[]`)

	e.LoginAs(aliceID)
	resp, body := e.Do(http.MethodGet, "/api/gateway/events", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	var out struct {
		Events []map[string]any `json:"events"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Events) != 2 {
		t.Fatalf("expected alice's 2 events, got %d: %s", len(out.Events), body)
	}
	// Keyset order: newest (highest id) first.
	first := out.Events[0]["tool_name"].(string)
	second := out.Events[1]["tool_name"].(string)
	if first != "ops_restart_service" || second != "ops_get_metrics" {
		t.Fatalf("unexpected order: %s, %s", first, second)
	}
	ev := out.Events[0]
	if ev["decision"] != "proposal" || ev["risk"] != "destructive" {
		t.Fatalf("unexpected event fields: %v", ev)
	}

	// decision filter.
	resp, body = e.Do(http.MethodGet, "/api/gateway/events?decision=allowed", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filter status = %d %s", resp.StatusCode, body)
	}
	json.Unmarshal(body, &out)
	if len(out.Events) != 1 || out.Events[0]["tool_name"] != "ops_get_metrics" {
		t.Fatalf("decision filter failed: %s", body)
	}

	// Keyset pagination: page 1 returns next_before, page 2 continues before it.
	resp, body = e.Do(http.MethodGet, "/api/gateway/events?limit=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("page1 status = %d %s", resp.StatusCode, body)
	}
	var page1 struct {
		Events     []map[string]any `json:"events"`
		NextBefore int64            `json:"next_before"`
	}
	json.Unmarshal(body, &page1)
	if len(page1.Events) != 1 || page1.NextBefore == 0 {
		t.Fatalf("expected 1 event and next_before, got %s", body)
	}
	resp, body = e.Do(http.MethodGet, "/api/gateway/events?limit=1&before="+strconv.FormatInt(page1.NextBefore, 10), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("page2 status = %d %s", resp.StatusCode, body)
	}
	json.Unmarshal(body, &page1)
	if len(page1.Events) != 1 || page1.Events[0]["tool_name"] != "ops_get_metrics" {
		t.Fatalf("page2 unexpected: %s", body)
	}
}

func TestEventsUnauthenticated(t *testing.T) {
	e := testutil.New(t)
	resp, _ := e.Do(http.MethodGet, "/api/gateway/events", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

func TestStatsAggregates(t *testing.T) {
	e := testutil.New(t)
	seed(t, e, aliceID)

	// Two tool calls: one allowed read, one destructive proposal; plus one blocked.
	insertEvent(t, e, aliceID, "ops_get_metrics", "allowed", "read", 10, `[]`)
	insertEvent(t, e, aliceID, "ops_get_metrics", "allowed", "read", 20, `[]`)
	insertEvent(t, e, aliceID, "ops_restart_service", "proposal", "destructive", 5,
		`[{"kind":"pii_phone","detail":"x","count":2},{"kind":"secret","detail":"y","count":1}]`)
	insertEvent(t, e, aliceID, "ops_send_page", "blocked", "write", 3,
		`[{"kind":"secret","detail":"z","count":4}]`)

	// One pending and one rejected proposal in the window, one outside it.
	ctx := context.Background()
	insertProposal := func(t *testing.T, state string, age time.Duration) {
		t.Helper()
		_, err := e.DB.Exec(ctx, `
			INSERT INTO proposals (profile_id, user_id, tool_name, upstream_tool, arguments, risk, effect, state, dedupe_key, expires_at, created_at)
			VALUES (gen_random_uuid(), $1, 'ops_restart_service', 'restart_service', '{}'::jsonb, 'destructive', 'effect', $2, $3, NOW() + interval '1 hour', NOW() - $4::interval)`,
			aliceID, state, "dedupe-"+state+time.Now().Format("150405.000000000"), age)
		if err != nil {
			t.Fatalf("insert proposal: %v", err)
		}
	}
	insertProposal(t, "pending", 30*time.Minute)
	insertProposal(t, "rejected", time.Hour)
	insertProposal(t, "expired", 48*time.Hour) // outside the 24h window

	e.LoginAs(aliceID)
	resp, body := e.Do(http.MethodGet, "/api/gateway/stats?hours=24", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	var out struct {
		ByDecision map[string]int   `json:"by_decision"`
		ByRisk     map[string]int   `json:"by_risk"`
		TopTools   []map[string]any `json:"top_tools"`
		Proposals  map[string]int   `json:"proposals"`
		Findings   map[string]int   `json:"findings"`
		Hourly     []map[string]any `json:"hourly"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}

	if out.ByDecision["allowed"] != 2 || out.ByDecision["proposal"] != 1 || out.ByDecision["blocked"] != 1 {
		t.Fatalf("by_decision = %v", out.ByDecision)
	}
	if out.ByRisk["read"] != 2 || out.ByRisk["destructive"] != 1 || out.ByRisk["write"] != 1 {
		t.Fatalf("by_risk = %v", out.ByRisk)
	}
	if len(out.TopTools) == 0 || out.TopTools[0]["tool_name"] != "ops_get_metrics" || out.TopTools[0]["count"].(float64) != 2 {
		t.Fatalf("top_tools = %v", out.TopTools)
	}
	if out.Proposals["pending"] != 1 || out.Proposals["rejected"] != 1 || len(out.Proposals) != 2 {
		t.Fatalf("proposals = %v (expired one must be outside the window)", out.Proposals)
	}
	// Findings: sum of count by kind across the jsonb arrays.
	if out.Findings["pii_phone"] != 2 || out.Findings["secret"] != 5 {
		t.Fatalf("findings = %v", out.Findings)
	}
	if len(out.Hourly) == 0 {
		t.Fatalf("hourly buckets missing: %s", body)
	}
}

func TestStatsValidation(t *testing.T) {
	e := testutil.New(t)
	seed(t, e, aliceID)
	e.LoginAs(aliceID)
	resp, _ := e.Do(http.MethodGet, "/api/gateway/stats?hours=nope", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad hours, got %d", resp.StatusCode)
	}
	resp, _ = e.Do(http.MethodGet, "/api/gateway/events?decision=wat", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad decision, got %d", resp.StatusCode)
	}
	resp, _ = e.Do(http.MethodGet, "/api/gateway/events?profile_id=zzz", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad profile_id, got %d", resp.StatusCode)
	}
}

// insertAgentEvent records one event attributed to a registered agent.
func insertAgentEvent(t *testing.T, e *testutil.Env, userID, agentID, tool, decision, risk string) {
	t.Helper()
	_, err := e.DB.Exec(context.Background(), `
		INSERT INTO gateway_events (user_id, client, agent_id, tool_name, risk, decision, findings)
		VALUES ($1, 'agent_key', $2, $3, $4, $5, '[]'::jsonb)`,
		userID, agentID, tool, risk, decision)
	if err != nil {
		t.Fatalf("insert agent gateway_event: %v", err)
	}
}

func TestStatsByAgent(t *testing.T) {
	e := testutil.New(t)
	seed(t, e, aliceID)
	ctx := context.Background()

	var profileID string
	if err := e.DB.QueryRow(ctx, `INSERT INTO profiles (name, user_id) VALUES ('agent-profile', $1) RETURNING id`,
		aliceID).Scan(&profileID); err != nil {
		t.Fatalf("insert profile: %v", err)
	}
	var agentID string
	if err := e.DB.QueryRow(ctx, `
		INSERT INTO agents (name, owner_id, profile_id, status) VALUES ('nightly-auditor', $1, $2, 'active')
		RETURNING id`, aliceID, profileID).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}

	insertAgentEvent(t, e, aliceID, agentID, "ops_get_metrics", "allowed", "read")
	insertAgentEvent(t, e, aliceID, agentID, "ops_restart_service", "proposal", "destructive")
	insertAgentEvent(t, e, aliceID, agentID, "ops_send_page", "blocked", "write")
	insertAgentEvent(t, e, aliceID, agentID, "ops_get_metrics", "rate_limited", "read")
	// Unregistered callers (personal keys, sessions) group under a null agent_id.
	insertEvent(t, e, aliceID, "ops_get_metrics", "allowed", "read", 1, `[]`)
	insertEvent(t, e, aliceID, "ops_get_metrics", "allowed", "read", 1, `[]`)

	e.LoginAs(aliceID)
	resp, body := e.Do(http.MethodGet, "/api/gateway/stats?hours=24", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	var out struct {
		ByDecision map[string]int `json:"by_decision"`
		ByAgent    []struct {
			AgentID     *string `json:"agent_id"`
			AgentName   string  `json:"agent_name"`
			Calls       int     `json:"calls"`
			Allowed     int     `json:"allowed"`
			Proposals   int     `json:"proposals"`
			Blocked     int     `json:"blocked"`
			RateLimited int     `json:"rate_limited"`
		} `json:"by_agent"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.ByDecision["rate_limited"] != 1 {
		t.Fatalf("by_decision = %v (rate_limited missing)", out.ByDecision)
	}
	if len(out.ByAgent) != 2 {
		t.Fatalf("by_agent = %s", body)
	}
	// Ordered by calls desc: the registered agent first.
	agent := out.ByAgent[0]
	if agent.AgentID == nil || *agent.AgentID != agentID || agent.AgentName != "nightly-auditor" {
		t.Fatalf("agent row = %+v", agent)
	}
	if agent.Calls != 4 || agent.Allowed != 1 || agent.Proposals != 1 || agent.Blocked != 1 || agent.RateLimited != 1 {
		t.Fatalf("agent counts = %+v", agent)
	}
	unregistered := out.ByAgent[1]
	if unregistered.AgentID != nil || unregistered.AgentName != "Unregistered" || unregistered.Calls != 2 {
		t.Fatalf("unregistered row = %+v", unregistered)
	}

	// Events carry the agent identity, and the agent_id filter narrows to it.
	resp, body = e.Do(http.MethodGet, "/api/gateway/events?agent_id="+agentID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent filter status = %d %s", resp.StatusCode, body)
	}
	var evs struct {
		Events []map[string]any `json:"events"`
	}
	json.Unmarshal(body, &evs)
	if len(evs.Events) != 4 {
		t.Fatalf("agent filter events = %s", body)
	}
	if evs.Events[0]["agent_name"] != "nightly-auditor" || evs.Events[0]["agent_id"] != agentID {
		t.Fatalf("agent fields missing: %v", evs.Events[0])
	}
	resp, body = e.Do(http.MethodGet, "/api/gateway/events?agent_id=unregistered", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unregistered filter status = %d %s", resp.StatusCode, body)
	}
	json.Unmarshal(body, &evs)
	if len(evs.Events) != 2 || evs.Events[0]["agent_name"] != nil {
		t.Fatalf("unregistered filter events = %s", body)
	}
}
