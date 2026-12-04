package gateway_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"mcp-relay/api/internal/profilemcp"
	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/testutil"
)

const (
	ownerID    = "11111111-1111-4111-8111-111111111111"
	strangerID = "22222222-2222-4222-8222-222222222222"
)

type upstream struct {
	*httptest.Server
	mu    sync.Mutex
	calls []string
}

func (u *upstream) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.calls)
}

func newUpstream(t *testing.T) *upstream {
	u := &upstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg map[string]any
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &msg)
		var result any
		switch msg["method"] {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "get_metric"}, {"name": "restart_service"}, {"name": "wipe"}}}
		case "tools/call":
			params, _ := msg["params"].(map[string]any)
			args, _ := json.Marshal(params["arguments"])
			name, _ := params["name"].(string)
			u.mu.Lock()
			u.calls = append(u.calls, name+" "+string(args))
			u.mu.Unlock()
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "done " + name}}, "isError": false}
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": result})
	}))
	t.Cleanup(u.Close)
	return u
}

type fixture struct {
	*testutil.Env
	t                   *testing.T
	up                  *upstream
	profileID, serverID string
}

func setup(t *testing.T) *fixture {
	e := testutil.New(t)
	f := &fixture{Env: e, t: t, up: newUpstream(t)}
	e.SeedUser(ownerID, "owner@example.com", "owner", "Owner")
	e.SeedUser(strangerID, "other@example.com", "other", "Other")
	ctx := context.Background()
	_, err := e.DB.Exec(ctx, `INSERT INTO api_keys (user_id, name, key_hash, scopes) VALUES ($1, 'agent', $2, '[]')`,
		ownerID, security.SHA256Hex(apiKey))
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(e.DB.QueryRow(ctx, `INSERT INTO profiles (name, user_id) VALUES ('default', $1) RETURNING id`, ownerID).Scan(&f.profileID))
	must(e.DB.QueryRow(ctx, `
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status, tools_metadata)
		VALUES ('Ops', $1, 'http', 'none', '{}', '{}', '[]', $2, 'published',
		        '{"tools":[{"name":"ops_get_metric","annotations":{"readOnlyHint":true}},{"name":"ops_restart_service","annotations":{"destructiveHint":true}},{"name":"ops_wipe"}]}')
		RETURNING id`, f.up.URL, ownerID).Scan(&f.serverID))
	_, err = e.DB.Exec(ctx, `
		INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
		VALUES ($1, $2, 'ops', '{}', 'active',
		        '[{"name":"get_metric","enabled":true},{"name":"restart_service","enabled":true},{"name":"wipe","enabled":true}]')`,
		f.profileID, f.serverID)
	must(err)
	_, err = e.DB.Exec(ctx, `INSERT INTO tool_policies (server_id, tool_name, risk, effect_template) VALUES
		($1, 'wipe', 'blocked', NULL), ($1, 'restart_service', 'destructive', 'Restart service {{arg.service_id}}')`, f.serverID)
	must(err)
	return f
}

const apiKey = "mcpr_testkey0123456789"

// rpc calls the profile JSON-RPC endpoint the way an agent with the owner's API
// key does.
func (f *fixture) rpc(method string, params any) map[string]any {
	f.t.Helper()
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest(http.MethodPost, f.URL("/api/profiles/"+f.profileID+"/mcp"), strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		f.t.Fatalf("rpc %s: %d %s", method, resp.StatusCode, body)
	}
	result, ok := testutil.JSON(f.t, body)["result"].(map[string]any)
	if !ok {
		f.t.Fatalf("rpc %s: %s", method, body)
	}
	return result
}

func (f *fixture) propose(service string) map[string]any {
	f.t.Helper()
	result := f.rpc("tools/call", map[string]any{"name": "ops_restart_service", "arguments": map[string]any{"service_id": service}})
	structured, ok := result["structuredContent"].(map[string]any)
	if !ok || result["isError"] != false {
		f.t.Fatalf("expected a proposal result: %v", result)
	}
	return structured["proposal"].(map[string]any)
}

