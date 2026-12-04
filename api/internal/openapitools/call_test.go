package openapitools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-relay/api/internal/a2a"
	"mcp-relay/api/internal/security"
)

func mustParse(t *testing.T, spec string) *API {
	t.Helper()
	api, err := Parse([]byte(spec))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return api
}

func TestBuildPathQueryHeaderBody(t *testing.T) {
	api := mustParse(t, `{"openapi":"3.0.0","paths":{"/site/{id}/service/{service}":{"post":{
      "parameters":[
        {"name":"id","in":"path","required":true,"schema":{"type":"string"}},
        {"name":"service","in":"path","required":true,"schema":{"type":"string"}},
        {"name":"dry","in":"query","schema":{"type":"boolean"}},
        {"name":"tag","in":"query","schema":{"type":"string"}},
        {"name":"X-Trace","in":"header","schema":{"type":"string"}}],
      "requestBody":{"content":{"application/json":{"schema":{"type":"object",
        "properties":{"reason":{"type":"string"},"n":{"type":"integer"}}}}}}}}}}`)
	tool := api.Tools[0]
	path, query, headers, body, err := Build(tool, map[string]any{
		"id": "host/001", "service": "c1", "dry": true, "tag": []any{"a", "b"},
		"X-Trace": "abc", "reason": "upgrade", "n": float64(5),
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if path != "/site/host%2F001/service/c1" {
		t.Errorf("path: %s", path)
	}
	if got := query.Encode(); got != "dry=true&tag=a&tag=b" {
		t.Errorf("query: %s", got)
	}
	if headers.Get("X-Trace") != "abc" {
		t.Errorf("header: %v", headers)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("body: %s %v", body, err)
	}
	if decoded["reason"] != "upgrade" || decoded["n"] != float64(5) {
		t.Errorf("body: %#v", decoded)
	}
}

func TestBuildRequiresPathAndBody(t *testing.T) {
	api := mustParse(t, `{"openapi":"3.0.0","paths":{"/w":{"post":{
      "parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}],
      "requestBody":{"required":true,"content":{"application/json":{"schema":{"type":"object",
        "required":["reason"],"properties":{"reason":{"type":"string"}}}}}}}}}}`)
	tool := api.Tools[0]
	if _, _, _, _, err := Build(tool, map[string]any{"reason": "x"}); err == nil || !strings.Contains(err.Error(), "path parameter") {
		t.Fatalf("missing path: %v", err)
	}
	if _, _, _, _, err := Build(tool, map[string]any{"id": "1"}); err == nil || !strings.Contains(err.Error(), `"reason"`) {
		t.Fatalf("missing body property: %v", err)
	}
}

func TestAuthApplied(t *testing.T) {
	header := http.Header{}
	Auth{Type: "bearer", Token: "tok"}.apply(header)
	if header.Get("Authorization") != "Bearer tok" {
		t.Fatalf("bearer: %v", header)
	}
	header = http.Header{}
	Auth{Type: "header", Header: "X-API-Key", Token: "k"}.apply(header)
	if header.Get("X-API-Key") != "k" {
		t.Fatalf("header: %v", header)
	}
	header = http.Header{}
	Auth{Type: "basic", Username: "u", Password: "p"}.apply(header)
	if header.Get("Authorization") != "Basic dTpw" {
		t.Fatalf("basic: %v", header)
	}
}

func TestParseAuthUnseals(t *testing.T) {
	sealed, err := security.IronSeal("secret-token", "iron-secret")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"type": "bearer", "token": sealed})
	auth, err := ParseAuth(raw, "iron-secret")
	if err != nil {
		t.Fatal(err)
	}
	if auth.Token != "secret-token" {
		t.Fatalf("token not unsealed: %q", auth.Token)
	}
	if _, err := ParseAuth([]byte(`{"type":"bearer"}`), "x"); err == nil {
		t.Fatal("bearer without a token must be refused")
	}
}

