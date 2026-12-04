package ard_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"mcp-relay/api/internal/testutil"
)

func uuid(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// originHost mirrors the handler's identifier host derivation.
func originHost(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func seedPublishedServer(t *testing.T, e *testutil.Env, name, description string, capabilities, queries, tools string) string {
	t.Helper()
	submitter := uuid(t)
	e.SeedUser(submitter, "submitter-"+submitter[:8]+"@example.com", "sub_"+submitter[:8], "Submitter")
	id := uuid(t)
	_, err := e.DB.Exec(context.Background(), `
		INSERT INTO mcp_servers (id, name, description, endpoint, transport, auth_type,
		                         capabilities, representative_queries, allowed_tools, tools_metadata, status, submitter_id)
		VALUES ($1, $2, $3, 'https://mcp.example.com/mcp', 'http', 'none',
		        $4::jsonb, $5::jsonb, $6::jsonb, '{}'::jsonb, 'published', $7)`,
		id, name, description, capabilities, queries, tools, submitter)
	if err != nil {
		t.Fatalf("seed server: %v", err)
	}
	return id
}

func post(t *testing.T, e *testutil.Env, path string, body any) (*http.Response, []byte) {
	t.Helper()
	return e.Do(http.MethodPost, path, body)
}

func TestManifestListsPublishedServersAndRegistry(t *testing.T) {
	e := testutil.New(t)
	seedPublishedServer(t, e, "Ops Metrics", "Service metrics lookup tools", `["ops","metrics"]`, `["what is the error rate of service X"]`, `[{"name":"get_service_metrics","description":"Read metric counters"}]`)
	seedPublishedServer(t, e, "Ticket Desk", "Trouble ticket management", `["tickets"]`, `[]`, `[]`)
	// Draft servers must not appear.
	draftSubmitter := uuid(t)
	e.SeedUser(draftSubmitter, "draft-owner@example.com", "draft_owner", "Draft Owner")
	_, err := e.DB.Exec(context.Background(), `
		INSERT INTO mcp_servers (id, name, endpoint, transport, auth_type, status, submitter_id)
		VALUES ($1, 'Hidden Server', 'https://hidden.example/mcp', 'http', 'none', 'draft', $2)`,
		uuid(t), draftSubmitter)
	if err != nil {
		t.Fatal(err)
	}

	resp, body := e.Do(http.MethodGet, "/.well-known/ard.json", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("manifest: %d %s", resp.StatusCode, body)
	}
	var manifest struct {
		Entries []struct {
			Identifier  string   `json:"identifier"`
			DisplayName string   `json:"displayName"`
			Type        string   `json:"type"`
			URL         string   `json:"url"`
			Context     []string `json:"@context"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		t.Fatalf("decode manifest: %v (%s)", err, body)
	}
	if len(manifest.Entries) != 3 {
		t.Fatalf("expected 3 entries (2 servers + registry), got %d: %s", len(manifest.Entries), body)
	}
	var kpiEntry, registryEntry *struct {
		Identifier  string   `json:"identifier"`
		DisplayName string   `json:"displayName"`
		Type        string   `json:"type"`
		URL         string   `json:"url"`
		Context     []string `json:"@context"`
	}
	for i := range manifest.Entries {
		en := &manifest.Entries[i]
		if len(en.Context) == 0 || en.Context[0] != "https://agenticresourcediscovery.org/context/v1" {
			t.Fatalf("missing @context on %s", en.Identifier)
		}
		switch en.DisplayName {
		case "Ops Metrics":
			kpiEntry = en
		case "MCP Relay Registry":
			registryEntry = en
		}
	}
	if kpiEntry == nil {
		t.Fatalf("Ops Metrics not in manifest: %s", body)
	}
	if kpiEntry.Type != "application/mcp-server-card+json" {
		t.Fatalf("server card type: %v", kpiEntry.Type)
	}
	if kpiEntry.Identifier != "urn:air:"+originHost(e.Config.CORSOrigin)+":server:ops-metrics" {
		t.Fatalf("identifier: %v", kpiEntry.Identifier)
	}
	if registryEntry == nil || registryEntry.Type != "application/ai-registry+json" {
		t.Fatalf("registry entry missing or wrong type: %s", body)
	}
}

func TestCardReturnsToolsWithPolicyRisk(t *testing.T) {
	e := testutil.New(t)
	id := seedPublishedServer(t, e, "Incident Ops", "Incident handling", `["incidents"]`, `["acknowledge incident 1234"]`,
		`[{"name":"list_incidents","description":"List active incidents"},{"name":"restart_service","description":"Restart a service"}]`)
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO tool_policies (server_id, tool_name, risk) VALUES ($1, 'restart_service', 'destructive')`, id); err != nil {
		t.Fatalf("seed policy: %v", err)
	}

	resp, body := e.Do(http.MethodGet, "/api/ard/servers/"+id+"/card", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("card: %d %s", resp.StatusCode, body)
	}
	card := testutil.JSON(t, body)
	if card["name"] != "Incident Ops" || card["auth_note"] != "via MCP Relay profile endpoint" {
		t.Fatalf("card basics: %s", body)
	}
	tools := card["tools"].([]any)
	if len(tools) != 2 {
		t.Fatalf("tools: %s", body)
	}
	var foundRisk bool
	for _, raw := range tools {
		tool := raw.(map[string]any)
		if tool["name"] == "restart_service" {
			if tool["risk"] != "destructive" {
				t.Fatalf("restart_service risk: %v", tool["risk"])
			}
			foundRisk = true
		}
		if tool["name"] == "list_incidents" {
			if _, has := tool["risk"]; has {
				t.Fatalf("list_incidents must omit risk: %v", tool)
			}
		}
	}
	if !foundRisk {
		t.Fatalf("restart_service tool missing: %s", body)
	}

	// Unknown id → 404.
	resp, _ = e.Do(http.MethodGet, "/api/ard/servers/"+uuid(t)+"/card", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("card unknown: %d", resp.StatusCode)
	}
}

func TestSearchRanking(t *testing.T) {
	e := testutil.New(t)
	seedPublishedServer(t, e, "Service Metrics", "Service metrics lookup and threshold tools",
		`["ops","metrics"]`, `["what are the metrics of service X", "show me service throughput"]`,
		`[{"name":"get_service_metrics","description":"Read metric counters for a service"}]`)
	seedPublishedServer(t, e, "Incident Manager", "Incident lifecycle management",
		`["ops","incidents"]`, `["acknowledge incident"]`,
		`[{"name":"list_incidents","description":"List active incidents"}]`)
	seedPublishedServer(t, e, "Ticket Desk", "Trouble ticket management",
		`["tickets"]`, `[]`, `[]`)

	// Query about metric: metrics server ranks first, matched on name, queries and tools.
	resp, body := post(t, e, "/api/ard/search", map[string]any{
		"query":    map[string]any{"text": "what are the metrics of service X"},
		"pageSize": 10,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search: %d %s", resp.StatusCode, body)
	}
	out := testutil.JSON(t, body)
	results := out["results"].([]any)
	if len(results) == 0 {
		t.Fatalf("no results: %s", body)
	}
	first := results[0].(map[string]any)
	if first["displayName"] != "Service Metrics" {
		t.Fatalf("metrics server must rank first, got %v (%s)", first["displayName"], body)
	}
	score := first["score"].(float64)
	if score < 60 || score > 100 {
		t.Fatalf("score out of range: %v", score)
	}
	if first["source"] != "mcp-relay" || first["type"] != "application/mcp-server-card+json" {
		t.Fatalf("result metadata: %v", first)
	}
	// Ranking must be sorted by descending score.
	for i := 1; i < len(results); i++ {
		prev := results[i-1].(map[string]any)
		ri := results[i].(map[string]any)
		if prev["score"].(float64) < ri["score"].(float64) {
			t.Fatalf("results not sorted by score: %s", body)
		}
	}

	// Tool-name match ranks the incident server, not the metrics server.
	_, body = post(t, e, "/api/ard/search", map[string]any{
		"query": map[string]any{"text": "list active incidents"},
	})
	results = testutil.JSON(t, body)["results"].([]any)
	if len(results) == 0 || results[0].(map[string]any)["displayName"] != "Incident Manager" {
		t.Fatalf("incident server must rank first: %s", body)
	}

	// Capabilities filter excludes non-matching servers even on name match.
	_, body = post(t, e, "/api/ard/search", map[string]any{
		"query": map[string]any{
			"text":   "metric",
			"filter": map[string]any{"capabilities": []string{"ops", "metrics"}},
		},
	})
	results = testutil.JSON(t, body)["results"].([]any)
	if len(results) != 1 || results[0].(map[string]any)["displayName"] != "Service Metrics" {
		t.Fatalf("capabilities filter: %s", body)
	}

	// Unrelated text yields no fabricated results.
	_, body = post(t, e, "/api/ard/search", map[string]any{
		"query": map[string]any{"text": "zzzqqq unrelated"},
	})
	out = testutil.JSON(t, body)
	results = out["results"].([]any)
	if len(results) != 0 {
		t.Fatalf("no-match query must return empty: %s", body)
	}
	if out["referrals"] == nil {
		t.Fatalf("referrals must be present: %s", body)
	}
}

func TestSearchPaginationToken(t *testing.T) {
	e := testutil.New(t)
	for _, name := range []string{"Alpha metric", "Beta metric", "Gamma metric"} {
		seedPublishedServer(t, e, name, "metric tools", `["metrics"]`, `[]`, `[]`)
	}
	_, body := post(t, e, "/api/ard/search", map[string]any{
		"query":    map[string]any{"text": "metrics"},
		"pageSize": 2,
	})
	out := testutil.JSON(t, body)
	results := out["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("page size: %s", body)
	}
	token, _ := out["pageToken"].(string)
	if token == "" {
		t.Fatalf("pageToken missing: %s", body)
	}
	_, body = post(t, e, "/api/ard/search", map[string]any{
		"query":     map[string]any{"text": "metrics"},
		"pageSize":  2,
		"pageToken": token,
	})
	out = testutil.JSON(t, body)
	results = out["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("second page: %s", body)
	}
	if out["pageToken"] != "" {
		t.Fatalf("last page must have empty pageToken: %s", body)
	}
}

func TestAgentAppDiscovery(t *testing.T) {
	e := testutil.New(t)
	resp, body := e.Do(http.MethodGet, "/.well-known/agent-app.json", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent-app: %d %s", resp.StatusCode, body)
	}
	doc := testutil.JSON(t, body)
	if doc["aap_version"] != "0.1" {
		t.Fatalf("aap_version: %v", doc["aap_version"])
	}
	// AAP §5.2 and §5.3 members.
	for member, path := range map[string]string{
		"openapi_url": "/agent/v1/openapi.json", "events_url": "/agent/v1/events/stream", "portal_url": "",
		"mcp_url": "/agent/v1/mcp", "proposals_url": "/agent/v1/proposals", "docs_url": "/docs",
	} {
		if doc[member] != e.Config.CORSOrigin+path {
			t.Fatalf("%s: %v", member, doc[member])
		}
	}
	if doc["mcp_url_template"] != e.Config.CORSOrigin+"/api/profiles/{profile_id}/mcp" {
		t.Fatalf("mcp_url_template: %v", doc["mcp_url_template"])
	}
	params := doc["parameters"].(map[string]any)
	if params["proposal_expiry"] != "30m" {
		t.Fatalf("proposal_expiry: %v", params["proposal_expiry"])
	}
	for name, want := range map[string]any{
		"ping_interval": "15s", "ack_deadline": "10s", "missed_acks_limit": float64(3),
		"event_retention": "72h", "idempotency_retention": "24h",
	} {
		if params[name] != want {
			t.Fatalf("%s: %v", name, params[name])
		}
	}
}
