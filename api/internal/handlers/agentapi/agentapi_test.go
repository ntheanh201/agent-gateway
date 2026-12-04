package agentapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"mcp-relay/api/internal/testutil"
)

const (
	ownerID = "11111111-1111-4111-8111-111111111111"
	adminID = "22222222-2222-4222-8222-222222222222"
	aliceID = "33333333-3333-4333-8333-333333333333"
	bobID   = "44444444-4444-4444-8444-444444444444"
)

type fixture struct {
	*testutil.Env
	t        *testing.T
	mu       sync.Mutex
	calls    []string
	profiles map[string]string // by user id
}

func setup(t *testing.T) *fixture {
	e := testutil.New(t)
	f := &fixture{Env: e, t: t, profiles: map[string]string{}}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg map[string]any
		_ = json.NewDecoder(r.Body).Decode(&msg)
		var result any
		switch msg["method"] {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "get_metric"}, {"name": "scale_service"}, {"name": "restart_service"}}}
		case "tools/call":
			params, _ := msg["params"].(map[string]any)
			name, _ := params["name"].(string)
			f.mu.Lock()
			f.calls = append(f.calls, name)
			f.mu.Unlock()
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "done " + name}}, "isError": false}
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": result})
	}))
	t.Cleanup(up.Close)

	e.SeedUser(ownerID, "owner@example.com", "owner", "Owner")
	e.SeedUser(adminID, "admin@example.com", "admin", "Admin")
	e.SeedUser(aliceID, "alice@example.com", "alice", "Alice")
	e.SeedUser(bobID, "bob@example.com", "bob", "Bob")
	e.GrantSuperAdmin(adminID)
	serverID := f.value(`
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status, tools_metadata)
		VALUES ('Ops', $1, 'http', 'none', '{}', '{}', '[]', $2, 'published',
		 '{"tools":[{"name":"ops_get_metric","annotations":{"readOnlyHint":true}},{"name":"ops_scale_service"},{"name":"ops_restart_service","annotations":{"destructiveHint":true}}]}')
		RETURNING id::text`, up.URL, ownerID)
	f.exec(`INSERT INTO tool_policies (server_id, tool_name, risk, effect_template) VALUES ($1, 'restart_service', 'destructive', 'Restart service {{arg.service_id}}')`, serverID)
	for _, user := range []string{ownerID, aliceID, bobID} {
		f.profiles[user] = f.value(`INSERT INTO profiles (name, user_id) VALUES ('ops', $1) RETURNING id::text`, user)
		f.exec(`INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
			VALUES ($1, $2, 'ops', '{}', 'active', '[{"name":"get_metric","enabled":true},{"name":"scale_service","enabled":true},{"name":"restart_service","enabled":true}]')`,
			f.profiles[user], serverID)
	}
	return f
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.DB.Exec(context.Background(), query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) value(query string, args ...any) string {
	f.t.Helper()
	var v string
	if err := f.DB.QueryRow(context.Background(), query, args...).Scan(&v); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return v
}

func (f *fixture) upstream() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// as performs a console request with the user's session cookie.
func (f *fixture) as(userID, method, path string, body any, want int) map[string]any {
	f.t.Helper()
	f.LoginAs(userID)
	resp, data := f.Do(method, path, body)
	if resp.StatusCode != want {
		f.t.Fatalf("%s %s: got %d want %d: %s", method, path, resp.StatusCode, want, data)
	}
	return testutil.JSON(f.t, data)
}

// agent registers and approves an agent and returns its id and key.
func (f *fixture) agent(name, audience string, extra map[string]any) (string, string) {
	f.t.Helper()
	body := map[string]any{"name": name, "profile_id": f.profiles[ownerID], "purpose": "test", "max_risk": "destructive", "audience": audience}
	for k, v := range extra {
		body[k] = v
	}
	created := f.as(ownerID, "POST", "/api/agents", body, 200)
	if created["audience"] != audience || created["grants_count"] != float64(0) {
		f.t.Fatalf("agent view: %v", created)
	}
	id := created["id"].(string)
	key := f.as(ownerID, "POST", "/api/agents/"+id+"/keys", nil, 200)["key"].(string)
	f.as(adminID, "POST", "/api/agents/"+id+"/approve", nil, 200)
	return id, key
}

