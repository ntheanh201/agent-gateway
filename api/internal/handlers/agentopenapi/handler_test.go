package agentopenapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/testutil"
)

const (
	ownerID = "11111111-1111-4111-8111-111111111111"
	userID  = "22222222-2222-4222-8222-222222222222"
)

type fixture struct {
	*testutil.Env
	t       *testing.T
	profile string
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
			result = map[string]any{"tools": []map[string]any{
				{"name": "get_metric", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"service": map[string]any{"$ref": "#/$defs/id"}}, "$defs": map[string]any{"id": map[string]any{"type": "string"}}}},
				{"name": "restart_service"},
			}}
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": result})
	}))
	t.Cleanup(up.Close)
	e.SeedUser(ownerID, "owner@example.com", "owner", "Owner")
	e.SeedUser(userID, "user@example.com", "user", "User")
	f.profile = f.value(`INSERT INTO profiles (name, user_id) VALUES ('ops', $1) RETURNING id::text`, ownerID)
	server := f.value(`
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status, tools_metadata)
		VALUES ('Ops', $1, 'http', 'none', '{}', '{}', '[]', $2, 'published',
		 '{"tools":[{"name":"ops_get_metric","annotations":{"readOnlyHint":true}},{"name":"ops_restart_service","annotations":{"destructiveHint":true}}]}')
		RETURNING id::text`, up.URL, ownerID)
	f.value(`INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
		VALUES ($1, $2, 'ops', '{}', 'active', '[{"name":"get_metric","enabled":true},{"name":"restart_service","enabled":true}]')
		RETURNING id::text`, f.profile, server)
	return f
}

func (f *fixture) value(query string, args ...any) string {
	f.t.Helper()
	var v string
	if err := f.DB.QueryRow(context.Background(), query, args...).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *fixture) agent(name, audience string) (id, key string) {
	f.t.Helper()
	id = f.value(`INSERT INTO agents (name, owner_id, profile_id, status, max_risk, audience)
		VALUES ($1, $2, $3, 'active', 'destructive', $4) RETURNING id::text`, name, ownerID, f.profile, audience)
	key, prefix, hash := agents.NewKey()
	f.value(`INSERT INTO agent_keys (agent_id, prefix, key_hash) VALUES ($1, $2, $3) RETURNING id::text`, id, prefix, hash)
	return id, key
}

