package agents_test

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/testutil"
)

const (
	ownerID = "11111111-1111-4111-8111-111111111111"
	adminID = "22222222-2222-4222-8222-222222222222"
	apiKey  = "mcpr_testkey0123456789"
)

type fixture struct {
	*testutil.Env
	t                         *testing.T
	calls                     atomic.Int32
	profileID, otherProfileID string
}

func setup(t *testing.T) *fixture {
	e := testutil.New(t)
	f := &fixture{Env: e, t: t}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg map[string]any
		_ = json.NewDecoder(r.Body).Decode(&msg)
		var result any
		switch msg["method"] {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "get_metric"}, {"name": "get_log"}, {"name": "scale_service"}, {"name": "restart_service"}}}
		case "tools/call":
			f.calls.Add(1)
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "done"}}, "isError": false}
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
	e.GrantSuperAdmin(adminID)
	f.exec(`INSERT INTO api_keys (user_id, name, key_hash, scopes) VALUES ($1, 'personal', $2, '[]')`, ownerID, security.SHA256Hex(apiKey))
	f.profileID = f.value(`INSERT INTO profiles (name, user_id) VALUES ('ops', $1) RETURNING id::text`, ownerID)
	f.otherProfileID = f.value(`INSERT INTO profiles (name, user_id) VALUES ('other', $1) RETURNING id::text`, ownerID)
	serverID := f.value(`
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status, tools_metadata)
		VALUES ('Ops', $1, 'http', 'none', '{}', '{}', '[]', $2, 'published',
		 '{"tools":[{"name":"ops_get_metric","annotations":{"readOnlyHint":true}},{"name":"ops_get_log","annotations":{"readOnlyHint":true}},{"name":"ops_scale_service"},{"name":"ops_restart_service","annotations":{"destructiveHint":true}}]}')
		RETURNING id::text`, up.URL, ownerID)
	f.exec(`INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
		VALUES ($1, $2, 'ops', '{}', 'active', '[{"name":"get_metric","enabled":true},{"name":"get_log","enabled":true},{"name":"scale_service","enabled":true},{"name":"restart_service","enabled":true}]')`,
		f.profileID, serverID)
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
		f.t.Fatal(err)
	}
	return v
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

// agent registers an agent on the main profile, optionally approves it and
// returns its id and a key.
func (f *fixture) agent(name string, approve bool, extra map[string]any) (string, string) {
	f.t.Helper()
	body := map[string]any{"name": name, "profile_id": f.profileID, "purpose": "test"}
	for k, v := range extra {
		body[k] = v
	}
	created := f.as(ownerID, "POST", "/api/agents", body, 200)
	id := created["id"].(string)
	if created["status"] != "pending" {
		f.t.Fatalf("new agent must be pending: %v", created)
	}
	key := f.as(ownerID, "POST", "/api/agents/"+id+"/keys", nil, 200)["key"].(string)
	if !strings.HasPrefix(key, "agt_") || len(key) < 40 {
		f.t.Fatalf("key: %s", key)
	}
	if approve {
		f.as(adminID, "POST", "/api/agents/"+id+"/approve", nil, 200)
	}
	return id, key
}

