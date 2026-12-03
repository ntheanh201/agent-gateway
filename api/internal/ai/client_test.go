package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAIRequestUsesToolCallWireFormat(t *testing.T) {
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()

	client, err := NewClient(Provider{
		Type:    "openai-compatible",
		BaseURL: srv.URL + "/v1",
		Model:   "test-model",
		Secrets: Secrets{Key: "sk-test"},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.Generate(context.Background(), Request{
		Model:  "test-model",
		System: "be helpful",
		Messages: []Message{
			{Role: "user", Content: "create a page"},
			{Role: "assistant", Content: "creating", ToolCalls: []ToolCall{{
				ID: "call_1", Name: "notion_create_pages", Arguments: `{"pages":[]}`,
			}}},
			{Role: "tool", Content: `{"ok":true}`, ToolCallID: "call_1", Name: "notion_create_pages"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	messages, ok := captured["messages"].([]any)
	if !ok || len(messages) != 4 {
		t.Fatalf("unexpected messages: %#v", captured["messages"])
	}
	assistant := messages[2].(map[string]any)
	calls, ok := assistant["tool_calls"].([]any)
	if !ok || len(calls) != 1 {
		t.Fatalf("assistant tool_calls = %#v", assistant["tool_calls"])
	}
	call := calls[0].(map[string]any)
	if call["id"] != "call_1" || call["type"] != "function" {
		t.Fatalf("tool call must use id/type fields: %#v", call)
	}
	fn, ok := call["function"].(map[string]any)
	if !ok {
		t.Fatalf("tool call must nest name/arguments under function: %#v", call)
	}
	if fn["name"] != "notion_create_pages" || fn["arguments"] != `{"pages":[]}` {
		t.Fatalf("unexpected function: %#v", fn)
	}
	if _, exists := call["name"]; exists {
		t.Fatalf("provider-agnostic name must not leak into the OpenAI tool_call: %#v", call)
	}

	toolMsg := messages[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_1" {
		t.Fatalf("unexpected tool message: %#v", toolMsg)
	}
	if _, exists := toolMsg["name"]; exists {
		t.Fatalf("OpenAI tool messages must not include name: %#v", toolMsg)
	}
}

func TestHTTPStatusErrorFriendlyMessages(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "openai error object",
			body: `{"error":{"message":"The supported API model names are deepseek-flash, deepseek-v4-pro, but you passed deepseek-flash1. (request_id: bd31687c-b036-4071-8d5a-a8459a35a217)","type":"invalid_request_error","param":null,"code":"invalid_request_error"}}`,
			want: `Provider request failed (HTTP 400): The supported API model names are deepseek-flash, deepseek-v4-pro, but you passed deepseek-flash1. (request_id: bd31687c-b036-4071-8d5a-a8459a35a217)`,
		},
		{
			name: "anthropic error object",
			body: `{"type":"error","error":{"type":"invalid_request_error","message":"model not found"}}`,
			want: "Provider request failed (HTTP 400): model not found",
		},
		{
			name: "top-level message",
			body: `{"message":"bad credentials"}`,
			want: "Provider request failed (HTTP 400): bad credentials",
		},
		{
			name: "plain text",
			body: "upstream unavailable",
			want: "Provider request failed (HTTP 400): upstream unavailable",
		},
		{
			name: "json without message is pretty printed",
			body: `{"ok":false,"code":42}`,
			want: "Provider request failed (HTTP 400): {\n  \"code\": 42,\n  \"ok\": false\n}",
		},
		{
			name: "empty body",
			body: "   ",
			want: "Provider request failed (HTTP 400)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := (&httpStatusError{Status: http.StatusBadRequest, Body: tc.body}).Error()
			if got != tc.want {
				t.Fatalf("unexpected message:\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestValidateReturnsFormattedProviderResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"The supported API model names are deepseek-flash, deepseek-v4-pro, but you passed deepseek-flash1.","type":"invalid_request_error","code":"invalid_request_error"}}`))
	}))
	defer srv.Close()

	result := Validate(context.Background(), Provider{
		Type:    "openai-compatible",
		BaseURL: srv.URL,
		Model:   "deepseek-flash1",
		Secrets: Secrets{Key: "sk-test"},
	})

	if result.Valid {
		t.Fatal("expected validation to fail")
	}
	if want := "Provider request failed (HTTP 400): The supported API model names are deepseek-flash, deepseek-v4-pro, but you passed deepseek-flash1."; result.Message != want {
		t.Fatalf("unexpected message:\n got: %q\nwant: %q", result.Message, want)
	}
	wantResponse := `{
  "error": {
    "code": "invalid_request_error",
    "message": "The supported API model names are deepseek-flash, deepseek-v4-pro, but you passed deepseek-flash1.",
    "type": "invalid_request_error"
  }
}`
	if result.ProviderResponse != wantResponse {
		t.Fatalf("unexpected provider response:\n got: %q\nwant: %q", result.ProviderResponse, wantResponse)
	}
}
