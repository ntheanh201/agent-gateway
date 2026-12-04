package gatewaygraph_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"mcp-relay/api/internal/testutil"
)

const (
	aliceID = "22222222-2222-4222-8222-222222222222"
	bobID   = "33333333-3333-4333-8333-333333333333"
	adminID = "44444444-4444-4444-8444-444444444444"

	trace1 = "11111111111111111111111111111111"
	trace2 = "22222222222222222222222222222222"
)

type obj = map[string]any

type fixture struct {
	*testutil.Env
	t *testing.T
	// agents: alice's orchestrator, bob's external ops and bob's private other.
	orchestrator, ops, other, server, connection string
}

func (f *fixture) value(query string, args ...any) string {
	f.t.Helper()
	var v string
	if err := f.DB.QueryRow(context.Background(), query, args...).Scan(&v); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return v
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.DB.Exec(context.Background(), query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) get(userID, path string, want int) obj {
	f.t.Helper()
	f.LoginAs(userID)
	resp, data := f.Do(http.MethodGet, path, nil)
	if resp.StatusCode != want {
		f.t.Fatalf("GET %s: got %d want %d: %s", path, resp.StatusCode, want, data)
	}
	return testutil.JSON(f.t, data)
}

func setup(t *testing.T) *fixture {
	f := &fixture{Env: testutil.New(t), t: t}
	f.SeedUser(aliceID, "alice@example.com", "alice", "Alice")
	f.SeedUser(bobID, "bob@example.com", "bob", "Bob")
	f.SeedUser(adminID, "admin@example.com", "admin", "Admin")
	f.GrantSuperAdmin(adminID)
	f.server = f.value(`INSERT INTO mcp_servers (name, endpoint, transport, auth_type, submitter_id, status)
		VALUES ('Ops', 'http://ops', 'http', 'none', $1, 'published') RETURNING id::text`, aliceID)
	profile := f.value(`INSERT INTO profiles (name, user_id) VALUES ('ops', $1) RETURNING id::text`, aliceID)
	f.exec(`INSERT INTO profile_servers (profile_id, server_id, name, config, status) VALUES ($1, $2, 'my_ops', '{}', 'active')`, profile, f.server)
	f.connection = f.value(`INSERT INTO aigw_connections (name, base_url, master_key_enc) VALUES ('lab', 'http://aigw:4000', 'x') RETURNING id::text`)
	f.orchestrator = f.value(`INSERT INTO agents (name, owner_id, profile_id, status, declared) VALUES ('orchestrator', $1, $2, 'active',
		'{"llm":[{"name":"lab","model":"small","via":"aigw"},{"name":"OpenAI","model":"gpt","endpoint":"https://user:pw@api.openai.com/v1?key=s","via":"direct"}],
		  "mcp":[{"name":"ops","via":"gateway"},{"name":"jira","url":"http://jira/mcp","via":"direct"}]}') RETURNING id::text`, aliceID, profile)
	f.ops = f.value(`INSERT INTO agents (name, owner_id, kind, team, framework, status, endpoint_url, declared)
		VALUES ('ops-agent', $1, 'external', 'ops', 'adk', 'active', 'http://ops-agent:8830', '{"mcp":[{"name":"secret-db","via":"direct"}]}')
		RETURNING id::text`, bobID)
	f.other = f.value(`INSERT INTO agents (name, owner_id, kind, status) VALUES ('bob-private', $1, 'external', 'pending') RETURNING id::text`, bobID)

	a2a := func(trace, span, parent, caller, target, decision, age string, latency int) {
		f.exec(`INSERT INTO a2a_calls (trace_id, span_id, parent_span_id, caller_agent_id, target_agent_id, method, decision, latency_ms, started_at, task_state)
			VALUES (NULLIF($1,''), NULLIF($2,''), NULLIF($3,''), $4, $5, 'SendMessage', $6, $7, now() - $8::interval,
			        CASE WHEN $6 = 'allowed' THEN 'TASK_STATE_COMPLETED' END)`,
			trace, span, parent, caller, target, decision, latency, age)
	}
	a2a(trace1, "a000000000000001", "", f.orchestrator, f.ops, "allowed", "10 minutes", 100)
	a2a("", "", "", f.orchestrator, f.ops, "allowed", "20 minutes", 300)
	a2a("", "", "", f.orchestrator, f.ops, "blocked", "20 minutes", 1)
	a2a("", "", "", f.orchestrator, f.ops, "rate_limited", "20 minutes", 1)
	a2a("", "", "", f.orchestrator, f.ops, "error", "3 hours", 1)
	a2a("", "", "", f.ops, f.other, "allowed", "10 minutes", 1) // not alice's business

	event := func(agent, user, tool, decision, trace, span, parent, age string) {
		f.exec(`INSERT INTO gateway_events (agent_id, user_id, profile_id, server_id, client, tool_name, risk, decision, latency_ms, trace_id, span_id, parent_span_id, ts)
			VALUES ($1, $2, CASE WHEN $2 = $11::uuid THEN $3::uuid END, $4, 'agent:x', $5, 'read', $6, 10,
			        NULLIF($7,''), NULLIF($8,''), NULLIF($9,''), now() - $10::interval)`,
			agent, user, profile, f.server, tool, decision, trace, span, parent, age, aliceID)
	}
	event(f.orchestrator, aliceID, "my_ops_get_metric", "allowed", trace1, "e000000000000001", "a000000000000001", "9 minutes")
	event(f.orchestrator, aliceID, "my_ops_get_metric", "blocked", "", "", "", "9 minutes")
	event(f.orchestrator, aliceID, "my_ops_restart", "proposal", "", "", "", "9 minutes")
	event(f.orchestrator, aliceID, "my_ops_restart", "executed", "", "", "", "9 minutes")
	event(f.orchestrator, aliceID, "my_ops_restart", "rate_limited", "", "", "", "2 days")
	event(f.ops, bobID, "get_metric", "allowed", trace1, "e000000000000002", "a000000000000001", "8 minutes")
	event(f.ops, bobID, "get_metric", "error", trace2, "e000000000000003", "", "5 minutes")

	f.exec(`INSERT INTO agent_llm_keys (agent_id, connection_id, provider, external_id, key_prefix, state)
		VALUES ($1, $2, 'litellm', 'h1', 'sk-', 'active')`, f.orchestrator, f.connection)
	llm := func(id, status, trace string) {
		f.exec(`INSERT INTO llm_calls (request_id, agent_id, model, status, prompt_tokens, completion_tokens, spend_usd, started_at, duration_ms, trace_id, span_id)
			VALUES ($1, $2, 'small', $3, 10, 5, 0.5, now() - interval '11 minutes', 200, NULLIF($4,''), CASE WHEN $4 <> '' THEN 'c000000000000001' END)`,
			id, f.orchestrator, status, trace)
	}
	llm("r1", "success", trace1)
	llm("r2", "failure", "")
	return f
}

func index(t *testing.T, graph obj, list string) map[string]obj {
	t.Helper()
	out := map[string]obj{}
	for _, v := range graph[list].([]any) {
		m := v.(obj)
		id := m["id"].(string)
		if out[id] != nil {
			t.Fatalf("duplicate %s", id)
		}
		out[id] = m
	}
	return out
}

func want(t *testing.T, edges map[string]obj, id string, fields obj) {
	t.Helper()
	e := edges[id]
	if e == nil {
		ids := []string{}
		for k := range edges {
			ids = append(ids, k)
		}
		slices.Sort(ids)
		t.Fatalf("no edge %s in\n%s", id, strings.Join(ids, "\n"))
	}
	for k, v := range fields {
		if e[k] != v {
			t.Fatalf("edge %s: %s = %v, want %v (%v)", id, k, e[k], v, e)
		}
	}
}

func TestGraph(t *testing.T) {
	f := setup(t)
	g := f.get(adminID, "/api/gateway/graph?window=1h", 200)
	if g["window"] != "1h" {
		t.Fatal(g["window"])
	}
	nodes, edges := index(t, g, "nodes"), index(t, g, "edges")
	o, n, p := "agent:"+f.orchestrator, "agent:"+f.ops, "agent:"+f.other
	gw, model := "aigw:"+f.connection, "model:"+f.connection+"/small"
	for _, e := range edges {
		if nodes[e["source"].(string)] == nil || nodes[e["target"].(string)] == nil {
			t.Fatalf("dangling edge %v", e)
		}
	}
	want(t, edges, "a2a:"+o+">"+n, obj{"calls": 4.0, "allowed": 2.0, "blocked": 1.0, "rate_limited": 1.0, "errors": 0.0, "governed": true, "p50_ms": 50.5})
	want(t, edges, "mcp:"+o+">server:Ops", obj{"calls": 4.0, "allowed": 2.0, "proposals": 1.0, "blocked": 1.0, "rate_limited": 0.0})
	// The installation prefix is stripped, so both agents meet on one tool.
	want(t, edges, "mcp:server:Ops>tool:Ops/get_metric", obj{"calls": 4.0, "allowed": 2.0, "errors": 1.0, "blocked": 1.0})
	want(t, edges, "llm:"+o+">"+gw, obj{"calls": 2.0, "allowed": 1.0, "errors": 1.0, "tokens": 30.0, "spend_usd": 1.0, "p50_ms": 200.0})
	want(t, edges, "llm:"+gw+">"+model, obj{"calls": 2.0, "tokens": 30.0})
	want(t, edges, "declared:"+o+">server:jira", obj{"calls": 0.0, "governed": false})
	want(t, edges, "declared:"+o+">llm:https://api.openai.com/v1", obj{"governed": false})
	want(t, edges, "declared:"+n+">server:secret-db", obj{"governed": false})
	// Routes through the gateway that are measured are not declared again.
	if edges["declared:"+o+">server:Ops"] != nil || edges["declared:"+o+">"+gw] != nil {
		t.Fatalf("repeated declared edges: %v", edges)
	}
	for id, w := range map[string]obj{
		o: {"kind": "agent", "governed": true}, n: {"kind": "external_agent", "governed": true, "team": "ops"},
		p: {"kind": "external_agent"}, "server:Ops": {"kind": "mcp_server", "governed": true},
		"server:jira": {"kind": "mcp_server", "governed": false}, gw: {"kind": "aigw", "label": "lab"},
		model: {"kind": "model"}, "llm:https://api.openai.com/v1": {"kind": "llm_endpoint", "governed": false},
		"tool:Ops/restart": {"kind": "tool", "label": "restart"},
	} {
		if nodes[id] == nil {
			t.Fatalf("no node %s: %v", id, nodes)
		}
		for k, v := range w {
			if nodes[id][k] != v {
				t.Fatalf("node %s: %s = %v, want %v", id, k, nodes[id][k], v)
			}
		}
	}

	// The window.
	edges = index(t, f.get(adminID, "/api/gateway/graph?window=6h", 200), "edges")
	want(t, edges, "a2a:"+o+">"+n, obj{"calls": 5.0, "errors": 1.0})
	want(t, edges, "mcp:"+o+">server:Ops", obj{"rate_limited": 0.0})
	edges = index(t, f.get(adminID, "/api/gateway/graph?window=7d", 200), "edges")
	want(t, edges, "mcp:"+o+">server:Ops", obj{"calls": 5.0, "rate_limited": 1.0})
	f.get(adminID, "/api/gateway/graph?window=1y", 400)

	// Alice: her agent and its direct neighbour, without the neighbour's own
	// traffic, declarations or private details.
	g = f.get(aliceID, "/api/gateway/graph", 200)
	nodes, edges = index(t, g, "nodes"), index(t, g, "edges")
	if nodes[o] == nil || nodes[n] == nil || nodes[p] != nil || nodes["server:secret-db"] != nil {
		t.Fatalf("alice's nodes: %v", nodes)
	}
	if meta := nodes[n]["meta"].(obj); meta["endpoint_url"] != nil || meta["owner_email"] != nil || meta["mine"] != false {
		t.Fatalf("neighbour meta: %v", meta)
	}
	want(t, edges, "mcp:server:Ops>tool:Ops/get_metric", obj{"calls": 2.0, "errors": 0.0})
	if edges["mcp:"+n+">server:Ops"] != nil || edges["a2a:"+n+">"+p] != nil {
		t.Fatalf("alice sees the neighbour's edges: %v", edges)
	}
	// Bob sees both sides of calls to and from his agents, and none of alice's tools.
	edges = index(t, f.get(bobID, "/api/gateway/graph", 200), "edges")
	want(t, edges, "a2a:"+o+">"+n, obj{"calls": 5.0})
	want(t, edges, "a2a:"+n+">"+p, obj{"calls": 1.0})
	if edges["mcp:"+o+">server:Ops"] != nil || edges["llm:"+o+">"+gw] != nil || edges["declared:"+o+">server:jira"] != nil {
		t.Fatalf("bob sees alice's edges: %v", edges)
	}
}

func TestTraces(t *testing.T) {
	f := setup(t)
	list := f.get(adminID, "/api/gateway/traces?window=1h", 200)["traces"].([]any)
	if len(list) != 2 || list[0].(obj)["trace_id"] != trace2 {
		t.Fatalf("list: %v", list)
	}
	s := list[1].(obj)
	for k, v := range (obj{"trace_id": trace1, "spans": 4.0, "a2a_calls": 1.0, "tool_calls": 2.0, "llm_calls": 1.0, "proposals": 0.0, "errors": 0.0}) {
		if s[k] != v {
			t.Fatalf("summary %s = %v, want %v (%v)", k, s[k], v, s)
		}
	}
	// The LLM call started first.
	if s["root"].(obj)["kind"] != "llm" || len(s["agents"].([]any)) != 2 || s["duration_ms"].(float64) < 100_000 {
		t.Fatalf("summary: %v", s)
	}
	spans := f.get(adminID, "/api/gateway/traces/"+trace1, 200)["spans"].([]any)
	got := []string{}
	for _, v := range spans {
		got = append(got, v.(obj)["span_id"].(string))
	}
	if strings.Join(got, " ") != "c000000000000001 a000000000000001 e000000000000001 e000000000000002" {
		t.Fatalf("order: %v", got)
	}
	llm, a2a, tool := spans[0].(obj), spans[1].(obj), spans[2].(obj)
	if llm["tokens"] != 15.0 || llm["spend_usd"] != 0.5 || llm["target"] != "lab" || llm["parent_span_id"] != nil ||
		a2a["caller"] != "orchestrator" || a2a["target"] != "ops-agent" || a2a["status"] != "TASK_STATE_COMPLETED" || a2a["duration_ms"] != 100.0 ||
		tool["parent_span_id"] != a2a["span_id"] || tool["kind"] != "tool" {
		t.Fatalf("spans: %v", spans)
	}
	// Alice sees her spans and the call she made, not what the neighbour did.
	if n := len(f.get(aliceID, "/api/gateway/traces/"+trace1, 200)["spans"].([]any)); n != 3 {
		t.Fatalf("alice sees %d spans", n)
	}
	f.get(aliceID, "/api/gateway/traces/"+trace2, 404)
	if l := f.get(aliceID, "/api/gateway/traces?agent="+f.orchestrator, 200)["traces"].([]any); len(l) != 1 {
		t.Fatalf("alice's list: %v", l)
	}
	f.get(adminID, "/api/gateway/traces/nonsense", 404)
	f.get(adminID, "/api/gateway/traces?limit=0", 400)
}

// The profile MCP endpoints and the agent API carry the trace context.
func TestEndpointsAreTraced(t *testing.T) {
	e := testutil.New(t)
	for _, path := range []string{"/api/profiles/" + aliceID + "/mcp", "/api/mcp/" + aliceID, "/agent/v1/mcp"} {
		req, _ := http.NewRequest(http.MethodPost, e.URL(path), strings.NewReader(`{}`))
		req.Header.Set("traceparent", "00-"+trace1+"-00f067aa0ba902b7-01")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if h := resp.Header.Get("traceparent"); !strings.HasPrefix(h, "00-"+trace1+"-") {
			t.Errorf("%s: traceparent %q", path, h)
		}
	}
}