// bearer sends a request with only a bearer token (no cookies).
func (f *fixture) bearer(token, method, path, body string) (*http.Response, string) {
	f.t.Helper()
	req, _ := http.NewRequest(method, f.URL(path), strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, string(data)
}

func (f *fixture) mcp(token, profileID, method string, params any) (*http.Response, string) {
	f.t.Helper()
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	return f.bearer(token, "POST", "/api/profiles/"+profileID+"/mcp", string(payload))
}

func (f *fixture) expect(token, profileID, method string, params any, status int, contains string) string {
	f.t.Helper()
	resp, body := f.mcp(token, profileID, method, params)
	if resp.StatusCode != status || !strings.Contains(body, contains) {
		f.t.Fatalf("%s: got %d %s; want %d containing %q", method, resp.StatusCode, body, status, contains)
	}
	return body
}

func call(tool string, args ...string) map[string]any {
	service := "A"
	if len(args) > 0 {
		service = args[0]
	}
	return map[string]any{"name": tool, "arguments": map[string]any{"service_id": service}}
}

func TestKeyAuthAndLifecycle(t *testing.T) {
	f := setup(t)
	id, key := f.agent("ops-bot", false, nil)

	for _, method := range []string{"initialize", "tools/list", "tools/call"} {
		f.expect(key, f.profileID, method, call("ops_get_metric"), 403, "agent is pending approval")
	}
	f.as(ownerID, "POST", "/api/agents/"+id+"/resume", nil, 409)
	f.as(ownerID, "POST", "/api/agents/"+id+"/approve", nil, 403)
	f.as(adminID, "POST", "/api/agents/"+id+"/approve", nil, 200)
	f.expect(key, f.profileID, "initialize", nil, 200, "protocolVersion")
	f.expect(key, f.profileID, "tools/call", call("ops_get_metric"), 200, "done")
	f.expect(key, f.otherProfileID, "initialize", nil, 403, "not allowed to use this profile")
	f.expect("agt_nope", f.profileID, "initialize", nil, 401, "Invalid or expired agent key")

	// Streamable routes accept the key under the same rules.
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize"}`
	for _, prefix := range []string{"/api/mcp/", "/api/api/mcp/"} {
		if resp, body := f.bearer(key, "POST", prefix+f.profileID, init); resp.StatusCode != 200 {
			t.Fatalf("stream %s: %d %s", prefix, resp.StatusCode, body)
		}
		if resp, body := f.bearer(key, "POST", prefix+f.otherProfileID, init); resp.StatusCode != 403 {
			t.Fatalf("stream other profile %s: %d %s", prefix, resp.StatusCode, body)
		}
	}

	// Nowhere else.
	for _, path := range []string{"/api/agents", "/api/gateway/proposals", "/api/gateway/settings", "/api/users/me", "/api/api-keys"} {
		if resp, body := f.bearer(key, "GET", path, ""); resp.StatusCode != 401 {
			t.Fatalf("agent key on %s: %d %s", path, resp.StatusCode, body)
		}
	}
	for _, token := range []string{key, apiKey} {
		for _, path := range []string{"/api/agents", "/api/agents/" + id + "/approve", "/api/agents/" + id + "/keys"} {
			if resp, body := f.bearer(token, "POST", path, "{}"); resp.StatusCode != 403 || !strings.Contains(body, "requires_human_session") {
				t.Fatalf("bearer on %s: %d %s", path, resp.StatusCode, body)
			}
		}
		if resp, _ := f.bearer(token, "PUT", "/api/gateway/settings", `{"kill_switch":false}`); resp.StatusCode != 403 {
			t.Fatalf("bearer settings: %d", resp.StatusCode)
		}
	}

	// Rotation: two active keys at most; a revoked one stops working.
	second := f.as(ownerID, "POST", "/api/agents/"+id+"/keys", nil, 200)
	f.as(ownerID, "POST", "/api/agents/"+id+"/keys", nil, 409)
	f.as(adminID, "POST", "/api/agents/"+id+"/keys", nil, 403)
	f.as(ownerID, "DELETE", "/api/agents/"+id+"/keys/"+second["id"].(string), nil, 200)
	f.expect(second["key"].(string), f.profileID, "initialize", nil, 401, "agent key")

	f.as(ownerID, "POST", "/api/agents/"+id+"/suspend", nil, 200)
	f.expect(key, f.profileID, "tools/call", call("ops_get_metric"), 403, "agent is suspended")
	f.as(ownerID, "POST", "/api/agents/"+id+"/resume", nil, 200)
	f.expect(key, f.profileID, "initialize", nil, 200, "protocolVersion")

	// The owner raising max_risk needs approval again; lowering does not.
	if v := f.as(ownerID, "PUT", "/api/agents/"+id, map[string]any{"max_risk": "read"}, 200); v["status"] != "active" {
		t.Fatalf("lowering: %v", v)
	}
	if v := f.as(ownerID, "PUT", "/api/agents/"+id, map[string]any{"max_risk": "destructive"}, 200); v["status"] != "pending" || v["approved_at"] != nil {
		t.Fatalf("raising: %v", v)
	}
	f.expect(key, f.profileID, "initialize", nil, 403, "pending")

	f.as(ownerID, "POST", "/api/agents/"+id+"/revoke", nil, 200)
	f.expect(key, f.profileID, "initialize", nil, 403, "agent is revoked")
	f.as(adminID, "POST", "/api/agents/"+id+"/approve", nil, 409)
	f.as(ownerID, "POST", "/api/agents/"+id+"/keys", nil, 409)
	if n := f.value(`SELECT count(*)::text FROM audit_logs WHERE event LIKE 'agent\_%'`); n == "0" {
		t.Fatal("no audit events")
	}
}

func TestPolicyAndProposals(t *testing.T) {
	f := setup(t)
	id, key := f.agent("writer", true, map[string]any{
		"max_risk": "write", "allowed_tools": []string{"ops_get_metric", "ops_scale_service", "ops_restart_service"},
	})

	body := f.expect(key, f.profileID, "tools/list", nil, 200, "ops_get_metric")
	if !strings.Contains(body, "ops_scale_service") || strings.Contains(body, "ops_get_log") || strings.Contains(body, "ops_restart_service") {
		t.Fatalf("filtered list: %s", body)
	}
	if body := f.expect(apiKey, f.profileID, "tools/list", nil, 200, "ops_get_log"); !strings.Contains(body, "ops_restart_service") {
		t.Fatalf("personal key list: %s", body)
	}

	f.expect(key, f.profileID, "tools/call", call("ops_restart_service"), 200, "exceeds agent max risk write")
	f.expect(key, f.profileID, "tools/call", call("ops_get_log"), 200, "allowed tools")
	if f.calls.Load() != 0 {
		t.Fatal("blocked calls reached upstream")
	}
	finding := f.value(`SELECT findings::text FROM gateway_events WHERE agent_id = $1 AND decision = 'blocked' AND tool_name = 'ops_restart_service'`, id)
	if !strings.Contains(finding, `"policy"`) || !strings.Contains(finding, "exceeds agent max risk write") {
		t.Fatalf("finding: %s", finding)
	}

	f.expect(key, f.profileID, "tools/call", call("ops_scale_service"), 200, `"agent_name":"writer"`)
	proposal := f.value(`SELECT id::text FROM proposals WHERE agent_id = $1`, id)
	if resp, body := f.bearer(key, "POST", "/api/gateway/proposals/"+proposal+"/approve", ""); resp.StatusCode != 403 {
		t.Fatalf("agent approving: %d %s", resp.StatusCode, body)
	}
	// Not runnable while suspended; stays pending.
	f.as(ownerID, "POST", "/api/agents/"+id+"/suspend", nil, 200)
	if v := f.as(ownerID, "POST", "/api/gateway/proposals/"+proposal+"/approve", nil, 409); v["error"] != "execution_blocked" {
		t.Fatalf("suspended approve: %v", v)
	}
	f.as(ownerID, "POST", "/api/agents/"+id+"/resume", nil, 200)
	done := f.as(ownerID, "POST", "/api/gateway/proposals/"+proposal+"/approve", nil, 200)
	if done["state"] != "executed" || done["agent_id"] != id || done["agent_name"] != "writer" || f.calls.Load() != 1 {
		t.Fatalf("executed: %v", done)
	}
	if n := f.value(`SELECT count(*)::text FROM gateway_events WHERE proposal_id = $1 AND agent_id = $2`, proposal, id); n != "2" {
		t.Fatalf("proposal events with agent: %s", n)
	}
	view := f.as(ownerID, "GET", "/api/agents/"+id, nil, 200)
	usage := view["usage"].(map[string]any)
	if usage["calls_today"] != float64(3) || usage["proposals_today"] != float64(1) || usage["blocked_today"] != float64(2) || usage["last_used_at"] == nil {
		t.Fatalf("usage: %v", usage)
	}
}

func TestLimits(t *testing.T) {
	f := setup(t)
	id, key := f.agent("slow", true, map[string]any{"rate_per_minute": 2})
	f.expect(key, f.profileID, "tools/call", call("ops_get_metric"), 200, "done")
	f.expect(key, f.profileID, "tools/call", call("ops_get_metric"), 200, "done")
	resp, body := f.mcp(key, f.profileID, "tools/call", call("ops_get_metric"))
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" || !strings.Contains(body, "per minute") {
		t.Fatalf("rate: %d %q %s", resp.StatusCode, resp.Header.Get("Retry-After"), body)
	}
	f.expect(key, f.profileID, "tools/call", call("nope_tool"), 429, "per minute")
	if n := f.value(`SELECT count(*)::text FROM gateway_events WHERE agent_id = $1 AND decision = 'rate_limited'`, id); n != "2" {
		t.Fatalf("rate_limited events: %s", n)
	}

	_, daily := f.agent("daily", true, map[string]any{"calls_per_day": 1})
	f.expect(daily, f.profileID, "tools/call", call("ops_get_metric"), 200, "done")
	f.expect(daily, f.profileID, "tools/call", call("ops_get_metric"), 429, "daily call limit")

	pid, proposer := f.agent("proposer", true, map[string]any{"proposals_per_day": 1})
	f.expect(proposer, f.profileID, "tools/call", call("ops_scale_service", "A"), 200, "Approval required")
	f.expect(proposer, f.profileID, "tools/call", call("ops_scale_service", "A"), 200, "Approval required") // deduplicated
	f.expect(proposer, f.profileID, "tools/call", call("ops_scale_service", "B"), 429, "daily proposal limit")
	if n := f.value(`SELECT count(*)::text FROM proposals WHERE agent_id = $1`, pid); n != "1" {
		t.Fatalf("proposals: %s", n)
	}
	// The owner's own identical call is a separate proposal.
	f.expect(apiKey, f.profileID, "tools/call", call("ops_scale_service", "A"), 200, `"agent_id":null`)
}

