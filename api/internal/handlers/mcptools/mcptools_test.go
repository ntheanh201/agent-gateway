package mcptools_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

type toolEnv struct {
	*testutil.Env
	Key      string
	UserID   string
	Upstream *httptest.Server
}

func newToolEnv(t *testing.T) *toolEnv {
	t.Helper()
	e := testutil.New(t)
	userID := uuid(t)
	e.SeedUser(userID, "tools-"+userID+"@example.com", "tools_"+userID[:8], "Tools")
	e.GrantSuperAdmin(userID)
	key := "mcpr_" + security.RandomToken(16)
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO api_keys (user_id, name, key_hash) VALUES ($1, $2, $3)`,
		userID, "test", security.SHA256Hex(key)); err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusOK)
			return
		}
		var msg map[string]any
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &msg)
		method, _ := msg["method"].(string)
		switch method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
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
		case "ping":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
		case "tools/list":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": msg["id"],
				"result": map[string]any{"tools": []map[string]any{
					{"name": "search", "description": "Search", "inputSchema": map[string]any{"type": "object"}},
				}},
			})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(upstream.Close)
	return &toolEnv{Env: e, Key: key, UserID: userID, Upstream: upstream}
}

func (e *toolEnv) do(t *testing.T, method, path string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, e.Server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+e.Key)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func TestToolsDiscoveryCacheAndRefresh(t *testing.T) {
	e := newToolEnv(t)
	var serverID string
	err := e.DB.QueryRow(context.Background(), `
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status)
		VALUES ($1, $2, 'http', 'none', '{}', '{}', '[]', $3, 'published')
		RETURNING id`, "My Server", e.Upstream.URL, e.UserID).Scan(&serverID)
	if err != nil {
		t.Fatalf("seed server: %v", err)
	}

	resp, body := e.do(t, http.MethodGet, "/api/mcp/servers/"+serverID+"/tools")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tools: %d %s", resp.StatusCode, body)
	}
	payload := testutil.JSON(t, body)
	if payload["cached"] != false {
		t.Fatalf("first call should not be cached: %s", body)
	}
	tools := payload["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "my_server_search" {
		t.Fatalf("tools: %s", body)
	}
	if tools[0].(map[string]any)["description"] != "[my_server] Search" {
		t.Fatalf("description: %s", body)
	}

	resp, body = e.do(t, http.MethodGet, "/api/mcp/servers/"+serverID+"/tools")
	if testutil.JSON(t, body)["cached"] != true {
		t.Fatalf("second call should be cached: %s", body)
	}

	// Refresh clears the cache and redirects.
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, _ := http.NewRequest(http.MethodPost, e.Server.URL+"/api/mcp/servers/"+serverID+"/tools/refresh", nil)
	req.Header.Set("Authorization", "Bearer "+e.Key)
	refreshResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	refreshResp.Body.Close()
	if refreshResp.StatusCode != http.StatusFound {
		t.Fatalf("refresh status: %d", refreshResp.StatusCode)
	}
	if loc := refreshResp.Header.Get("Location"); loc != "/api/mcp/servers/"+serverID+"/tools" {
		t.Fatalf("refresh location: %q", loc)
	}

	resp, body = e.do(t, http.MethodGet, "/api/mcp/servers/"+serverID+"/tools")
	if testutil.JSON(t, body)["cached"] != false {
		t.Fatalf("after refresh should re-discover: %s", body)
	}

	// Plain ping-based connection test.
	resp, body = e.do(t, http.MethodPost, "/api/mcp/servers/"+serverID+"/test")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("test: %d %s", resp.StatusCode, body)
	}
	testPayload := testutil.JSON(t, body)
	if testPayload["success"] != true {
		t.Fatalf("test payload: %s", body)
	}
}

func TestToolsRouteValidatesLowercaseUUID(t *testing.T) {
	e := newToolEnv(t)
	id := strings.ToUpper(uuid(t))
	resp, body := e.do(t, http.MethodGet, "/api/mcp/servers/"+id+"/tools")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "must match pattern") {
		t.Fatalf("expected validation envelope: %s", body)
	}
}

func TestToolsUnknownServer404(t *testing.T) {
	e := newToolEnv(t)
	resp, body := e.do(t, http.MethodGet, "/api/mcp/servers/"+uuid(t)+"/tools")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d %s", resp.StatusCode, body)
	}
}
