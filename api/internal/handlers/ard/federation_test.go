package ard_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mcp-relay/api/internal/testutil"
)

type searchOut struct {
	Results []struct {
		Identifier  string  `json:"identifier"`
		DisplayName string  `json:"displayName"`
		Type        string  `json:"type"`
		Source      string  `json:"source"`
		Score       float64 `json:"score"`
	} `json:"results"`
	Referrals []map[string]string `json:"referrals"`
	PageToken string              `json:"pageToken"`
}

func search(t *testing.T, e *testutil.Env, body map[string]any) searchOut {
	t.Helper()
	resp, raw := post(t, e, "/api/ard/search", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search: %d %s", resp.StatusCode, raw)
	}
	var out searchOut
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFederation(t *testing.T) {
	e := testutil.New(t)
	seedPublishedServer(t, e, "Local metric", "metric tools", `["metrics"]`, `[]`, `[]`)
	localID := "urn:air:" + originHost(e.Config.CORSOrigin) + ":server:local-metric"

	var forwarded map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&forwarded)
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
			{"identifier": "urn:air:other.example:server:far-metric", "displayName": "Far metric",
				"type": "application/mcp-server-card+json", "url": "https://other.example/card", "score": 99, "source": "spoofed"},
			{"identifier": localID, "displayName": "Copy of Local", "type": "application/mcp-server-card+json", "score": 100},
			{"displayName": "no identifier", "score": 100},
		}})
	}))
	defer upstream.Close()
	stop := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-stop:
		case <-time.After(10 * time.Second):
		}
	}))
	defer slow.Close()
	defer close(stop)
	e.Config.ARDUpstreamRegistries = []string{upstream.URL + "/search", slow.URL + "/search"}
	query := map[string]any{"text": "metrics"}

	none := search(t, e, map[string]any{"query": query, "federation": "none"})
	if len(none.Results) != 1 || len(none.Referrals) != 0 || forwarded != nil {
		t.Fatalf("none: %+v forwarded %v", none, forwarded)
	}

	refs := search(t, e, map[string]any{"query": query, "federation": "referrals"})
	if len(refs.Results) != 1 || len(refs.Referrals) != 2 || forwarded != nil {
		t.Fatalf("referrals: %+v", refs)
	}
	if refs.Referrals[0]["url"] != upstream.URL+"/search" || refs.Referrals[0]["type"] != "application/ai-registry+json" ||
		!strings.HasPrefix(refs.Referrals[0]["identifier"], "urn:air:127.0.0.1:registry:") {
		t.Fatalf("referral: %v", refs.Referrals[0])
	}

	started := time.Now()
	auto := search(t, e, map[string]any{"query": query}) // auto is the default
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("slow upstream was not cut off: %s", elapsed)
	}
	if len(auto.Results) != 2 || auto.Results[0].DisplayName != "Far metric" ||
		auto.Results[0].Source != upstream.URL+"/search" ||
		auto.Results[1].DisplayName != "Local metric" || auto.Results[1].Source != "mcp-relay" {
		t.Fatalf("auto merge/dedupe: %+v", auto.Results)
	}
	if forwarded["federation"] != "none" || forwarded["query"].(map[string]any)["text"] != "metrics" {
		t.Fatalf("forwarded: %v", forwarded)
	}

	resp, body := post(t, e, "/api/ard/search", map[string]any{"query": query, "federation": "everything"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad federation: %d %s", resp.StatusCode, body)
	}
	resp, body = post(t, e, "/api/ard/explore", map[string]any{})
	if resp.StatusCode != http.StatusNotImplemented || resp.Header.Get("Content-Type") != "application/problem+json" {
		t.Fatalf("explore: %d %s", resp.StatusCode, body)
	}
}