func TestGatewaySettings(t *testing.T) {
	f := setup(t)
	id, key := f.agent("bot", true, nil)
	f.expect(key, f.profileID, "tools/call", call("ops_scale_service"), 200, "Approval required")
	proposal := f.value(`SELECT id::text FROM proposals`)

	f.as(ownerID, "PUT", "/api/gateway/settings", map[string]any{"kill_switch": true}, 403)
	f.as(adminID, "PUT", "/api/gateway/settings", map[string]any{"kill_switch": true}, 200)
	for _, token := range []string{key, apiKey} {
		f.expect(token, f.profileID, "tools/call", call("ops_get_metric"), 200, "gateway kill switch is on")
	}
	f.as(ownerID, "POST", "/api/gateway/proposals/"+proposal+"/approve", nil, 409)
	if f.calls.Load() != 0 {
		t.Fatal("kill switch let a call through")
	}
	if n := f.value(`SELECT count(*)::text FROM gateway_events WHERE decision = 'blocked' AND agent_id = $1`, id); n != "1" {
		t.Fatalf("kill switch events: %s", n)
	}

	v := f.as(adminID, "PUT", "/api/gateway/settings", map[string]any{"kill_switch": false, "require_registered_agents": true}, 200)
	if v["kill_switch"] != false || v["require_registered_agents"] != true {
		t.Fatalf("settings: %v", v)
	}
	f.expect(apiKey, f.profileID, "initialize", nil, 403, "only accepts registered agents")
	if resp, body := f.bearer(apiKey, "POST", "/api/mcp/"+f.profileID, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); resp.StatusCode != 403 {
		t.Fatalf("stream unregistered: %d %s", resp.StatusCode, body)
	}
	f.expect(key, f.profileID, "tools/call", call("ops_get_metric"), 200, "done")
}