func (f *fixture) get(key, actFor string, status int) (map[string]any, http.Header) {
	f.t.Helper()
	req, _ := http.NewRequest("GET", f.URL("/agent/v1/openapi.json"), nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if actFor != "" {
		req.Header.Set("Act-For", actFor)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		f.t.Fatalf("status %d want %d: %s", resp.StatusCode, status, body)
	}
	return testutil.JSON(f.t, body), resp.Header
}

// validate checks the structure and AAP §9.1: every operation has x-risk, every
// local $ref resolves.
func validate(t *testing.T, doc map[string]any) map[string]string {
	t.Helper()
	if doc["openapi"] != "3.1.0" || doc["info"].(map[string]any)["title"] == "" {
		t.Fatalf("not OpenAPI 3.1: %v", doc["openapi"])
	}
	risks, ids := map[string]string{}, map[string]bool{}
	for path, item := range doc["paths"].(map[string]any) {
		for method, raw := range item.(map[string]any) {
			op := raw.(map[string]any)
			risk, _ := op["x-risk"].(string)
			if risk != "read" && risk != "write" && risk != "destructive" {
				t.Fatalf("%s %s: x-risk %q", method, path, risk)
			}
			id := op["operationId"].(string)
			if ids[id] || len(op["responses"].(map[string]any)) == 0 {
				t.Fatalf("%s %s: operationId or responses", method, path)
			}
			ids[id] = true
			risks[strings.ToUpper(method)+" "+path] = risk
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if _, own := v["$id"]; own {
				return
			}
			if ref, ok := v["$ref"].(string); ok {
				var node any = doc
				for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
					m, _ := node.(map[string]any)
					node = m[part]
				}
				if node == nil {
					t.Fatalf("unresolved %s", ref)
				}
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(doc)
	return risks
}

func TestPublicDocument(t *testing.T) {
	f := setup(t)
	doc, _ := f.get("", "", 200)
	risks := validate(t, doc)
	for op, want := range map[string]string{
		"GET /agent/v1/me": "read", "POST /agent/v1/mcp": "write", "POST /agent/v1/proposals": "write",
		"GET /agent/v1/proposals/{id}": "read", "POST /agent/v1/links": "write", "GET /agent/v1/events/stream": "read",
		"GET /agent/v1/events": "read", "POST /agent/v1/events/{id}/ack": "write", "POST /agent/v1/tools/{name}": "destructive",
	} {
		if risks[op] != want {
			t.Fatalf("%s: %q want %q", op, risks[op], want)
		}
	}
	raw, _ := json.Marshal(doc)
	for _, needle := range []string{`"x-untrusted":true`, "Act-For", "Idempotency-Key", "application/problem+json"} {
		if !strings.Contains(string(raw), needle) {
			t.Fatalf("missing %s", needle)
		}
	}
	body, header := f.get("agt_nope", "", 401)
	if header.Get("Content-Type") != "application/problem+json" || body["type"] != "urn:agentapp:problem:unauthorized" {
		t.Fatalf("401: %v", body)
	}
}

func TestToolsPerAgentAndUser(t *testing.T) {
	f := setup(t)
	_, ownerKey := f.agent("mine", "owner")
	doc, _ := f.get(ownerKey, "", 200)
	risks := validate(t, doc)
	if risks["POST /agent/v1/tools/ops_get_metric"] != "read" || risks["POST /agent/v1/tools/ops_restart_service"] != "destructive" {
		t.Fatalf("tool risks: %v", risks)
	}
	if body, _ := f.get(ownerKey, "user@example.com", 403); body["type"] != "urn:agentapp:problem:act-for-forbidden" {
		t.Fatalf("act-for: %v", body)
	}

	id, key := f.agent("shared", "users")
	doc, _ = f.get(key, "", 200)
	if risks := validate(t, doc); risks["POST /agent/v1/tools/ops_get_metric"] != "" {
		t.Fatalf("no tools without Act-For: %v", risks)
	}
	body, _ := f.get(key, "user@example.com", 403)
	if body["type"] != "urn:agentapp:problem:no-grant" || body["portal_url"] != f.Config.CORSOrigin+"/grants" ||
		body["grant_url"] != f.Config.CORSOrigin+"/grants?agent="+id {
		t.Fatalf("no grant: %v", body)
	}
	userProfile := f.value(`INSERT INTO profiles (name, user_id) VALUES ('theirs', $1) RETURNING id::text`, userID)
	f.value(`INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
		SELECT $1, server_id, name, config, status, allowed_tools FROM profile_servers WHERE profile_id = $2 RETURNING id::text`,
		userProfile, f.profile)
	f.value(`INSERT INTO grants (agent_id, user_id, profile_id, max_risk) VALUES ($1, $2, $3, 'read') RETURNING id::text`,
		id, userID, userProfile)
	doc, _ = f.get(key, userID, 200)
	risks = validate(t, doc)
	if risks["POST /agent/v1/tools/ops_get_metric"] != "read" || risks["POST /agent/v1/tools/ops_restart_service"] != "" {
		t.Fatalf("a read grant lists read tools only: %v", risks)
	}

	limited := 0
	for range 70 {
		req, _ := http.NewRequest("GET", f.URL("/agent/v1/openapi.json"), nil)
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 429 {
			if resp.Header.Get("Retry-After") == "" {
				t.Fatal("429 without Retry-After")
			}
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("the document is not rate limited")
	}

	f.value(`UPDATE agents SET status = 'suspended' WHERE id = $1 RETURNING id::text`, id)
	if body, _ := f.get(key, userID, 403); body["type"] != "urn:agentapp:problem:agent-disabled" {
		t.Fatalf("disabled: %v", body)
	}
}