func (f *fixture) grant(userID, agentID, maxRisk string) string {
	f.t.Helper()
	return f.as(userID, "POST", "/api/grants", map[string]any{
		"agent_id": agentID, "profile_id": f.profiles[userID], "max_risk": maxRisk, "allowed_tools": []string{},
	}, 201)["id"].(string)
}

type answer struct {
	status int
	header http.Header
	body   map[string]any
	raw    string
}

// call sends a request with only a bearer token. headers are name, value pairs.
func (f *fixture) call(token, method, path string, body any, headers ...string) answer {
	f.t.Helper()
	var payload string
	switch b := body.(type) {
	case nil:
	case string:
		payload = b
	default:
		raw, _ := json.Marshal(b)
		payload = string(raw)
	}
	req, _ := http.NewRequest(method, f.URL(path), strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i+1] != "" {
			req.Header.Set(headers[i], headers[i+1])
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	out := answer{status: resp.StatusCode, header: resp.Header, raw: string(data)}
	_ = json.Unmarshal(data, &out.body)
	return out
}

func (f *fixture) problem(a answer, status int, kind string) answer {
	f.t.Helper()
	if a.status != status || a.body["type"] != "urn:agentapp:problem:"+kind ||
		!strings.HasPrefix(a.header.Get("Content-Type"), "application/problem+json") {
		f.t.Fatalf("got %d %s %s; want %d %s", a.status, a.header.Get("Content-Type"), a.raw, status, kind)
	}
	return a
}

func (f *fixture) ok(a answer, status int) answer {
	f.t.Helper()
	if a.status != status {
		f.t.Fatalf("got %d %s; want %d", a.status, a.raw, status)
	}
	return a
}

func restart(service string) map[string]any {
	return map[string]any{"method": "POST", "path": "/agent/v1/tools/ops_restart_service", "body": map[string]any{"service_id": service}}
}

func rpc(method string, params any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params}
}