func TestDiscoverableAgentsAndEntryMetadata(t *testing.T) {
	e := testutil.New(t)
	seedPublishedServer(t, e, "Ops Metrics", "metric tools", `["metrics"]`, `["q1","q2","q3","q4","q5","q6"]`, `[]`)
	thin := seedPublishedServer(t, e, "Thin", "One query only", `[]`, `["only one"]`, `[{"name":"ping"}]`)

	owner, profile := uuid(t), uuid(t)
	e.SeedUser(owner, "ops.owner@example.com", "ops_owner", "Ops Owner")
	ctx := context.Background()
	if _, err := e.DB.Exec(ctx, `INSERT INTO profiles (id, name, user_id) VALUES ($1, 'ops', $2)`, profile, owner); err != nil {
		t.Fatal(err)
	}
	addAgent := func(name, status string, discoverable bool) string {
		id := uuid(t)
		if _, err := e.DB.Exec(ctx, `
			INSERT INTO agents (id, name, description, purpose, owner_id, profile_id, status, max_risk, audience, discoverable)
			VALUES ($1, $2, 'Answers shift questions', 'triage incidents', $3, $4, $5, 'write', 'users', $6)`,
			id, name, owner, profile, status, discoverable); err != nil {
			t.Fatal(err)
		}
		return id
	}
	shown := addAgent("Shift Assistant", "active", true)
	hidden := addAgent("Private Assistant", "active", false)
	suspended := addAgent("Suspended Assistant", "suspended", true)

	_, body := e.Do(http.MethodGet, "/.well-known/ard.json", nil)
	var manifest struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		t.Fatal(err)
	}
	byName := map[string]map[string]any{}
	for _, entry := range manifest.Entries {
		byName[entry["displayName"].(string)] = entry
		if !strings.HasPrefix(entry["identifier"].(string), "urn:air:"+originHost(e.Config.CORSOrigin)+":") {
			t.Fatalf("identifier: %v", entry)
		}
	}
	if len(byName) != 4 || byName["Shift Assistant"] == nil {
		t.Fatalf("manifest: %s", body)
	}
	agent := byName["Shift Assistant"]
	if agent["type"] != "application/agent-card+json" || agent["url"] != e.Config.CORSOrigin+"/api/ard/agents/"+shown+"/card" {
		t.Fatalf("agent entry: %v", agent)
	}
	ops := byName["Ops Metrics"]
	if len(ops["representativeQueries"].([]any)) != 5 || ops["capabilities"].([]any)[0] != "metrics" || len(ops["tags"].([]any)) == 0 {
		t.Fatalf("server entry: %v", ops)
	}
	if byName["Thin"]["representativeQueries"] != nil || byName["Thin"]["capabilities"].([]any)[0] != "ping" {
		t.Fatalf("thin entry: %v", byName["Thin"])
	}
	trust := byName["MCP Relay Registry"]["trustManifest"].(map[string]any)
	if trust["identity"] != originHost(e.Config.CORSOrigin) {
		t.Fatalf("trust: %v", trust)
	}
	_, body = e.Do(http.MethodGet, "/api/ard/servers/"+thin+"/card", nil)
	if warnings := testutil.JSON(t, body)["warnings"].([]any); len(warnings) != 1 {
		t.Fatalf("warnings: %s", body)
	}

	resp, body := e.Do(http.MethodGet, "/api/ard/agents/"+shown+"/card", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent card: %d %s", resp.StatusCode, body)
	}
	card := testutil.JSON(t, body)
	connect := card["connect"].(map[string]any)
	if card["audience"] != "users" || card["max_scopes"].(map[string]any)["max_risk"] != "write" ||
		card["owner"].(map[string]any)["contact"] != "ops.owner@example.com" ||
		connect["mcp_url"] != e.Config.CORSOrigin+"/agent/v1/mcp" ||
		connect["grant_url"] != e.Config.CORSOrigin+"/grants?agent="+shown {
		t.Fatalf("card: %s", body)
	}
	for _, id := range []string{hidden, suspended, "not-a-uuid"} {
		if resp, body := e.Do(http.MethodGet, "/api/ard/agents/"+id+"/card", nil); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("card of %s: %d %s", id, resp.StatusCode, body)
		}
	}
	out := search(t, e, map[string]any{"query": map[string]any{
		"text": "triage", "filter": map[string]any{"type": []string{"application/agent-card+json"}},
	}})
	if len(out.Results) != 1 || out.Results[0].DisplayName != "Shift Assistant" {
		t.Fatalf("agent search: %+v", out.Results)
	}
}