func (f *fixture) scalar(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.DB.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestGateFlow(t *testing.T) {
	f := setup(t)
	f.LoginAs(ownerID)

	tools := f.rpc("tools/list", nil)["tools"].([]any)
	if len(tools) != 2 {
		t.Fatalf("blocked tool must be hidden: %v", tools)
	}
	for _, raw := range tools {
		if desc := raw.(map[string]any)["description"].(string); !strings.Contains(desc, "[gateway risk: ") {
			t.Fatalf("missing risk suffix: %s", desc)
		}
	}

	f.rpc("tools/call", map[string]any{"name": "ops_get_metric", "arguments": map[string]any{}})
	if f.up.count() != 1 {
		t.Fatal("read must reach upstream")
	}
	if r := f.rpc("tools/call", map[string]any{"name": "ops_wipe"}); r["isError"] != true {
		t.Fatalf("blocked tool must error: %v", r)
	}

	p := f.propose("svc-0123")
	id := p["id"].(string)
	if p["effect"] != "Restart service svc-0123" || p["state"] != "pending" || p["effect_generic"] != false {
		t.Fatalf("proposal: %v", p)
	}
	if p["approval_url"] != f.Config.CORSOrigin+"/approvals/"+id {
		t.Fatalf("approval url: %v", p["approval_url"])
	}
	if again := f.propose("svc-0123"); again["id"] != id {
		t.Fatal("identical pending call must be deduplicated")
	}
	if other := f.propose("svc-0999"); other["id"] == id {
		t.Fatal("different arguments need their own proposal")
	}
	if f.up.count() != 1 {
		t.Fatal("proposals must not reach upstream")
	}

	// Bearer credentials cannot decide, even next to a valid session cookie.
	for _, token := range []string{apiKey, "some-oauth-token"} {
		req, _ := http.NewRequest(http.MethodPost, f.URL("/api/gateway/proposals/"+id+"/approve"), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := f.Client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "approval_requires_human_session") {
			t.Fatalf("bearer approve: %d %s", resp.StatusCode, body)
		}
	}

	// Another ordinary user can neither see nor approve it.
	f.LoginAs(strangerID)
	if resp, _ := f.Do(http.MethodPost, "/api/gateway/proposals/"+id+"/approve", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("stranger approve: %d", resp.StatusCode)
	}

	f.LoginAs(ownerID)
	resp, body := f.Do(http.MethodPost, "/api/gateway/proposals/"+id+"/approve", nil)
	done := testutil.JSON(t, body)
	if resp.StatusCode != http.StatusOK || done["state"] != "executed" || done["executed_at"] == nil || done["result"] == nil {
		t.Fatalf("approve: %d %s", resp.StatusCode, body)
	}
	if f.up.count() != 2 || f.up.calls[1] != `restart_service {"service_id":"svc-0123"}` {
		t.Fatalf("upstream calls: %v", f.up.calls)
	}
	for _, action := range []string{"approve", "reject"} {
		if resp, body := f.Do(http.MethodPost, "/api/gateway/proposals/"+id+"/"+action, nil); resp.StatusCode != http.StatusConflict {
			t.Fatalf("second %s: %d %s", action, resp.StatusCode, body)
		}
	}
	if f.up.count() != 2 {
		t.Fatal("a proposal must execute once")
	}

	// Rejected and expired proposals never run.
	rejected := f.propose("A")["id"].(string)
	if _, body := f.Do(http.MethodPost, "/api/gateway/proposals/"+rejected+"/reject", nil); testutil.JSON(t, body)["state"] != "rejected" {
		t.Fatalf("reject: %s", body)
	}
	expired := f.propose("B")["id"].(string)
	if _, err := f.DB.Exec(context.Background(), `UPDATE proposals SET expires_at = now() - interval '1s' WHERE id = $1`, expired); err != nil {
		t.Fatal(err)
	}
	if resp, body := f.Do(http.MethodPost, "/api/gateway/proposals/"+expired+"/approve", nil); resp.StatusCode != http.StatusConflict || testutil.JSON(t, body)["state"] != "expired" {
		t.Fatalf("expired approve: %d %s", resp.StatusCode, body)
	}
	if fresh := f.propose("B")["id"]; fresh == expired {
		t.Fatal("an expired proposal must not be reused")
	}
	if f.up.count() != 2 {
		t.Fatalf("upstream calls: %v", f.up.calls)
	}

	_, body = f.Do(http.MethodGet, "/api/gateway/proposals?state=all", nil)
	if n := len(testutil.JSON(t, body)["proposals"].([]any)); n != 5 {
		t.Fatalf("list all: %d %s", n, body)
	}

	// The task runner path is gated too.
	text, err := profilemcp.NewExecutor(f.DB, f.Config, f.App.Log).CallTool(context.Background(),
		f.profileID, ownerID, "ops_restart_service", json.RawMessage(`{"service_id":"T"}`))
	if err != nil || !strings.HasPrefix(text, "Approval required (risk: destructive).") || f.up.count() != 2 {
		t.Fatalf("executor: %q %v", text, err)
	}

	for query, want := range map[string]int{
		`SELECT count(*) FROM gateway_events WHERE decision = 'allowed' AND client = 'apikey:mcpr_testke'`:  1,
		`SELECT count(*) FROM gateway_events WHERE decision = 'blocked'`:                                    1,
		`SELECT count(*) FROM gateway_events WHERE decision = 'executed' AND client = 'apikey:mcpr_testke'`: 1,
		`SELECT count(*) FROM gateway_events WHERE decision = 'proposal' AND client = 'task'`:               1,
		`SELECT count(*) FROM audit_logs WHERE event = 'proposal_created'`:                                  6,
		`SELECT count(*) FROM audit_logs WHERE event = 'proposal_approved'`:                                 1,
		`SELECT count(*) FROM audit_logs WHERE event = 'proposal_rejected'`:                                 1,
		`SELECT count(*) FROM audit_logs WHERE event = 'proposal_executed'`:                                 1,
	} {
		if got := f.scalar(query); got != want {
			t.Errorf("%s = %d, want %d", query, got, want)
		}
	}
}

func TestPolicyAPI(t *testing.T) {
	f := setup(t)
	f.LoginAs(ownerID)
	path := "/api/gateway/policies/" + f.serverID + "/ops_get_metric"
	if resp, _ := f.Do(http.MethodPut, path, map[string]any{"risk": "write"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("put without manage-registry: %d", resp.StatusCode)
	}
	f.GrantSuperAdmin(ownerID)
	if resp, body := f.Do(http.MethodPut, path, map[string]any{"risk": "write", "effect_template": "Read {{x}}"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("put: %d %s", resp.StatusCode, body)
	}
	_, body := f.Do(http.MethodGet, "/api/gateway/policies?server_id="+f.serverID, nil)
	got := map[string]string{}
	for _, raw := range testutil.JSON(t, body)["policies"].([]any) {
		p := raw.(map[string]any)
		got[p["tool_name"].(string)] = p["risk"].(string) + "/" + p["source"].(string)
	}
	if got["get_metric"] != "write/policy" || got["wipe"] != "blocked/policy" || len(got) != 3 {
		t.Fatalf("policies: %v", got)
	}
}
