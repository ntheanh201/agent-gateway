package policies_test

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
)

type fixture struct {
	*testutil.Env
	t  *testing.T
	mu sync.Mutex
	n  int // upstream tool calls

	profileID, serverID, agentID, key string
}

func setup(t *testing.T) *fixture {
	f := &fixture{Env: testutil.New(t), t: t}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg map[string]any
		_ = json.NewDecoder(r.Body).Decode(&msg)
		var result any
		switch msg["method"] {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "get_metric"}, {"name": "scale_service"}}}
		case "tools/call":
			f.mu.Lock()
			f.n++
			f.mu.Unlock()
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "done"}}, "isError": false}
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": result})
	}))
	t.Cleanup(up.Close)

	f.SeedUser(ownerID, "owner@example.com", "owner", "Owner")
	f.SeedUser(adminID, "admin@example.com", "admin", "Admin")
	f.GrantSuperAdmin(adminID)
	f.serverID = f.value(`
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status, tools_metadata)
		VALUES ('Ops', $1, 'http', 'none', '{}', '{}', '[]', $2, 'published',
		 '{"tools":[{"name":"ops_get_metric","description":"Read metrics","annotations":{"readOnlyHint":true}},{"name":"ops_scale_service"}]}')
		RETURNING id::text`, up.URL, ownerID)
	f.profileID = f.value(`INSERT INTO profiles (name, user_id) VALUES ('ops', $1) RETURNING id::text`, ownerID)
	f.value(`INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
		VALUES ($1, $2, 'ops', '{}', 'active', '[{"name":"get_metric","enabled":true},{"name":"scale_service","enabled":true}]') RETURNING id::text`,
		f.profileID, f.serverID)
	f.agentID = f.as(ownerID, "POST", "/api/agents", map[string]any{"name": "triage", "profile_id": f.profileID, "purpose": "test", "max_risk": "destructive"}, 200)["id"].(string)
	f.key = f.as(ownerID, "POST", "/api/agents/"+f.agentID+"/keys", nil, 200)["key"].(string)
	f.as(adminID, "POST", "/api/agents/"+f.agentID+"/approve", nil, 200)
	return f
}

func (f *fixture) value(query string, args ...any) string {
	f.t.Helper()
	var v string
	if err := f.DB.QueryRow(context.Background(), query, args...).Scan(&v); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return v
}

func (f *fixture) upstream() int { f.mu.Lock(); defer f.mu.Unlock(); return f.n }

func (f *fixture) as(userID, method, path string, body any, want int) map[string]any {
	f.t.Helper()
	f.LoginAs(userID)
	resp, data := f.Do(method, path, body)
	if resp.StatusCode != want {
		f.t.Fatalf("%s %s: got %d want %d: %s", method, path, resp.StatusCode, want, data)
	}
	if want == 204 {
		return nil
	}
	return testutil.JSON(f.t, data)
}

// agentCall calls the agent API with the agent key.
func (f *fixture) agentCall(path string, body any, want int) string {
	f.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", f.URL(path), strings.NewReader(string(raw)))
	req.Header.Set("Authorization", "Bearer "+f.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		f.t.Fatalf("%s: got %d want %d: %s", path, resp.StatusCode, want, data)
	}
	return string(data)
}

func (f *fixture) read(region string, want int) string {
	f.t.Helper()
	return f.agentCall("/agent/v1/tools/ops_get_metric", map[string]any{"region": region}, want)
}

func (f *fixture) policy(name, effect, condition string, extra ...map[string]any) map[string]any {
	body := map[string]any{"name": name, "scope": "global", "effect": effect, "condition": condition}
	for _, m := range extra {
		for k, v := range m {
			body[k] = v
		}
	}
	return body
}

func (f *fixture) create(userID string, body map[string]any, want int) map[string]any {
	f.t.Helper()
	return f.as(userID, "POST", "/api/policies", body, want)
}

func (f *fixture) lastEvent() (decision, policyName, effect, audit string) {
	f.t.Helper()
	if err := f.DB.QueryRow(context.Background(), `
		SELECT decision, COALESCE(policy_name, ''), COALESCE(policy_effect, ''), COALESCE(policy_audit::text, '')
		  FROM gateway_events ORDER BY id DESC LIMIT 1`).Scan(&decision, &policyName, &effect, &audit); err != nil {
		f.t.Fatal(err)
	}
	return
}

