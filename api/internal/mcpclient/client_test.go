package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPrefixTools(t *testing.T) {
	tools := []map[string]any{
		{"name": "search", "description": "Search things", "inputSchema": map[string]any{"type": "object"}},
		{"name": "bare", "inputSchema": map[string]any{"type": "object"}},
		{"name": "nulled", "description": nil},
	}
	out := PrefixTools("stripe", tools)
	if out[0]["name"] != "stripe_search" || out[0]["description"] != "[stripe] Search things" {
		t.Fatalf("unexpected prefix: %#v", out[0])
	}
	if out[0]["inputSchema"] == nil {
		t.Fatalf("inputSchema dropped")
	}
	if out[1]["description"] != "[stripe] undefined" {
		t.Fatalf("undefined description: %#v", out[1]["description"])
	}
	if out[2]["description"] != "[stripe] null" {
		t.Fatalf("null description: %#v", out[2]["description"])
	}
}

func TestCanonicalURI(t *testing.T) {
	cases := map[string]string{
		"HTTPS://Example.COM/MCP":         "https://example.com/MCP",
		"https://example.com/":            "https://example.com",
		"https://example.com/mcp/#frag":   "https://example.com/mcp/",
		"http://User:Pass@EXAMPLE.com/a/": "http://User:Pass@example.com/a/",
		"not a url":                       "not a url",
	}
	for in, want := range cases {
		if got := CanonicalURI(in); got != want {
			t.Errorf("CanonicalURI(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseSSE(t *testing.T) {
	stream := "event: endpoint\ndata: /messages?sid=1\n\n" +
		": heartbeat\n\n" +
		"event: message\ndata: {\"a\":1}\ndata: second\n\n" +
		"data: noevent\n\n"
	var got []Event
	if err := ParseSSE(strings.NewReader(stream), func(ev Event) error {
		got = append(got, ev)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d events: %#v", len(got), got)
	}
	if got[0].Event != "endpoint" || got[0].Data != "/messages?sid=1" {
		t.Fatalf("bad endpoint event: %#v", got[0])
	}
	if got[1].Event != "message" || got[1].Data != "{\"a\":1}\nsecond" {
		t.Fatalf("bad message event: %#v", got[1])
	}
	if got[2].Event != "" || got[2].Data != "noevent" {
		t.Fatalf("bad data-only event: %#v", got[2])
	}
}

func TestStreamableClient(t *testing.T) {
	var (
		mu       sync.Mutex
		seenAuth []string
		requests []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusOK)
			return
		}
		var msg map[string]any
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &msg); err != nil {
			http.Error(w, "bad json", 400)
			return
		}
		method, _ := msg["method"].(string)
		mu.Lock()
		requests = append(requests, method)
		mu.Unlock()
		if method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "sid-1")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": msg["id"],
				"result": map[string]any{
					"protocolVersion": "2025-06-18",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "fake", "version": "1"},
				},
			})
			return
		}
		if method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		switch method {
		case "tools/list":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": msg["id"],
				"result": map[string]any{"tools": []map[string]any{
					{"name": "echo", "description": "Echo", "inputSchema": map[string]any{"type": "object"}},
				}},
			})
		case "tools/call":
			params := msg["params"].(map[string]any)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": msg["id"],
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("called %s", params["name"])}},
					"isError": false,
				},
			})
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": msg["id"],
				"error": map[string]any{"code": -32601, "message": "nope"},
			})
		}
	}))
	defer srv.Close()

	client := New(ServerConfig{
		Name: "srv", Endpoint: srv.URL,
		Headers:     map[string]string{"X-Custom": "secret"},
		AccessToken: "token-1234567890",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Connect(ctx); err != nil {
		t.Fatalf("connect: %v", err)
	}
	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(tools) != 1 || tools[0]["name"] != "echo" {
		t.Fatalf("tools: %#v", tools)
	}
	res, err := client.CallTool(ctx, "echo", map[string]any{"x": 1})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !strings.Contains(string(res), "called echo") {
		t.Fatalf("result: %s", res)
	}
	if err := client.Close(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, a := range seenAuth {
		if a != "Bearer token-1234567890" {
			t.Fatalf("OAuth mode must replace headers, got Authorization %q", a)
		}
	}
	if len(requests) < 3 || requests[0] != "initialize" || requests[1] != "notifications/initialized" {
		t.Fatalf("unexpected request sequence: %v", requests)
	}
}

func TestSSEFallback(t *testing.T) {
	msgCh := make(chan []byte, 16)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/":
			// Streamable HTTP is not supported.
			w.WriteHeader(http.StatusMethodNotAllowed)
		case r.Method == http.MethodGet && r.URL.Path == "/":
			flusher, _ := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: endpoint\ndata: %s/messages\n\n", srvURL)
			if flusher != nil {
				flusher.Flush()
			}
			for {
				select {
				case <-r.Context().Done():
					return
				case raw := <-msgCh:
					fmt.Fprintf(w, "event: message\ndata: %s\n\n", raw)
					if flusher != nil {
						flusher.Flush()
					}
				}
			}
		case r.Method == http.MethodPost && r.URL.Path == "/messages":
			var msg map[string]any
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &msg)
			method, _ := msg["method"].(string)
			if method == "notifications/initialized" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			var result any
			switch method {
			case "initialize":
				result = map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{"tools": map[string]any{}},
				}
			case "tools/list":
				result = map[string]any{"tools": []map[string]any{{"name": "sse-tool"}}}
			default:
				result = map[string]any{}
			}
			resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": result})
			w.WriteHeader(http.StatusAccepted)
			msgCh <- resp
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	client := New(ServerConfig{Name: "sse", Endpoint: srv.URL})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Connect(ctx); err != nil {
		t.Fatalf("fallback connect: %v", err)
	}
	defer client.Close(ctx)
	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(tools) != 1 || tools[0]["name"] != "sse-tool" {
		t.Fatalf("tools: %#v", tools)
	}
}