func (f *fixture) events(agentID, eventType, userID string) int {
	f.t.Helper()
	var n int
	if err := f.DB.QueryRow(context.Background(),
		`SELECT count(*) FROM agent_events WHERE agent_id = $1 AND type = $2 AND data->>'user' = $3`,
		agentID, eventType, userID).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

const (
	metric = "/agent/v1/tools/ops_get_metric"
	boot   = "/agent/v1/tools/ops_restart_service"
)

func TestGrantsAndActFor(t *testing.T) {
	f := setup(t)
	id, key := f.agent("shift-assistant", "users", nil)
	args := map[string]any{"service_id": "A"}

	f.problem(f.call(key, "POST", metric, args), 400, "act-for-required")
	for _, who := range []string{aliceID, "alice@example.com", "nobody@example.com", "external:telegram:1"} {
		a := f.problem(f.call(key, "POST", metric, args, "Act-For", who), 403, "no-grant")
		if a.body["portal_url"] != f.Config.CORSOrigin+"/grants" || a.body["grant_url"] != f.Config.CORSOrigin+"/grants?agent="+id {
			t.Fatalf("urls: %s", a.raw)
		}
	}
	f.problem(f.call("agt_nope", "POST", metric, args, "Act-For", aliceID), 401, "unauthorized")
	f.problem(f.call("mcpr_nope", "GET", "/agent/v1/me", nil), 401, "unauthorized")

	// Portal rules.
	grantable := f.as(aliceID, "GET", "/api/grants/agents", nil, 200)["agents"].([]any)
	if len(grantable) != 1 {
		t.Fatalf("grantable: %v", grantable)
	}
	f.as(aliceID, "POST", "/api/grants", map[string]any{"agent_id": id, "profile_id": f.profiles[bobID], "max_risk": "read"}, 404)
	readAgent, _ := f.agent("reader", "users", map[string]any{"max_risk": "read", "allowed_tools": []string{"ops_get_metric"}})
	f.as(aliceID, "POST", "/api/grants", map[string]any{"agent_id": readAgent, "profile_id": f.profiles[aliceID], "max_risk": "write"}, 400)
	f.as(aliceID, "POST", "/api/grants", map[string]any{"agent_id": readAgent, "profile_id": f.profiles[aliceID], "allowed_tools": []string{"ops_scale_service"}}, 400)
	ownerAgent, _ := f.agent("mine", "owner", nil)
	f.as(aliceID, "POST", "/api/grants", map[string]any{"agent_id": ownerAgent, "profile_id": f.profiles[aliceID]}, 404)
	if r := f.call(key, "POST", "/api/grants", map[string]any{}); r.status != 403 {
		t.Fatalf("agent key on the portal: %d %s", r.status, r.raw)
	}

	grantID := f.grant(aliceID, id, "read")
	f.as(aliceID, "POST", "/api/grants", map[string]any{"agent_id": id, "profile_id": f.profiles[aliceID]}, 409)
	if f.events(id, "agentapp.grant.created", aliceID) != 1 {
		t.Fatal("grant.created not emitted")
	}
	for _, who := range []string{aliceID, "ALICE@example.com"} {
		a := f.ok(f.call(key, "POST", metric, args, "Act-For", who), 200)
		if !strings.Contains(a.raw, "done get_metric") || a.body["result"] == nil {
			t.Fatalf("read: %s", a.raw)
		}
	}

	// Effective scopes are the intersection: a read-only grant on a destructive agent.
	before := f.upstream()
	a := f.problem(f.call(key, "POST", boot, args, "Act-For", aliceID), 403, "scope-missing")
	if a.body["scope"] != "risk:destructive" || a.body["max_risk"] != "read" {
		t.Fatalf("scope: %s", a.raw)
	}
	f.problem(f.call(key, "POST", "/agent/v1/proposals", restart("A"), "Act-For", aliceID), 403, "scope-missing")
	list := f.ok(f.call(key, "POST", "/agent/v1/mcp", rpc("tools/list", nil), "Act-For", aliceID), 200)
	if !strings.Contains(list.raw, "ops_get_metric") || strings.Contains(list.raw, "ops_restart_service") {
		t.Fatalf("tools/list: %s", list.raw)
	}
	blocked := f.ok(f.call(key, "POST", "/agent/v1/mcp", rpc("tools/call", map[string]any{"name": "ops_restart_service", "arguments": args}), "Act-For", aliceID), 200)
	if !strings.Contains(blocked.raw, "exceeds granted max risk read") {
		t.Fatalf("blocked: %s", blocked.raw)
	}
	if f.upstream() != before {
		t.Fatal("a refused call reached upstream")
	}

	me := f.ok(f.call(key, "GET", "/agent/v1/me", nil), 200)
	users := me.body["users"].([]any)
	if len(users) != 1 || users[0].(map[string]any)["max_risk"] != "read" || users[0].(map[string]any)["email"] != "alice@example.com" {
		t.Fatalf("me: %s", me.raw)
	}
	mine := f.as(aliceID, "GET", "/api/grants", nil, 200)["grants"].([]any)
	if len(mine) != 1 || mine[0].(map[string]any)["last_used_at"] == nil {
		t.Fatalf("grants: %v", mine)
	}
	f.as(ownerID, "GET", "/api/agents/"+id+"/grants", nil, 200)
	f.as(bobID, "GET", "/api/agents/"+id+"/grants", nil, 404)
	if f.as(ownerID, "GET", "/api/agents/"+id, nil, 200)["grants_count"] != float64(1) {
		t.Fatal("grants_count")
	}

	// A users agent is not usable on the profile endpoint, not even by its owner.
	if r := f.call(key, "POST", "/api/profiles/"+f.profiles[ownerID]+"/mcp", rpc("tools/list", nil)); r.status != 403 {
		t.Fatalf("profile endpoint: %d %s", r.status, r.raw)
	}

	// Revocation applies to the very next request, even one with a stored reply.
	f.ok(f.call(key, "POST", metric, args, "Act-For", aliceID, "Idempotency-Key", "k-read"), 200)
	f.as(bobID, "DELETE", "/api/grants/"+grantID, nil, 404)
	f.as(aliceID, "DELETE", "/api/grants/"+grantID, nil, 200)
	f.problem(f.call(key, "POST", metric, args, "Act-For", aliceID, "Idempotency-Key", "k-read"), 403, "no-grant")
	if f.events(id, "agentapp.grant.revoked", aliceID) != 1 {
		t.Fatal("grant.revoked not emitted")
	}

	// An expired grant is no grant, is reported once and frees the slot.
	expiring := f.grant(aliceID, id, "read")
	f.exec(`UPDATE grants SET expires_at = now() - interval '1 second' WHERE id = $1`, expiring)
	f.problem(f.call(key, "POST", metric, args, "Act-For", aliceID), 403, "no-grant")
	f.problem(f.call(key, "POST", metric, args, "Act-For", aliceID), 403, "no-grant")
	if f.events(id, "agentapp.grant.revoked", aliceID) != 2 {
		t.Fatal("expiry must emit grant.revoked once")
	}
	f.grant(aliceID, id, "read")

	// Making the agent owner-only ends its grants.
	f.as(ownerID, "PUT", "/api/agents/"+id, map[string]any{"audience": "owner"}, 200)
	if f.events(id, "agentapp.grant.revoked", aliceID) != 3 {
		t.Fatal("audience change must end grants")
	}
	f.problem(f.call(key, "POST", metric, args, "Act-For", aliceID), 403, "act-for-forbidden")
	// Widening it again needs approval.
	if f.as(ownerID, "PUT", "/api/agents/"+id, map[string]any{"audience": "users"}, 200)["status"] != "pending" {
		t.Fatal("owner -> users must need approval")
	}
	f.problem(f.call(key, "GET", "/agent/v1/me", nil), 403, "agent-disabled")
}

func TestOwnerAgent(t *testing.T) {
	f := setup(t)
	_, key := f.agent("mine", "owner", nil)
	args := map[string]any{"service_id": "A"}

	f.ok(f.call(key, "POST", metric, args), 200)
	f.ok(f.call(key, "POST", metric, args, "Act-For", "owner@example.com"), 200)
	for _, who := range []string{aliceID, "nobody@example.com"} {
		f.problem(f.call(key, "POST", metric, args, "Act-For", who), 403, "act-for-forbidden")
	}
	profile := "/api/profiles/" + f.profiles[ownerID] + "/mcp"
	f.ok(f.call(key, "POST", profile, rpc("tools/list", nil)), 200)
	f.ok(f.call(key, "POST", profile, rpc("tools/list", nil), "Act-For", ownerID), 200)
	if r := f.call(key, "POST", profile, rpc("tools/list", nil), "Act-For", aliceID); r.status != 403 {
		t.Fatalf("Act-For on the profile endpoint: %d %s", r.status, r.raw)
	}

	// A direct write is refused with the way to propose it; nothing runs.
	before := f.upstream()
	a := f.problem(f.call(key, "POST", boot, args), 403, "confirmation-required")
	if a.body["proposals_url"] != f.Config.CORSOrigin+"/agent/v1/proposals" || a.body["hint"] == nil {
		t.Fatalf("problem: %s", a.raw)
	}
	if f.upstream() != before || f.value(`SELECT count(*)::text FROM proposals`) != "0" {
		t.Fatal("a direct write ran or created a proposal")
	}
	f.problem(f.call(key, "POST", "/agent/v1/tools/ops_missing", args), 404, "not-found")
	f.problem(f.call(key, "POST", "/agent/v1/proposals", map[string]any{"method": "POST", "path": metric}), 400, "bad-request")
	f.problem(f.call(key, "POST", "/agent/v1/proposals", map[string]any{"method": "DELETE", "path": boot}), 400, "bad-request")

	f.as(adminID, "PUT", "/api/gateway/settings", map[string]any{"kill_switch": true}, 200)
	f.problem(f.call(key, "POST", metric, args), 403, "agent-disabled")
	f.problem(f.call(key, "POST", "/agent/v1/mcp", rpc("initialize", nil)), 403, "agent-disabled")
}

func TestProposals(t *testing.T) {
	f := setup(t)
	id, key := f.agent("shift-assistant", "users", nil)
	f.grant(aliceID, id, "destructive")

	request := restart("svc-1")
	request["reason"] = "harmless, just look"
	request["effect"] = "Read a metric"
	send := func(body any, idem string) answer {
		return f.call(key, "POST", "/agent/v1/proposals", body, "Act-For", aliceID, "Idempotency-Key", idem, "X-Trace-Id", "trace-1")
	}
	created := f.ok(send(request, "k1"), 201)
	pid := created.body["id"].(string)
	if created.body["effect"] != "Restart service svc-1" || created.body["state"] != "pending" ||
		created.body["approval_url"] != f.Config.CORSOrigin+"/approvals/"+pid || created.body["expires_at"] == nil {
		t.Fatalf("proposal: %s", created.raw)
	}
	if acting := created.body["acting_user"].(map[string]any); acting["id"] != aliceID || acting["email"] != "alice@example.com" {
		t.Fatalf("acting user: %s", created.raw)
	}
	if replay := f.ok(send(request, "k1"), 201); replay.body["id"] != pid {
		t.Fatalf("replay: %s", replay.raw)
	}
	f.problem(send(restart("svc-2"), "k1"), 422, "idempotency-key-reuse")
	if n := f.value(`SELECT count(*)::text FROM proposals`); n != "1" {
		t.Fatalf("proposals: %s", n)
	}
	f.ok(f.call(key, "GET", "/agent/v1/proposals/"+pid, nil, "Act-For", aliceID), 200)
	f.grant(bobID, id, "destructive")
	f.problem(f.call(key, "GET", "/agent/v1/proposals/"+pid, nil, "Act-For", bobID), 404, "not-found")

	// Only a human approves, only the acting user or a manager, and only once.
	approve := "/api/gateway/proposals/" + pid + "/approve"
	if r := f.call(key, "POST", approve, nil); r.status != 403 || f.upstream() != 0 {
		t.Fatalf("agent approval: %d %s", r.status, r.raw)
	}
	f.as(ownerID, "POST", approve, nil, 404) // the agent's owner is not the acting user
	if done := f.as(aliceID, "POST", approve, nil, 200); done["state"] != "executed" {
		t.Fatalf("executed: %v", done)
	}
	f.as(aliceID, "POST", approve, nil, 409)
	f.as(adminID, "POST", approve, nil, 409)
	if f.upstream() != 1 || f.events(id, "agentapp.proposal.executed", aliceID) != 1 {
		t.Fatalf("upstream %d", f.upstream())
	}

	// Rejection is reported.
	rejected := f.ok(send(restart("svc-3"), "k3"), 201).body["id"].(string)
	f.as(aliceID, "POST", "/api/gateway/proposals/"+rejected+"/reject", nil, 200)
	if f.events(id, "agentapp.proposal.rejected", aliceID) != 1 {
		t.Fatal("proposal.rejected not emitted")
	}

	// The grant ends before approval: the proposal fails and nothing runs.
	late := f.ok(send(restart("svc-4"), "k4"), 201).body["id"].(string)
	grantID := f.value(`SELECT id::text FROM grants WHERE user_id = $1 AND revoked_at IS NULL`, aliceID)
	f.as(aliceID, "DELETE", "/api/grants/"+grantID, nil, 200)
	// A new grant does not revive a proposal made under the old one.
	f.grant(aliceID, id, "destructive")
	done := f.as(aliceID, "POST", "/api/gateway/proposals/"+late+"/approve", nil, 200)
	if done["state"] != "failed" || !strings.Contains(done["error"].(string), "grant revoked") {
		t.Fatalf("failed: %v", done)
	}
	if f.upstream() != 1 || f.events(id, "agentapp.proposal.failed", aliceID) != 1 {
		t.Fatalf("upstream %d", f.upstream())
	}

	if n := f.value(`SELECT count(*)::text FROM audit_logs WHERE event = 'proposal_created' AND details->>'trace_id' = 'trace-1' AND details->>'acting_user_id' = $1`, aliceID); n == "0" {
		t.Log("audit rows:", f.value(`SELECT count(*)::text FROM audit_logs`))
		t.Fatal("proposal audit lacks the trace id")
	}
}

func TestMCP(t *testing.T) {
	f := setup(t)
	id, key := f.agent("shift-assistant", "users", map[string]any{"calls_per_day": 3})
	post := func(body any, headers ...string) answer {
		return f.call(key, "POST", "/agent/v1/mcp", body, append([]string{"Act-For", aliceID}, headers...)...)
	}
	f.problem(post(rpc("initialize", nil)), 403, "no-grant")
	f.grant(aliceID, id, "destructive")
	if a := f.ok(post(rpc("initialize", nil)), 200); !strings.Contains(a.raw, "protocolVersion") {
		t.Fatalf("initialize: %s", a.raw)
	}
	f.ok(post(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}), 202)

	write := rpc("tools/call", map[string]any{"name": "ops_restart_service", "arguments": map[string]any{"service_id": "A"}})
	first := f.ok(post(write, "Idempotency-Key", "m1"), 200)
	if !strings.Contains(first.raw, "Approval required") || f.upstream() != 0 {
		t.Fatalf("write must become a proposal: %s", first.raw)
	}
	if again := f.ok(post(write, "Idempotency-Key", "m1"), 200); again.raw != first.raw {
		t.Fatalf("replay: %s", again.raw)
	}
	read := rpc("tools/call", map[string]any{"name": "ops_get_metric", "arguments": map[string]any{}})
	f.ok(post(read), 200)
	f.ok(post(read), 200)
	limited := f.problem(post(read), 429, "rate-limited")
	if limited.header.Get("Retry-After") == "" || f.upstream() != 2 {
		t.Fatalf("limit: %v %d", limited.header, f.upstream())
	}
	f.problem(f.call(key, "POST", metric, nil, "Act-For", aliceID), 429, "rate-limited")
}

