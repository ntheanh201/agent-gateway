package profilemcp_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mcp-relay/api/internal/mcpclient"
	"mcp-relay/api/internal/profilemcp"
	"mcp-relay/api/internal/security"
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

type fakeMCP struct {
	Server  *httptest.Server
	mu      sync.Mutex
	calls   []string
	authVal []string
}

func newFakeMCP(t *testing.T, tools []map[string]any) *fakeMCP {
	t.Helper()
	f := &fakeMCP{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusOK)
			return
		}
		f.mu.Lock()
		f.authVal = append(f.authVal, r.Header.Get("Authorization"))
		f.mu.Unlock()
		var msg map[string]any
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &msg)
		method, _ := msg["method"].(string)
		f.mu.Lock()
		f.calls = append(f.calls, method)
		f.mu.Unlock()
		switch method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": msg["id"],
				"result": map[string]any{
					"protocolVersion": "2025-06-18",
					"capabilities":    map[string]any{"tools": map[string]any{}},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": msg["id"],
				"result": map[string]any{"tools": tools},
			})
		case "tools/call":
			params, _ := msg["params"].(map[string]any)
			name, _ := params["name"].(string)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": msg["id"],
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": "called " + name}},
					"isError": false,
				},
			})
		}
	}))
	t.Cleanup(f.Server.Close)
	return f
}

type fixture struct {
	env       *testutil.Env
	userID    string
	profileID string
	serverID  string
	instID    string
}

func setupProfile(t *testing.T, endpoint string, allowedTools string, authType string) *fixture {
	t.Helper()
	e := testutil.New(t)
	userID := uuid(t)
	e.SeedUser(userID, "pm-"+userID+"@example.com", "pm_"+userID[:8], "PM")
	f := &fixture{env: e, userID: userID}
	if err := e.DB.QueryRow(context.Background(), `
		INSERT INTO profiles (name, user_id) VALUES ('default', $1) RETURNING id`, userID).Scan(&f.profileID); err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	if err := e.DB.QueryRow(context.Background(), `
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status)
		VALUES ('stripe', $1, 'http', $2, '{}', '{}', '[]', $3, 'published')
		RETURNING id`, endpoint, authType, userID).Scan(&f.serverID); err != nil {
		t.Fatalf("seed server: %v", err)
	}
	if err := e.DB.QueryRow(context.Background(), `
		INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
		VALUES ($1, $2, 'stripe-prod', '{}', 'active', $3)
		RETURNING id`, f.profileID, f.serverID, allowedTools).Scan(&f.instID); err != nil {
		t.Fatalf("seed installation: %v", err)
	}
	return f
}

// allowRead gives a tool an explicit read policy; unannotated tools default to
// "write" and would otherwise become proposals.
func allowRead(t *testing.T, f *fixture, tool string) {
	t.Helper()
	if _, err := f.env.DB.Exec(context.Background(),
		`INSERT INTO tool_policies (server_id, tool_name, risk) VALUES ($1, $2, 'read')`, f.serverID, tool); err != nil {
		t.Fatalf("seed policy: %v", err)
	}
}

