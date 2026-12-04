package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mcp-relay/api/internal/testutil"
)

// TestEndToEndTaskWithMCPTool exercises the full path: registry server ->
// profile installation -> MCP tool discovery -> task run -> model tool call ->
// MCP tool execution -> final model answer.
func TestEndToEndTaskWithMCPTool(t *testing.T) {
	e := testutil.New(t)
	admin := seedAdmin(e)

	mcpSrv, mcpMock := newMockMCPServer(t)
	providerSrv := newMockOpenAI(t, "mock-install_echo")

	// 1. Register the MCP server (multipart, like the console).
	resp, body := e.DoMultipart("/api/mcp/servers", map[string]string{
		"name":        "mockmcp",
		"description": "Mock MCP server for e2e",
		"endpoint":    mcpSrv.URL,
		"transport":   "http",
		"auth_type":   "none",
		"status":      "draft",
	}, "", nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("create server = %d %s", resp.StatusCode, body)
	}
	created := testutil.JSON(t, body)
	serverID := nestedString(t, created, "server", "id")
	if serverID == "" {
		t.Fatalf("server response: %s", body)
	}
	if _, err := e.DB.Exec(t.Context(), `UPDATE mcp_servers SET status = 'published' WHERE id = $1`, serverID); err != nil {
		t.Fatal(err)
	}

	// 2. Discover and cache tools.
	resp, body = e.Do(http.MethodGet, "/api/mcp/servers/"+serverID+"/tools", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tools = %d %s", resp.StatusCode, body)
	}
	tools := testutil.JSON(t, body)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "mockmcp_echo" {
		t.Fatalf("tools body = %s", body)
	}

	// 3. Create a profile and install the server with the echo tool enabled.
	resp, body = e.Do(http.MethodPost, "/api/profiles", map[string]any{
		"name": "Default", "description": "e2e profile",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile = %d %s", resp.StatusCode, body)
	}
	profileID := nestedString(t, testutil.JSON(t, body), "profile", "id")

	// The registry allow-list uses unprefixed tool names; the profile tool
	// names are prefixed per installation.
	if _, err := e.DB.Exec(t.Context(), `UPDATE mcp_servers SET allowed_tools = $1 WHERE id = $2`,
		`[{"name":"echo","description":"Echo text","enabled":true}]`, serverID); err != nil {
		t.Fatal(err)
	}
	// Unannotated tools default to "write" and would wait for approval.
	if _, err := e.DB.Exec(t.Context(),
		`INSERT INTO tool_policies (server_id, tool_name, risk) VALUES ($1, 'echo', 'read')`, serverID); err != nil {
		t.Fatal(err)
	}
	allowed := []map[string]any{{
		"name":        "echo",
		"description": "Echo text",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}},
		"enabled":     true,
	}}
	resp, body = e.Do(http.MethodPost, "/api/profiles/"+profileID+"/servers", map[string]any{
		"server_id":     serverID,
		"name":          "mock-install",
		"status":        "active",
		"config":        map[string]any{},
		"allowed_tools": allowed,
	})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, body)
	}

	// 4. Create a model provider pointing at the mock OpenAI-compatible server.
	resp, body = e.Do(http.MethodPost, "/api/model-providers", map[string]any{
		"name":          "mock-openai",
		"provider_type": "openai-compatible",
		"base_url":      providerSrv.URL + "/v1",
		"settings":      map[string]any{"model": "mock-model", "max_tokens": 128},
		"secrets":       map[string]any{"key": "sk-test"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create provider = %d %s", resp.StatusCode, body)
	}
	providerID := nestedString(t, testutil.JSON(t, body), "provider", "id")

	// 5. Create a task and start a run.
	resp, body = e.Do(http.MethodPost, "/api/tasks", map[string]any{
		"name":                      "Echo Task",
		"description":               "calls the echo tool",
		"prompt_template":           "Please echo the word hello",
		"default_profile_id":        profileID,
		"default_model_provider_id": providerID,
		"settings":                  map[string]any{"temperature": 0},
		"output_config":             map[string]any{"action": "log", "config": map[string]any{}},
	})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("create task = %d %s", resp.StatusCode, body)
	}
	createdTask := testutil.JSON(t, body)
	taskID, _ := createdTask["id"].(string)
	if taskID == "" {
		t.Fatalf("task response missing id: %s", body)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.App.Runner.Start(ctx)
	defer e.App.Runner.Stop()

	resp, body = e.Do(http.MethodPost, "/api/tasks/"+taskID+"/run", map[string]any{})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("run = %d %s", resp.StatusCode, body)
	}

	// 6. Wait for completion.
	deadline := time.Now().Add(20 * time.Second)
	var status, output string
	for time.Now().Before(deadline) {
		var out *string
		err := e.DB.QueryRow(t.Context(), `SELECT status::text, output FROM runs WHERE task_id = $1 ORDER BY created_at DESC LIMIT 1`, taskID).Scan(&status, &out)
		if err == nil && out != nil {
			output = *out
		}
		if err == nil && (status == "completed" || status == "failed") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if status != "completed" {
		t.Fatalf("run status = %q output = %q", status, output)
	}
	if !strings.Contains(output, "final answer") {
		t.Fatalf("unexpected output: %q", output)
	}
	if !providerSrv.toolCalled.Load() {
		t.Fatal("expected the mock model to request a tool call")
	}
	if !mcpMock.called.Load() {
		t.Fatal("expected the MCP server tool to be invoked")
	}

	// Runs are visible through the API.
	resp, body = e.Do(http.MethodGet, "/api/runs", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("runs list = %d %s", resp.StatusCode, body)
	}
	runs := testutil.JSON(t, body)["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("runs = %s", body)
	}
	_ = admin
}

func nestedString(t *testing.T, obj map[string]any, path ...string) string {
	t.Helper()
	var cur any = obj
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = m[key]
	}
	s, _ := cur.(string)
	return s
}