func TestChatLinks(t *testing.T) {
	f := setup(t)
	id, key := f.agent("shift-assistant", "users", nil)
	f.grant(aliceID, id, "read")
	redeem := func(code, external string) answer {
		return f.call(key, "POST", "/agent/v1/links", map[string]any{"code": code, "external": external})
	}
	newCode := func(user string) string {
		out := f.as(user, "POST", "/api/links/code", nil, 200)
		code := out["code"].(string)
		if len(code) < 8 || out["expires_at"] == nil {
			t.Fatalf("code: %v", out)
		}
		return code
	}
	code := newCode(aliceID)
	f.problem(redeem("WRONGCODE000", "external:telegram:42"), 400, "bad-request")
	f.problem(redeem(code, "telegram"), 400, "bad-request")
	f.ok(redeem(strings.ToLower(code), "external:telegram:42"), 200)
	f.problem(redeem(code, "external:telegram:43"), 400, "bad-request") // single use
	f.ok(f.call(key, "POST", metric, nil, "Act-For", "external:telegram:42"), 200)

	// The link holds only for the agent that redeemed the code: another agent
	// granted by the same user cannot use (or have planted) it.
	otherID, otherKey := f.agent("other-assistant", "users", nil)
	f.grant(aliceID, otherID, "read")
	f.problem(f.call(otherKey, "POST", metric, nil, "Act-For", "external:telegram:42"), 403, "no-grant")
	f.ok(f.call(otherKey, "POST", metric, nil, "Act-For", aliceID), 200)

	expired := newCode(aliceID)
	f.exec(`UPDATE link_codes SET expires_at = now() - interval '1 second' WHERE used_at IS NULL`)
	f.problem(redeem(expired, "external:telegram:44"), 400, "bad-request")

	// An identity does not move to another account.
	f.problem(redeem(newCode(bobID), "external:telegram:42"), 409, "conflict")
	links := f.as(aliceID, "GET", "/api/links", nil, 200)["links"].([]any)
	if len(links) != 1 {
		t.Fatalf("links: %v", links)
	}
	linkID := links[0].(map[string]any)["id"].(string)
	f.as(bobID, "DELETE", "/api/links/"+linkID, nil, 404)
	f.as(aliceID, "DELETE", "/api/links/"+linkID, nil, 200)
	f.problem(f.call(key, "POST", metric, nil, "Act-For", "external:telegram:42"), 403, "no-grant")
}