func TestProxyCallToolSplitting(t *testing.T) {
	p := NewProxy([]ServerConfig{{Name: "my", Endpoint: "http://127.0.0.1:1"}})
	if _, err := p.CallTool(context.Background(), "nodashes", nil); err == nil || !strings.Contains(err.Error(), "Invalid tool name format") {
		t.Fatalf("expected invalid format, got %v", err)
	}
	if _, err := p.CallTool(context.Background(), "missing_tool", nil); err == nil || !strings.Contains(err.Error(), "Server not found: missing") {
		t.Fatalf("expected missing server, got %v", err)
	}
}

func TestSealWithTTLRoundTrip(t *testing.T) {
	sealed, err := SealWithTTL("test_session", "0123456789abcdef0123456789abcdef", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, "Fe26.2*") {
		t.Fatalf("prefix: %s", sealed)
	}
	parts := strings.Split(sealed, "*")
	if len(parts) != 8 || parts[5] == "" {
		t.Fatalf("expected expiration component: %s", sealed)
	}
	value, err := UnsealString(sealed, "0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if value != "test_session" {
		t.Fatalf("value: %q", value)
	}
	if _, err := UnsealString(sealed, "wrong-secret"); err == nil {
		t.Fatal("expected bad password to fail")
	}
	expired, err := SealWithTTL("test_session", "0123456789abcdef0123456789abcdef", -time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UnsealString(expired, "0123456789abcdef0123456789abcdef"); err == nil ||
		!strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected expired error, got %v", err)
	}
}

func TestWriteEventFraming(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteEvent(&buf, "message", `{"jsonrpc":"2.0"}`); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "event: message\ndata: {\"jsonrpc\":\"2.0\"}\n\n"; got != want {
		t.Fatalf("WriteEvent = %q, want %q", got, want)
	}
	buf.Reset()
	if err := WriteData(&buf, "line1\nline2"); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "data: line1\ndata: line2\n\n"; got != want {
		t.Fatalf("WriteData = %q, want %q", got, want)
	}
}