func TestSessionToolFiltering(t *testing.T) {
	upstream := newFakeMCP(t, []map[string]any{
		{"name": "alpha", "description": "Alpha", "inputSchema": map[string]any{"type": "object"}},
		{"name": "beta", "description": "Beta", "inputSchema": map[string]any{"type": "object"}},
		{"name": "gamma", "description": "Gamma", "inputSchema": map[string]any{"type": "object"}},
	})
	f := setupProfile(t, upstream.Server.URL,
		`[{"name":"alpha","enabled":true},{"name":"beta","enabled":false}]`, "none")
	allowRead(t, f, "alpha")

	session := profilemcp.NewSession(f.env.DB, f.env.Config, f.env.App.Log, f.profileID, f.userID)
	ctx := context.Background()
	if err := session.Initialize(ctx); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	defer session.Close(ctx)

	tools, err := session.ListTools(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(tools) != 1 || tools[0]["name"] != "stripe-prod_alpha" {
		t.Fatalf("filtered tools: %#v", tools)
	}

	if _, err := session.CallTool(ctx, "stripe-prod_beta", nil); err == nil ||
		!strings.Contains(err.Error(), "Tool 'beta' is not enabled for installation 'stripe-prod'") {
		t.Fatalf("disabled tool error: %v", err)
	}
	if _, err := session.CallTool(ctx, "other_tool", nil); err == nil ||
		!strings.Contains(err.Error(), "does not match any installation") {
		t.Fatalf("unknown prefix error: %v", err)
	}
	result, err := session.CallTool(ctx, "stripe-prod_alpha", json.RawMessage(`{"x":1}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !strings.Contains(string(result), "called alpha") {
		t.Fatalf("call result: %s", result)
	}
}

func TestEmptyAllowedToolsExposesNothing(t *testing.T) {
	upstream := newFakeMCP(t, []map[string]any{{"name": "alpha"}})
	f := setupProfile(t, upstream.Server.URL, `[]`, "none")
	session := profilemcp.NewSession(f.env.DB, f.env.Config, f.env.App.Log, f.profileID, f.userID)
	ctx := context.Background()
	if err := session.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)
	tools, err := session.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 0 {
		t.Fatalf("expected no tools, got %#v", tools)
	}
}

func TestExecutorToolDefs(t *testing.T) {
	upstream := newFakeMCP(t, []map[string]any{
		{"name": "alpha", "description": "Alpha", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
	})
	f := setupProfile(t, upstream.Server.URL, `[{"name":"alpha","enabled":true}]`, "none")
	allowRead(t, f, "alpha")
	exec := profilemcp.NewExecutor(f.env.DB, f.env.Config, f.env.App.Log)
	tools, err := exec.ListTools(context.Background(), f.profileID, f.userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools[0].Name != "stripe-prod_alpha" || tools[0].Description != "[stripe-prod] Alpha [gateway risk: read; write/destructive calls require human approval]" {
		t.Fatalf("tool defs: %#v", tools)
	}
	if len(tools[0].Parameters) == 0 || !strings.Contains(string(tools[0].Parameters), `"type":"object"`) {
		t.Fatalf("parameters: %s", tools[0].Parameters)
	}
	text, err := exec.CallTool(context.Background(), f.profileID, f.userID, "stripe-prod_alpha", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if text != "called alpha" {
		t.Fatalf("call text: %q", text)
	}
}

func TestOAuthTokenRefresh(t *testing.T) {
	var tokenMu sync.Mutex
	tokenCalls := 0
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		tokenMu.Lock()
		tokenCalls++
		tokenMu.Unlock()
		if r.Form.Get("grant_type") != "refresh_token" {
			http.Error(w, "bad grant", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "new-access-token",
			"refresh_token": "new-refresh-token",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	defer tokenServer.Close()

	upstream := newFakeMCP(t, []map[string]any{{"name": "alpha"}})
	e := testutil.New(t)
	userID := uuid(t)
	e.SeedUser(userID, "oauth-"+userID+"@example.com", "oauth_"+userID[:8], "OAuth")
	var profileID, serverID, instID string
	if err := e.DB.QueryRow(context.Background(),
		`INSERT INTO profiles (name, user_id) VALUES ('default', $1) RETURNING id`, userID).Scan(&profileID); err != nil {
		t.Fatal(err)
	}
	authConfig := fmt.Sprintf(`{"tokenEndpoint":%q,"authorizationEndpoint":"https://auth.example.com/authorize"}`, tokenServer.URL)
	if err := e.DB.QueryRow(context.Background(), `
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status)
		VALUES ('secure', $1, 'http', 'oauth', $2, '{}', '[]', $3, 'published')
		RETURNING id`, upstream.Server.URL, authConfig, userID).Scan(&serverID); err != nil {
		t.Fatal(err)
	}
	if err := e.DB.QueryRow(context.Background(), `
		INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
		VALUES ($1, $2, 'secure-prod', '{}', 'active', '[{"name":"alpha","enabled":true}]')
		RETURNING id`, profileID, serverID).Scan(&instID); err != nil {
		t.Fatal(err)
	}
	password := profilemcp.InstallationKey(e.Config.IronSecret, instID)
	sealedSecret, err := mcpclient.SealWithKey("client-secret", password)
	if err != nil {
		t.Fatal(err)
	}
	dcr := map[string]any{"client_id": "client-id", "encrypted_client_secret": sealedSecret}
	dcrRaw, _ := json.Marshal(dcr)
	expired := time.Now().Add(-10 * time.Minute).UnixMilli()
	token := fmt.Sprintf(`{"accessToken":"old-access-token","refreshToken":"old-refresh","expiresAt":%d,"tokenType":"Bearer"}`, expired)
	sealedToken, err := security.IronSeal(token, e.Config.IronSecret)
	if err != nil {
		t.Fatal(err)
	}
	var tokenRowID string
	if err := e.DB.QueryRow(context.Background(), `
		INSERT INTO mcp_oauth_tokens (server_id, user_id, encrypted_token)
		VALUES ($1, $2, $3) RETURNING id`, serverID, userID, sealedToken).Scan(&tokenRowID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec(context.Background(),
		`UPDATE profile_servers SET dcr_client = $2, oauth_token_id = $3 WHERE id = $1`,
		instID, string(dcrRaw), tokenRowID); err != nil {
		t.Fatal(err)
	}

	session := profilemcp.NewSession(e.DB, e.Config, e.App.Log, profileID, userID)
	ctx := context.Background()
	if err := session.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)
	tools, err := session.ListTools(ctx)
	if err != nil {
		t.Fatalf("list after refresh: %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("tools: %#v", tools)
	}
	tokenMu.Lock()
	calls := tokenCalls
	tokenMu.Unlock()
	if calls != 1 {
		t.Fatalf("expected one refresh call, got %d", calls)
	}
	upstream.mu.Lock()
	authHeaders := append([]string(nil), upstream.authVal...)
	upstream.mu.Unlock()
	found := false
	for _, h := range authHeaders {
		if h == "Bearer new-access-token" {
			found = true
		}
		if h == "Bearer old-access-token" {
			t.Fatalf("old token was used after refresh")
		}
	}
	if !found {
		t.Fatalf("new access token was not forwarded: %#v", authHeaders)
	}

	var updated string
	if err := e.DB.QueryRow(context.Background(),
		`SELECT encrypted_token FROM mcp_oauth_tokens WHERE id = $1`, tokenRowID).Scan(&updated); err != nil {
		t.Fatal(err)
	}
	if updated == sealedToken {
		t.Fatalf("token row was not updated")
	}
	var plain string
	if err := security.IronUnseal(updated, e.Config.IronSecret, &plain); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain, "new-access-token") {
		t.Fatalf("persisted token: %s", plain)
	}
}