func oauthToken(t *testing.T, secret string) (token, tokenID, tokenSecret string) {
	t.Helper()
	random := make([]byte, 64)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	keyData, salt := random[:48], random[48:]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(keyData)
	enc := base64.RawURLEncoding
	token = "mcprelay_at_" + enc.EncodeToString(keyData) + "." + enc.EncodeToString(mac.Sum(nil))
	hash := sha256.Sum256(append(append([]byte{}, salt...), keyData...))
	return token, hex.EncodeToString(keyData[:16]), enc.EncodeToString(salt) + "$" + enc.EncodeToString(hash[:])
}

func TestOAuthClientBinding(t *testing.T) {
	f := setup(t)
	token, tokenID, tokenSecret := oauthToken(t, f.Config.SessionSecret)
	client := f.value(`INSERT INTO oauth_clients (client_id, meta, secrets) VALUES ('mcprelay_ci_bound', '{}', '[]') RETURNING id::text`)
	id, _ := f.agent("claude-code", false, nil)
	path := "/api/agents/" + id + "/oauth-clients"
	bind := map[string]any{"client_id": "mcprelay_ci_bound"}
	f.as(ownerID, "POST", path, bind, 404) // not authorized by the owner yet

	f.exec(`INSERT INTO oauth_tokens (access_token, token_id, token_secret, client_id, user_id, resource_uri, scope, access_token_expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, '', now() + interval '1 hour')`,
		token, tokenID, tokenSecret, client, ownerID, fmt.Sprintf("%s/api/profiles/%s/mcp", f.Config.CORSOrigin, f.profileID))
	f.expect(token, f.profileID, "tools/call", call("ops_get_metric"), 200, "done") // unbound
	f.as(adminID, "POST", path, bind, 403)
	f.as(ownerID, "POST", path, bind, 200)
	other, _ := f.agent("second", false, nil)
	f.as(ownerID, "POST", "/api/agents/"+other+"/oauth-clients", bind, 409)

	f.expect(token, f.profileID, "initialize", nil, 403, "pending")
	f.as(adminID, "POST", "/api/agents/"+id+"/approve", nil, 200)
	f.expect(token, f.profileID, "tools/call", call("ops_get_metric"), 200, "done")
	f.expect(token, f.profileID, "tools/call", call("ops_scale_service"), 200, `"agent_name":"claude-code"`)
	if n := f.value(`SELECT count(*)::text FROM gateway_events WHERE agent_id = $1 AND client = 'oauth:mcprelay_ci_bound'`, id); n != "2" {
		t.Fatalf("oauth events with agent: %s", n)
	}
	f.as(ownerID, "DELETE", path+"/mcprelay_ci_bound", nil, 200)
	f.as(ownerID, "DELETE", path+"/mcprelay_ci_bound", nil, 404)
}
