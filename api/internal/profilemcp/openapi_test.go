package profilemcp_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-relay/api/internal/profilemcp"
	"mcp-relay/api/internal/security"
)

const siteSpec = `{"openapi":"3.1.0","info":{"title":"Site Inventory","version":"1"},
  "paths":{"/sites":{"get":{"operationId":"list_sites","description":"List sites"}},
           "/maintenance-window/{id}":{"delete":{"operationId":"delete_maintenance_window",
             "parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}]}}}}`

func TestOpenAPIServerIsAnMCPServerInProfiles(t *testing.T) {
	var gotAuth, gotPath string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		if r.Header.Get("Authorization") != "Bearer demo-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"sites":[{"id":"svc-001"}],"count":1}`)
	}))
	defer api.Close()

	// Test config lists no internal hosts by default: add the loopback host so
	// the demo API on 127.0.0.1 is reachable, as the lab does once.
	e := setupProfile(t, "http://127.0.0.1:1/unused", `[]`, "none")
	e.env.Config.OpenAPIAllowInternalHosts = []string{"127.0.0.1"}
	// Drop the fixture's unused MCP installation: this profile has one server.
	if _, err := e.env.DB.Exec(context.Background(),
		`DELETE FROM profile_servers WHERE profile_id = $1`, e.profileID); err != nil {
		t.Fatalf("drop fixture installation: %v", err)
	}

	sealed, err := security.IronSeal("demo-key", e.env.Config.IronSecret)
	if err != nil {
		t.Fatal(err)
	}
	authConfig, _ := json.Marshal(map[string]any{"type": "bearer", "token": sealed})
	var serverID string
	if err := e.env.DB.QueryRow(context.Background(), `
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, submitter_id, status,
		                         kind, openapi_spec, base_url)
		VALUES ('sites', $1, 'http', 'apikey', $2, $3, 'published', 'openapi', $4, $1)
		RETURNING id`, api.URL, string(authConfig), e.userID, siteSpec).Scan(&serverID); err != nil {
		t.Fatalf("seed openapi server: %v", err)
	}
	if _, err := e.env.DB.Exec(context.Background(), `
		INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
		VALUES ($1, $2, 'sites', '{}', 'active',
		        '[{"name":"list_sites","enabled":true},{"name":"delete_maintenance_window","enabled":false}]')`,
		e.profileID, serverID); err != nil {
		t.Fatalf("seed installation: %v", err)
	}

	session := profilemcp.NewSession(e.env.DB, e.env.Config, e.env.App.Log, e.profileID, e.userID)
	ctx := context.Background()
	if err := session.Initialize(ctx); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	defer session.Close(ctx)

	tools, err := session.ListTools(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(tools) != 1 || tools[0]["name"] != "sites_list_sites" {
		t.Fatalf("tools: %#v", tools)
	}
	// GET operations must be classified read, not the default write.
	if desc, _ := tools[0]["description"].(string); !strings.Contains(desc, "gateway risk: read") {
		t.Fatalf("risk not read: %q", desc)
	}

	raw, err := session.CallTool(ctx, "sites_list_sites", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !strings.Contains(string(raw), "svc-001") || gotPath != "/sites" || gotAuth != "Bearer demo-key" {
		t.Fatalf("call: %s path=%s auth=%s", raw, gotPath, gotAuth)
	}

	// The disabled DELETE tool is not in the profile's allow list.
	if _, err := session.CallTool(ctx, "sites_delete_maintenance_window", json.RawMessage(`{"id":"MW-1"}`)); err == nil ||
		!strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("disabled operation: %v", err)
	}
}
