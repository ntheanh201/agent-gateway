package aigw_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"mcp-relay/api/internal/aigw"
	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/testutil"
)

const (
	ownerID      = "11111111-1111-4111-8111-111111111111"
	adminID      = "22222222-2222-4222-8222-222222222222"
	apiKey       = "mcpr_testkey0123456789"
	serviceToken = "introspect-service-token"
	publicURL    = "http://aigw.public"
	labURL       = "http://aigw.lab"
	otherURL     = "http://aigw.other"
	masterKey    = "sk-master-secret-value"
)

type fixture struct {
	*testutil.Env
	t            *testing.T
	fake         *aigw.Fake            // the connection "lab"
	fakes        map[string]*aigw.Fake // by base URL
	profileID    string
	connectionID string
}

func setup(t *testing.T, enabled bool) *fixture {
	e := testutil.New(t)
	f := &fixture{Env: e, t: t, fake: &aigw.Fake{}}
	f.fakes = map[string]*aigw.Fake{labURL: f.fake, otherURL: {ModelList: []string{"other-model"}}}
	e.App.AIGW.NewProvider = func(_, baseURL, _ string) (aigw.Provider, error) {
		if fake, ok := f.fakes[baseURL]; ok {
			return fake, nil
		}
		return nil, fmt.Errorf("unknown AIGW %s", baseURL)
	}
	if enabled {
		cfg := *e.Config
		cfg.AIGWBaseURL, cfg.AIGWPublicBaseURL, cfg.AIGWMasterKey = labURL, publicURL, masterKey
		cfg.AIGWIntrospectToken = serviceToken
		if err := e.App.AIGW.Bootstrap(context.Background(), &cfg); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(e.App.AIGW.Stop) // runs before the database is dropped
	e.SeedUser(ownerID, "owner@example.com", "owner", "Owner")
	e.SeedUser(adminID, "admin@example.com", "admin", "Admin")
	e.GrantSuperAdmin(adminID)
	f.exec(`INSERT INTO api_keys (user_id, name, key_hash, scopes) VALUES ($1, 'personal', $2, '[]')`, ownerID, security.SHA256Hex(apiKey))
	f.profileID = f.value(`INSERT INTO profiles (name, user_id) VALUES ('ops', $1) RETURNING id::text`, ownerID)
	if enabled {
		f.connectionID = f.value(`SELECT id::text FROM aigw_connections WHERE name = 'default'`)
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

func (f *fixture) as(userID, method, path string, body any, want int) map[string]any {
	f.t.Helper()
	f.LoginAs(userID)
	resp, data := f.Do(method, path, body)
	if resp.StatusCode != want {
		f.t.Fatalf("%s %s: got %d want %d: %s", method, path, resp.StatusCode, want, data)
	}
	return testutil.JSON(f.t, data)
}

type obj = map[string]any

// agent registers an agent, sets its LLM access and approves it.
func (f *fixture) agent(name string) string {
	f.t.Helper()
	id := f.as(ownerID, "POST", "/api/agents", obj{"name": name, "profile_id": f.profileID}, 200)["id"].(string)
	llm := obj{"enabled": f.connectionID != "", "models": []string{"mock-small"}, "budget_usd": 10, "rpm": 20}
	if f.connectionID != "" {
		llm["connection_id"] = f.connectionID
	}
	f.as(ownerID, "PUT", "/api/agents/"+id+"/llm", llm, 200)
	f.as(adminID, "POST", "/api/agents/"+id+"/approve", nil, 200)
	return id
}

func (f *fixture) issue(id string) (secret, externalID string) {
	f.t.Helper()
	out := f.as(ownerID, "POST", "/api/agents/"+id+"/llm/key", nil, 200)
	secret = out["key"].(string)
	if !strings.HasPrefix(secret, "sk-") || out["public_base_url"] != publicURL || out["prefix"] == "" {
		f.t.Fatalf("issue: %v", out)
	}
	return secret, f.value(`SELECT external_id FROM agent_llm_keys WHERE agent_id = $1`, id)
}

func (f *fixture) state(id string) string {
	f.t.Helper()
	return f.value(`SELECT state FROM agent_llm_keys WHERE agent_id = $1`, id)
}

func (f *fixture) expectKey(id, externalID, state string, blocked bool) {
	f.t.Helper()
	k, ok := f.fake.Key(externalID)
	if !ok || k.Blocked != blocked || f.state(id) != state {
		f.t.Fatalf("key: exists=%v blocked=%v state=%s; want blocked=%v state=%s", ok, k.Blocked, f.state(id), blocked, state)
	}
}

func (f *fixture) audits(event string) string {
	f.t.Helper()
	return f.value(`SELECT count(*)::text FROM audit_logs WHERE event = $1`, event)
}

func (f *fixture) reconcile() { f.App.AIGW.ReconcileAll(context.Background()) }

func (f *fixture) kill(on bool) {
	f.t.Helper()
	f.as(adminID, "PUT", "/api/gateway/settings", obj{"kill_switch": on}, 200)
}

func TestIntegrationOff(t *testing.T) {
	f := setup(t, false)
	if s := f.as(ownerID, "GET", "/api/aigw/status", nil, 200); s["enabled"] != false || len(s["connections"].([]any)) != 0 {
		t.Fatalf("status: %v", s)
	}
	id := f.agent("offline")
	llm := f.as(ownerID, "GET", "/api/agents/"+id+"/llm", nil, 200)
	if llm["enabled"] != false || llm["connection_id"] != nil || llm["key"] != nil || llm["public_base_url"] != "" || llm["budget_usd"] != 10.0 || llm["budget_duration"] != "30d" {
		t.Fatalf("llm: %v", llm)
	}
	f.as(ownerID, "PUT", "/api/agents/"+id+"/llm", obj{"enabled": true}, 400) // needs a connection
	f.exec(`UPDATE agents SET llm_enabled = true WHERE id = $1`, id)
	if out := f.as(ownerID, "POST", "/api/agents/"+id+"/llm/key", nil, 409); out["error"] != "AIGW is not configured" {
		t.Fatalf("issue: %v", out)
	}
	f.as(ownerID, "POST", "/api/agents/"+id+"/suspend", nil, 200)
	f.as(ownerID, "POST", "/api/agents/"+id+"/resume", nil, 200)
	f.kill(true)
	f.kill(false)
	f.reconcile()
	agent := f.as(ownerID, "GET", "/api/agents/"+id, nil, 200)
	if s := agent["llm"].(obj); s["enabled"] != true || s["key_state"] != nil || s["requests_today"] != 0.0 {
		t.Fatalf("summary: %v", s)
	}
	f.as(ownerID, "POST", "/api/agents/"+id+"/revoke", nil, 200)
	if resp, _ := f.Do("POST", "/api/aigw/introspect", obj{"token": "agt_x"}); resp.StatusCode != 404 {
		t.Fatalf("introspect without a service token: %d", resp.StatusCode)
	}
}

func TestIssueAndRotate(t *testing.T) {
	f := setup(t, true)
	id := f.as(ownerID, "POST", "/api/agents", obj{"name": "bot", "profile_id": f.profileID}, 200)["id"].(string)
	path := "/api/agents/" + id + "/llm"
	issue := func(reason string) {
		t.Helper()
		if out := f.as(ownerID, "POST", path+"/key", nil, 409); !strings.Contains(out["error"].(string), reason) {
			t.Fatalf("want %q: %v", reason, out)
		}
	}
	issue("pending")
	f.as(adminID, "POST", "/api/agents/"+id+"/approve", nil, 200)
	issue("not enabled")
	f.as(adminID, "PUT", path, obj{"enabled": true}, 400)
	f.as(adminID, "PUT", path, obj{"enabled": true, "connection_id": f.connectionID}, 200)
	issue("at least one model")
	f.as(adminID, "PUT", path, obj{"models": []string{"gpt-nope"}}, 400)
	f.as(adminID, "PUT", path, obj{"budget_duration": "soon"}, 400)
	f.as(adminID, "PUT", path, obj{"rpm": 0}, 400)
	f.as(adminID, "PUT", path, obj{"models": []string{"mock-small"}}, 200)
	f.as(adminID, "POST", path+"/key", nil, 403) // only the owner receives a key
	f.LoginAs(ownerID)
	for _, p := range []string{path, path + "/key"} {
		method := "POST"
		if p == path {
			method = "PUT"
		}
		req, _ := http.NewRequest(method, f.URL(p), strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 403 {
			t.Fatalf("bearer %s: %v %v", p, resp.StatusCode, err)
		}
		resp.Body.Close()
	}

	secret, first := f.issue(id)
	f.expectKey(id, first, "active", false)
	k, _ := f.fake.Key(first)
	if k.Spec.Alias != "agent:bot" || k.Spec.Metadata["agent_id"] != id || k.Spec.Metadata["owner_email"] != "owner@example.com" ||
		k.Spec.Metadata["managed_by"] != "agent-gateway" {
		t.Fatalf("spec: %+v", k.Spec)
	}
	ops := len(f.fake.Ops())
	f.reconcile()
	f.reconcile()
	if len(f.fake.Ops()) != ops || f.audits("agent_llm_key_drift_repaired") != "0" {
		t.Fatalf("reconcile is not idempotent: %v", f.fake.Ops())
	}

	second, next := f.issue(id)
	if _, ok := f.fake.Key(first); ok || next == first || second == secret || len(f.fake.KeyIDs()) != 1 {
		t.Fatalf("rotate must delete the old key: %v", f.fake.KeyIDs())
	}
	if f.audits("agent_llm_key_issued") != "2" || f.audits("agent_llm_key_deleted") != "1" {
		t.Fatal("audit events")
	}
	for _, s := range []string{secret, second} {
		leaked := f.value(`SELECT count(*)::text FROM (
			SELECT details::text AS t FROM audit_logs UNION ALL SELECT k::text FROM agent_llm_keys k
			UNION ALL SELECT r::text FROM llm_retired_keys r UNION ALL SELECT a::text FROM agents a) x
			WHERE position($1 in t) > 0`, s)
		if leaked != "0" {
			t.Fatal("secret was stored")
		}
	}
	f.LoginAs(ownerID)
	if _, data := f.Do("GET", path, nil); strings.Contains(string(data), second) {
		t.Fatal("secret returned again")
	}
}

func TestLifecycle(t *testing.T) {
	f := setup(t, true)
	id, other := f.agent("one"), f.agent("two")
	_, key := f.issue(id)
	_, otherKey := f.issue(other)
	act := func(action string) { t.Helper(); f.as(adminID, "POST", "/api/agents/"+id+"/"+action, nil, 200) }

	act("suspend")
	f.expectKey(id, key, "blocked", true)
	f.expectKey(other, otherKey, "active", false)
	act("resume")
	f.expectKey(id, key, "active", false)

	act("suspend")
	f.kill(true)
	f.expectKey(id, key, "blocked", true)
	f.expectKey(other, otherKey, "blocked", true)
	if out := f.as(ownerID, "POST", "/api/agents/"+other+"/llm/key", nil, 409); !strings.Contains(out["error"].(string), "kill switch") {
		t.Fatalf("issue under kill switch: %v", out)
	}
	f.kill(false)
	f.expectKey(id, key, "blocked", true) // still suspended
	f.expectKey(other, otherKey, "active", false)
	act("resume")

	f.as(ownerID, "PUT", "/api/agents/"+id+"/llm", obj{"enabled": false}, 200)
	f.expectKey(id, key, "blocked", true)
	f.as(adminID, "PUT", "/api/agents/"+id+"/llm", obj{"enabled": true}, 200)
	f.expectKey(id, key, "active", false)

	// No models: blocked, and never sent as the empty (= every model) list.
	f.as(ownerID, "PUT", "/api/agents/"+id+"/llm", obj{"models": []string{}}, 200)
	f.expectKey(id, key, "blocked", true)
	if k, _ := f.fake.Key(key); len(k.Spec.Models) != 1 {
		t.Fatalf("empty model list pushed: %+v", k.Spec)
	}
	f.as(adminID, "PUT", "/api/agents/"+id+"/llm", obj{"models": []string{"mock-small", "mock-large"}, "budget_usd": nil}, 200)
	f.expectKey(id, key, "active", false)
	if k, _ := f.fake.Key(key); len(k.Spec.Models) != 2 || k.Spec.MaxBudgetUSD != nil || k.Spec.RPM == nil || *k.Spec.RPM != 20 {
		t.Fatalf("update: %+v", k.Spec)
	}
	// A rename reaches AIGW too.
	f.as(ownerID, "PUT", "/api/agents/"+id, obj{"name": "uno"}, 200)
	if k, _ := f.fake.Key(key); k.Spec.Alias != "agent:uno" {
		t.Fatalf("rename: %+v", k.Spec)
	}

	act("revoke")
	if _, ok := f.fake.Key(key); ok || f.state(id) != "deleted" {
		t.Fatalf("revoke: %v %s", f.fake.KeyIDs(), f.state(id))
	}
	f.reconcile()
	f.as(ownerID, "POST", "/api/agents/"+id+"/llm/key", nil, 409)
	f.as(ownerID, "PUT", "/api/agents/"+id+"/llm", obj{"enabled": false}, 409)
	for _, event := range []string{"blocked", "unblocked", "updated", "deleted"} {
		if f.audits("agent_llm_key_"+event) == "0" {
			t.Fatalf("missing audit %s", event)
		}
	}
	if f.audits("agent_llm_key_drift_repaired") != "0" {
		t.Fatal("changes of ours are not drift")
	}

	// A deleted agent (here through its profile) takes its AIGW key with it.
	f.exec(`DELETE FROM profiles WHERE id = $1`, f.profileID)
	f.reconcile()
	if len(f.fake.KeyIDs()) != 0 {
		t.Fatalf("orphaned keys: %v", f.fake.KeyIDs())
	}
}

func TestDrift(t *testing.T) {
	f := setup(t, true)
	id := f.agent("drifter")
	_, key := f.issue(id)
	f.as(ownerID, "POST", "/api/agents/"+id+"/suspend", nil, 200)

	f.fake.ForceBlocked(key, false)
	f.reconcile()
	f.expectKey(id, key, "blocked", true)
	if f.audits("agent_llm_key_drift_repaired") != "1" {
		t.Fatal("no drift audit")
	}
	k, _ := f.fake.Key(key)
	widened := k.Spec
	widened.Models = []string{"mock-large", "mock-small"}
	if err := f.fake.UpdateKey(context.Background(), key, widened); err != nil {
		t.Fatal(err)
	}
	f.reconcile()
	if k, _ = f.fake.Key(key); len(k.Spec.Models) != 1 || f.audits("agent_llm_key_drift_repaired") != "2" {
		t.Fatalf("limit drift: %+v", k.Spec)
	}

	f.fake.Drop(key)
	f.reconcile()
	llm := f.as(ownerID, "GET", "/api/agents/"+id+"/llm", nil, 200)["key"].(obj)
	if llm["state"] != "error" || llm["last_error"] != "key missing in AIGW, issue a new key" {
		t.Fatalf("missing key: %v", llm)
	}
	f.as(ownerID, "POST", "/api/agents/"+id+"/resume", nil, 200)
	_, fresh := f.issue(id)
	f.expectKey(id, fresh, "active", false)
}

// hanging answers nothing until the caller gives up.
type hanging struct{ *aigw.Fake }

func (h hanging) KeyState(ctx context.Context, _ string) (aigw.KeyState, error) {
	<-ctx.Done()
	return aigw.KeyState{}, ctx.Err()
}

func TestAIGWDown(t *testing.T) {
	f := setup(t, true)
	id := f.agent("unlucky")
	_, key := f.issue(id)
	f.fake.SetErr(fmt.Errorf("connection refused"))

	start := time.Now()
	f.as(adminID, "POST", "/api/agents/"+id+"/suspend", nil, 200)
	llm := f.as(ownerID, "GET", "/api/agents/"+id+"/llm", nil, 200)["key"].(obj)
	if llm["state"] != "error" || !strings.Contains(llm["last_error"].(string), "connection refused") {
		t.Fatalf("down: %v", llm)
	}
	s := f.as(ownerID, "GET", "/api/aigw/status", nil, 200)
	if c := s["connections"].([]any)[0].(obj); s["enabled"] != true || c["reachable"] != false || c["error"] == "" {
		t.Fatalf("status: %v", s)
	}
	f.kill(true)
	f.kill(false)
	f.as(adminID, "POST", "/api/agents/"+id+"/resume", nil, 200)
	f.as(ownerID, "POST", "/api/agents/"+id+"/llm/key", nil, 502)
	f.as(ownerID, "PUT", "/api/agents/"+id+"/llm", obj{"models": []string{"mock-small", "mock-large"}}, 502)
	f.as(ownerID, "PUT", "/api/agents/"+id+"/llm", obj{"enabled": false}, 200) // narrowing always works
	f.as(adminID, "POST", "/api/agents/"+id+"/revoke", nil, 200)
	if time.Since(start) > 10*time.Second || f.state(id) != "error" {
		t.Fatalf("slow or wrong state: %s %s", time.Since(start), f.state(id))
	}
	f.fake.SetErr(nil)
	f.reconcile()
	if _, ok := f.fake.Key(key); ok || f.state(id) != "deleted" {
		t.Fatalf("revoke retried: %s", f.state(id))
	}

	slow := f.agent("slow")
	f.issue(slow)
	f.fakes["http://aigw.hanging"] = f.fake
	f.App.AIGW.NewProvider = func(_, _, _ string) (aigw.Provider, error) { return hanging{f.fake}, nil }
	f.exec(`UPDATE aigw_connections SET updated_at = now()`) // drop the cached adapter
	f.App.AIGW.Wait = 200 * time.Millisecond
	start = time.Now()
	f.as(adminID, "POST", "/api/agents/"+slow+"/suspend", nil, 200)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("response waited %s for a hanging AIGW", elapsed)
	}
	f.App.AIGW.Stop() // waits for the background reconcile, which times out
	if f.state(slow) != "error" {
		t.Fatalf("hanging: %s", f.state(slow))
	}
}

func TestWideningNeedsApproval(t *testing.T) {
	f := setup(t, true)
	id := f.agent("greedy")
	_, key := f.issue(id)
	path := "/api/agents/" + id
	status := func() string { t.Helper(); return f.value(`SELECT status FROM agents WHERE id = $1`, id) }

	f.as(ownerID, "PUT", path+"/llm", obj{"budget_usd": 5, "rpm": 10, "tpm": 1000}, 200)
	if status() != "active" {
		t.Fatal("narrowing keeps the approval")
	}
	f.as(adminID, "PUT", path+"/llm", obj{"budget_usd": 50, "models": []string{"mock-small", "mock-large"}}, 200)
	if status() != "active" {
		t.Fatal("admin edits keep the status")
	}
	for _, change := range []obj{
		{"budget_usd": 60}, {"budget_usd": nil}, {"rpm": 11}, {"tpm": nil}, {"budget_duration": "1d"},
	} {
		f.as(adminID, "PUT", path+"/llm", obj{"budget_usd": 50, "rpm": 10, "tpm": 1000, "budget_duration": "30d"}, 200)
		f.as(ownerID, "PUT", path+"/llm", change, 200)
		if status() != "pending" {
			t.Fatalf("%v must need approval", change)
		}
		f.expectKey(id, key, "blocked", true)
		f.as(adminID, "POST", path+"/approve", nil, 200)
		f.expectKey(id, key, "active", false)
	}
	// A suspended agent cannot be widened and then resumed by its owner.
	f.as(adminID, "PUT", path+"/llm", obj{"models": []string{"mock-small"}}, 200)
	f.as(ownerID, "POST", path+"/suspend", nil, 200)
	f.as(ownerID, "PUT", path+"/llm", obj{"models": []string{"mock-small", "mock-large"}}, 200)
	f.as(ownerID, "POST", path+"/resume", nil, 409)
	f.expectKey(id, key, "blocked", true)
}

func (f *fixture) introspect(authorization, token string, want int) obj {
	f.t.Helper()
	req, _ := http.NewRequest("POST", f.URL("/api/aigw/introspect"), strings.NewReader(`{"token":"`+token+`"}`))
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	f.LoginAs(adminID)
	resp, err := f.Client.Do(req) // carries an admin session cookie, which must not count
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		f.t.Fatalf("introspect: got %d want %d: %s", resp.StatusCode, want, data)
	}
	return testutil.JSON(f.t, data)
}

func TestIntrospect(t *testing.T) {
	f := setup(t, true)
	id := f.agent("caller")
	created := f.as(ownerID, "POST", "/api/agents/"+id+"/keys", nil, 200)
	token, keyID := created["key"].(string), created["id"].(string)
	service := "Bearer " + serviceToken

	for _, bad := range []string{"", "Bearer wrong", serviceToken, "Bearer " + token, "Bearer " + apiKey} {
		f.introspect(bad, token, 401)
	}
	got := f.introspect(service, token, 200)
	if got["active"] != true || got["agent_id"] != id || got["agent_name"] != "caller" || got["owner_email"] != "owner@example.com" ||
		got["status"] != "active" || got["budget_usd"] != 10.0 || got["budget_duration"] != "30d" || got["rpm"] != 20.0 ||
		got["tpm"] != nil || got["profile_id"] != f.profileID || fmt.Sprint(got["models"]) != "[mock-small]" {
		t.Fatalf("identity: %v", got)
	}
	inactive := func(token, why string) {
		t.Helper()
		if out := f.introspect(service, token, 200); out["active"] != false || len(out) != 1 {
			t.Fatalf("%s: %v", why, out)
		}
	}
	inactive("agt_unknown", "unknown")
	inactive(apiKey, "personal key")
	inactive("", "empty")
	f.kill(true)
	inactive(token, "kill switch")
	f.kill(false)
	f.as(ownerID, "POST", "/api/agents/"+id+"/suspend", nil, 200)
	inactive(token, "suspended")
	f.as(ownerID, "POST", "/api/agents/"+id+"/resume", nil, 200)
	f.as(ownerID, "PUT", "/api/agents/"+id+"/llm", obj{"enabled": false}, 200)
	inactive(token, "llm disabled")
	f.as(adminID, "PUT", "/api/agents/"+id+"/llm", obj{"enabled": true}, 200)
	f.introspect(service, token, 200)
	f.as(ownerID, "DELETE", "/api/agents/"+id+"/keys/"+keyID, nil, 200)
	inactive(token, "revoked key")
}

func TestUsage(t *testing.T) {
	f := setup(t, true)
	id := f.agent("spender")
	_, key := f.issue(id)
	now := time.Now().UTC()
	f.fake.AddCall(key, aigw.Call{RequestID: "r1", Model: "mock-small", Status: "success", PromptTokens: 10, CompletionTokens: 5, SpendUSD: 0.25, StartedAt: now, DurationMS: 12})
	f.fake.AddCall(key, aigw.Call{RequestID: "r2", Model: "mock-small", Status: "failure", PromptTokens: 1, StartedAt: now})
	f.reconcile()
	f.reconcile()
	f.fake.AddCall(key, aigw.Call{RequestID: "r1", Model: "mock-small", Status: "success", PromptTokens: 10, CompletionTokens: 5, StartedAt: now})
	f.reconcile()

	llm := f.as(ownerID, "GET", "/api/agents/"+id+"/llm", nil, 200)
	usage, calls := llm["usage"].(obj), llm["recent_calls"].([]any)
	if usage["requests_today"] != 2.0 || usage["tokens_today"] != 16.0 || usage["spend_today_usd"] != 0.25 ||
		usage["spend_period_usd"] != 0.25 || len(calls) != 2 {
		t.Fatalf("usage: %v %v", usage, calls)
	}
	list := f.as(ownerID, "GET", "/api/agents", nil, 200)["agents"].([]any)
	if s := list[0].(obj)["llm"].(obj); s["key_state"] != "active" || s["requests_today"] != 2.0 || s["spend_today_usd"] != 0.25 {
		t.Fatalf("summary: %v", s)
	}
	// An agent with LLM calls only still has its row; scoping follows ownership.
	for _, user := range []string{ownerID, adminID} {
		rows := f.as(user, "GET", "/api/gateway/stats", nil, 200)["by_agent"].([]any)
		if len(rows) != 1 {
			t.Fatalf("by_agent: %v", rows)
		}
		if row := rows[0].(obj); row["agent_id"] != id || row["calls"] != 0.0 || row["llm_requests"] != 2.0 ||
			row["llm_tokens"] != 16.0 || row["llm_spend_usd"] != 0.25 {
			t.Fatalf("row: %v", row)
		}
	}
	f.exec(`INSERT INTO gateway_events (agent_id, user_id, profile_id, tool_name, risk, decision, findings) VALUES ($1, $2, $3, 't', 'read', 'allowed', '[]')`, id, ownerID, f.profileID)
	rows := f.as(ownerID, "GET", "/api/gateway/stats", nil, 200)["by_agent"].([]any)
	if row := rows[0].(obj); len(rows) != 1 || row["calls"] != 1.0 || row["llm_requests"] != 2.0 {
		t.Fatalf("merged: %v", rows)
	}

	// Usage of a key is still collected when it is rotated or revoked.
	f.fake.AddCall(key, aigw.Call{RequestID: "r3", Status: "success", StartedAt: time.Now().UTC(),
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", ParentSpanID: "00f067aa0ba902b7"})
	_, next := f.issue(id)
	f.fake.AddCall(next, aigw.Call{RequestID: "r4", Status: "success", StartedAt: time.Now().UTC()})
	f.as(ownerID, "POST", "/api/agents/"+id+"/revoke", nil, 200)
	if n := f.value(`SELECT count(*)::text FROM llm_calls WHERE agent_id = $1`, id); n != "4" {
		t.Fatalf("calls kept: %s", n)
	}
	// The trace context the agent sent to the AIGW is kept; other calls have none.
	if v := f.value(`SELECT trace_id || ' ' || parent_span_id || ' ' || length(span_id)::text FROM llm_calls WHERE request_id = 'r3'`); v != "4bf92f3577b34da6a3ce929d0e0e4736 00f067aa0ba902b7 16" {
		t.Fatalf("trace of r3: %s", v)
	}
	if n := f.value(`SELECT count(*)::text FROM llm_calls WHERE trace_id IS NULL AND span_id IS NULL AND parent_span_id IS NULL`); n != "3" {
		t.Fatalf("untraced calls: %s", n)
	}
}