func TestAgentCardCarriesA2A(t *testing.T) {
	e := testutil.New(t)
	owner := uuid(t)
	e.SeedUser(owner, "a2a.owner@example.com", "a2a_owner", "A2A Owner")
	ctx := context.Background()
	card := `{"name":"planner","version":"1","supportedInterfaces":[{"url":"https://planner.example.com/a2a","protocolBinding":"JSONRPC"}],
		"skills":[{"id":"route-plan","name":"Route planning","description":"Plans delivery routes","tags":["logistics"],"security":[{"x":[]}]}]}`
	add := func(name, kind, endpoint, agentCard string) string {
		id := uuid(t)
		if _, err := e.DB.Exec(ctx, `
			INSERT INTO agents (id, name, description, owner_id, status, max_risk, audience, discoverable, kind, endpoint_url, agent_card)
			VALUES ($1, $2, 'Does things', $3, 'active', 'read', 'owner', true, $4, NULLIF($5, ''), NULLIF($6, '')::jsonb)`,
			id, name, owner, kind, endpoint, agentCard); err != nil {
			t.Fatal(err)
		}
		return id
	}
	callable := add("planner agent", "external", "https://planner.example.com/a2a", card)
	noCard := add("cardless-agent", "external", "https://cardless.example.com/a2a", "")
	noEndpoint := add("endpointless-agent", "external", "", card)

	_, body := e.Do(http.MethodGet, "/api/ard/agents/"+callable+"/card", nil)
	doc := testutil.JSON(t, body)
	connect := doc["connect"].(map[string]any)
	base := e.Config.CORSOrigin
	if connect["a2a_url"] != base+"/a2a/planner%20agent" ||
		connect["a2a_card_url"] != base+"/a2a/planner%20agent/.well-known/agent-card.json" ||
		strings.Contains(string(body), "planner.example.com") {
		t.Fatalf("a2a connect: %s", body)
	}
	skills := doc["skills"].([]any)
	skill := skills[0].(map[string]any)
	if len(skills) != 1 || skill["id"] != "route-plan" || skill["name"] != "Route planning" ||
		skill["description"] != "Plans delivery routes" || skill["tags"].([]any)[0] != "logistics" || len(skill) != 4 {
		t.Fatalf("skills: %s", body)
	}
	for _, id := range []string{noCard, noEndpoint} {
		_, body := e.Do(http.MethodGet, "/api/ard/agents/"+id+"/card", nil)
		doc := testutil.JSON(t, body)
		connect := doc["connect"].(map[string]any)
		if _, ok := connect["a2a_url"]; ok {
			t.Fatalf("a2a_url on %s: %s", id, body)
		}
		if _, ok := connect["a2a_card_url"]; ok {
			t.Fatalf("a2a_card_url on %s: %s", id, body)
		}
		if _, ok := doc["skills"]; ok {
			t.Fatalf("skills on %s: %s", id, body)
		}
	}

	// A hosted agent has no A2A interface even if a card were stored.
	profile := uuid(t)
	if _, err := e.DB.Exec(ctx, `INSERT INTO profiles (id, name, user_id) VALUES ($1, 'p', $2)`, profile, owner); err != nil {
		t.Fatal(err)
	}
	hosted := uuid(t)
	if _, err := e.DB.Exec(ctx, `
		INSERT INTO agents (id, name, owner_id, profile_id, status, max_risk, audience, discoverable)
		VALUES ($1, 'hosted-agent', $2, $3, 'active', 'read', 'owner', true)`, hosted, owner, profile); err != nil {
		t.Fatal(err)
	}
	_, body = e.Do(http.MethodGet, "/api/ard/agents/"+hosted+"/card", nil)
	doc = testutil.JSON(t, body)
	if _, ok := doc["connect"].(map[string]any)["a2a_url"]; ok || doc["skills"] != nil {
		t.Fatalf("hosted card: %s", body)
	}

	for _, word := range []string{"routes", "logistics", "route planning"} {
		out := search(t, e, map[string]any{"query": map[string]any{"text": word}})
		if len(out.Results) != 1 || out.Results[0].DisplayName != "planner agent" {
			t.Fatalf("search %q: %+v", word, out.Results)
		}
	}
}