func TestValidationAndPermissions(t *testing.T) {
	f := setup(t)
	bad := f.create(adminID, f.policy("bad", "deny", "tool.name =="), 400)
	if bad["error"] != "invalid_condition" || bad["line"] != float64(1) || bad["column"].(float64) < 1 {
		t.Fatalf("compile error: %v", bad)
	}
	f.create(adminID, f.policy("x", "maybe", "true"), 400)
	f.create(adminID, f.policy("x", "require_approval", "true", map[string]any{"applies_to": "a2a"}), 400)
	f.create(adminID, f.policy("x", "deny", "true", map[string]any{"scope": "agent"}), 400)

	// The owner is not a registry manager.
	f.create(ownerID, f.policy("global", "deny", "true"), 403)
	mine := map[string]any{"scope": "agent", "scope_id": f.agentID}
	f.create(ownerID, f.policy("loosen", "allow", "true", mine), 403)
	own := f.create(ownerID, f.policy("own", "deny", `args.region == "HCM"`, mine), 201)
	if own["can_edit"] != true || own["applies_to"] != "all" || own["scope_name"] != "triage" {
		t.Fatalf("view: %v", own)
	}
	f.create(adminID, f.policy("own", "deny", "true"), 409)
	global := f.create(adminID, f.policy("global", "deny", `args.region == "DN"`), 201)
	f.as(ownerID, "DELETE", "/api/policies/"+global["id"].(string), nil, 403)
	f.as(ownerID, "PUT", "/api/policies/"+global["id"].(string), f.policy("global", "deny", "false", mine), 403)
	// What a manager wrote on the owner's agent stays.
	imposed := f.create(adminID, f.policy("imposed", "deny", "false", mine), 201)
	f.as(ownerID, "DELETE", "/api/policies/"+imposed["id"].(string), nil, 403)
	f.as(ownerID, "DELETE", "/api/policies/"+own["id"].(string), nil, 204)

	// Bearer credentials may not change policies.
	req, _ := http.NewRequest("POST", f.URL("/api/policies"), strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+f.key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 403 {
		t.Fatalf("bearer: %v %v", resp, err)
	}
	resp.Body.Close()
	f.as(ownerID, "PUT", "/api/gateway/settings", map[string]any{"policy_default": "deny"}, 403)
	f.as(adminID, "PUT", "/api/gateway/settings", map[string]any{"policy_default": "open"}, 400)
}

func TestEnforcement(t *testing.T) {
	f := setup(t)
	f.read("prod", 200)

	// Log only: recorded, never enforced.
	dry := f.create(adminID, f.policy("dry-prod", "deny", `args.region == "prod"`, map[string]any{"mode": "audit"}), 201)
	f.read("prod", 200)
	decision, name, effect, audit := f.lastEvent()
	if decision != "allowed" || name != "" || effect != "" || !strings.Contains(audit, "dry-prod") || !strings.Contains(audit, `"deny"`) {
		t.Fatalf("audit: %s %s %s %s", decision, name, effect, audit)
	}
	hits := f.as(adminID, "GET", "/api/policies/"+dry["id"].(string)+"/hits", nil, 200)["hits"].([]any)
	if len(hits) != 1 || hits[0].(map[string]any)["mode"] != "audit" || hits[0].(map[string]any)["effect"] != "deny" {
		t.Fatalf("hits: %v", hits)
	}

	// Default deny.
	if s := f.as(adminID, "PUT", "/api/gateway/settings", map[string]any{"policy_default": "deny"}, 200); s["policy_default"] != "deny" {
		t.Fatalf("settings: %v", s)
	}
	before := f.upstream()
	if body := f.read("prod", 403); !strings.Contains(body, "default deny") || f.upstream() != before {
		t.Fatalf("default deny: %s", body)
	}
	if decision, _, effect, _ := f.lastEvent(); decision != "blocked" || effect != "deny" {
		t.Fatalf("event: %s %s", decision, effect)
	}
	f.create(adminID, f.policy("ops-tools", "allow", `tool.name.startsWith("ops_") && tool.server == "Ops"`), 201)
	f.read("prod", 200)
	if _, name, effect, _ := f.lastEvent(); name != "ops-tools" || effect != "allow" {
		t.Fatalf("allow: %s %s", name, effect)
	}

	// A parameter rule.
	f.create(adminID, f.policy("no-hcm", "deny", `has(args.region) && args.region == "HCM"`), 201)
	before = f.upstream()
	if body := f.read("HCM", 403); !strings.Contains(body, "no-hcm") || f.upstream() != before {
		t.Fatalf("parameter rule: %s", body)
	}

	// An allow does not skip the risk rules.
	f.agentCall("/agent/v1/tools/ops_scale_service", map[string]any{"region": "prod"}, 403)

	// A read that needs approval becomes a proposal.
	f.create(adminID, f.policy("dn-approval", "require_approval", `tool.description == "Read metrics" && args.region == "DN"`), 201)
	before = f.upstream()
	body := f.read("DN", 403)
	if !strings.Contains(body, "confirmation-required") || !strings.Contains(body, `"proposal"`) || f.upstream() != before {
		t.Fatalf("require approval: %s", body)
	}
	if decision, name, effect, _ := f.lastEvent(); decision != "proposal" || name != "dn-approval" || effect != "require_approval" {
		t.Fatalf("event: %s %s %s", decision, name, effect)
	}
	var created struct {
		ID   string `json:"id"`
		Risk string `json:"risk"`
	}
	raw := f.agentCall("/agent/v1/proposals", map[string]any{"method": "POST", "path": "/agent/v1/tools/ops_get_metric", "body": map[string]any{"region": "DN"}}, 201)
	if json.Unmarshal([]byte(raw), &created) != nil || created.Risk != "read" {
		t.Fatalf("proposal: %s", raw)
	}
	done := f.as(ownerID, "POST", "/api/gateway/proposals/"+created.ID+"/approve", nil, 200)
	if done["state"] != "executed" || f.upstream() != before+1 {
		t.Fatalf("approve: %v", done)
	}

	// A deny added while a proposal waits stops its execution.
	raw = f.agentCall("/agent/v1/proposals", map[string]any{"method": "POST", "path": "/agent/v1/tools/ops_get_metric", "body": map[string]any{"region": "DN", "n": 2}}, 201)
	_ = json.Unmarshal([]byte(raw), &created)
	f.create(adminID, f.policy("freeze", "deny", `args.region == "DN"`), 201)
	blocked := f.as(ownerID, "POST", "/api/gateway/proposals/"+created.ID+"/approve", nil, 409)
	if !strings.Contains(blocked["reason"].(string), "freeze") || f.upstream() != before+1 {
		t.Fatalf("late deny: %v", blocked)
	}

	events := f.as(adminID, "GET", "/api/gateway/events?limit=1", nil, 200)["events"].([]any)
	if _, ok := events[0].(map[string]any)["policy_audit"].([]any); !ok {
		t.Fatalf("events: %v", events[0])
	}
}

func TestDryRun(t *testing.T) {
	f := setup(t)
	f.create(adminID, f.policy("agent-read", "require_approval",
		`agent.name == "triage" && user.email == "owner@example.com" && tool.risk == "read" && tool.server == "Ops" && args.count > 10`), 201)
	body := map[string]any{"agent_id": f.agentID, "tool": "ops_get_metric", "args": map[string]any{"count": 11}}
	out := f.as(ownerID, "POST", "/api/policies/test", body, 200)
	if d := out["decision"].(map[string]any); d["effect"] != "require_approval" || d["policy_name"] != "agent-read" || len(d["matched"].([]any)) != 1 {
		t.Fatalf("test: %v", out)
	}
	body["draft"] = map[string]any{"scope": "agent", "scope_id": f.agentID, "effect": "deny", "condition": "args.count > 5"}
	out = f.as(ownerID, "POST", "/api/policies/test", body, 200)
	if d := out["decision"].(map[string]any); d["effect"] != "deny" || d["policy_id"] != "draft" {
		t.Fatalf("draft: %v", out)
	}
	raw := map[string]any{"input": map[string]any{"kind": "tool", "agent": map[string]any{"name": "triage"}}}
	f.as(ownerID, "POST", "/api/policies/test", raw, 403)
	f.as(adminID, "POST", "/api/policies/test", raw, 200)
	if n := f.value(`SELECT count(*)::text FROM gateway_events`); n != "0" || f.upstream() != 0 {
		t.Fatal("a test ran or recorded something")
	}
}