const callSpec = `{"openapi":"3.0.0","servers":[{"url":"http://example.test"}],"paths":{
  "/sites":{"get":{"operationId":"list_sites","parameters":[
     {"name":"city","in":"query","schema":{"type":"string"}}]}},
  "/maintenance-window/{id}":{"delete":{"operationId":"close_window","parameters":[
     {"name":"id","in":"path","required":true,"schema":{"type":"string"}}]}}}}`

func TestBackendCallToolSendsAuthAndRendersJSON(t *testing.T) {
	var gotPath, gotQuery, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotAuth = r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"sites":[{"id":"svc-001"}],"count":1}`)
	}))
	defer server.Close()

	backend, err := NewBackend("site", server.URL, []byte(callSpec),
		Auth{Type: "bearer", Token: "demo-key"}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := backend.CallTool(context.Background(), "list_sites", json.RawMessage(`{"city":"Hanoi"}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if gotPath != "/sites" || gotQuery != "city=Hanoi" || gotAuth != "Bearer demo-key" {
		t.Fatalf("request: path=%s query=%s auth=%s", gotPath, gotQuery, gotAuth)
	}
	var result struct {
		Content           []struct{ Text string }
		StructuredContent map[string]any `json:"structuredContent"`
		IsError           bool
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.IsError || result.StructuredContent["count"] != float64(1) {
		t.Fatalf("result: %s", raw)
	}
	if len(result.Content) != 1 || !strings.Contains(result.Content[0].Text, `"svc-001"`) {
		t.Fatalf("text content: %s", raw)
	}
}

func TestBackendHTTPErrorIsToolError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"no site ZZZ"}`, http.StatusNotFound)
	}))
	defer server.Close()
	backend, err := NewBackend("site", server.URL, []byte(callSpec), Auth{Type: "none"}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := backend.CallTool(context.Background(), "close_window", map[string]any{"id": "MW-1"})
	if err != nil {
		t.Fatalf("transport errors only: %v", err)
	}
	var result struct {
		Content []struct{ Text string }
		IsError bool
	}
	_ = json.Unmarshal(raw, &result)
	if !result.IsError || !strings.Contains(result.Content[0].Text, "HTTP 404") {
		t.Fatalf("result: %s", raw)
	}
}

func TestBackendResponseLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", MaxResponseBytes+10))
	}))
	defer server.Close()
	backend, err := NewBackend("site", server.URL, []byte(callSpec), Auth{Type: "none"}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = backend.CallTool(context.Background(), "list_sites", nil)
	if err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("limit: %v", err)
	}
}

func TestBackendSSRFRefused(t *testing.T) {
	reached := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
	}))
	defer server.Close()

	guarded := &http.Client{Transport: a2a.NewTransport(func() []string { return nil })}
	backend, err := NewBackend("site", server.URL, []byte(callSpec), Auth{Type: "none"}, guarded)
	if err != nil {
		t.Fatal(err)
	}
	_, err = backend.CallTool(context.Background(), "list_sites", nil)
	if err == nil || !strings.Contains(err.Error(), "private or reserved") {
		t.Fatalf("SSRF not refused: %v", err)
	}
	if reached {
		t.Fatal("the guarded client reached the upstream")
	}

	// The same host is reachable when it is listed for internal use.
	allowed := &http.Client{Transport: a2a.NewTransport(func() []string { return []string{"127.0.0.1"} })}
	backend, err = NewBackend("site", server.URL, []byte(callSpec), Auth{Type: "none"}, allowed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.CallTool(context.Background(), "list_sites", nil); err != nil {
		t.Fatalf("listed internal host refused: %v", err)
	}
}

func TestNewBackendValidatesBaseURL(t *testing.T) {
	for _, base := range []string{"ftp://x", "http://user:pw@x", "http://x/#f"} {
		if _, err := NewBackend("s", base, []byte(callSpec), Auth{Type: "none"}, nil); err == nil {
			t.Errorf("%s must be refused", base)
		}
	}
	// No base_url at all and no servers[] entry.
	if _, err := NewBackend("s", "", []byte(`{"openapi":"3.0.0","paths":{"/a":{"get":{}}}}`), Auth{Type: "none"}, nil); err == nil {
		t.Error("missing base URL must be refused")
	}
}