// newMockMCPServer implements the subset of MCP used by the proxy.
func newMockMCPServer(t *testing.T) (*httptest.Server, *mockMCP) {
	t.Helper()
	mux := http.NewServeMux()
	holder := &mockMCP{}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var msg struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      any             `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch msg.Method {
		case "ping":
			result = map[string]any{}
		case "initialize":
			result = map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "mock-mcp", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name":        "echo",
				"description": "Echo text",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}},
					"required":   []any{"text"},
				},
			}}}
		case "tools/call":
			holder.called.Store(true)
			var params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(msg.Params, &params)
			text, _ := params.Arguments["text"].(string)
			result = map[string]any{
				"content": []any{map[string]any{"type": "text", "text": "echo:" + text}},
				"isError": false,
			}
		default:
			writeRPCError(w, msg.ID, -32601, "Method not found")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, holder
}

type mockMCP struct{ called atomic.Bool }

func writeRPCError(w http.ResponseWriter, id any, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}

// newMockOpenAI returns a tool call on the first request and a final text
// answer once the tool result is present.
func newMockOpenAI(t *testing.T, toolName string) *mockOpenAI {
	t.Helper()
	m := &mockOpenAI{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		hasToolResult := false
		for _, msg := range req.Messages {
			if msg.Role == "tool" {
				hasToolResult = true
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if !hasToolResult {
			m.toolCalled.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{
						"role":    "assistant",
						"content": nil,
						"tool_calls": []any{map[string]any{
							"id":   "call_1",
							"type": "function",
							"function": map[string]any{
								"name":      toolName,
								"arguments": `{"text":"hello"}`,
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "final answer: echo:hello"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 8, "total_tokens": 28},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	m.URL = srv.URL
	return m
}

type mockOpenAI struct {
	URL        string
	toolCalled atomic.Bool
}
