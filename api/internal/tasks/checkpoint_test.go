package tasks

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mcp-relay/api/internal/ai"
)

func TestParseCheckpointNodeFormat(t *testing.T) {
	raw := []byte(`{
		"status": "running",
		"messages": [
			{"role":"assistant","content":[
				{"type":"text","text":"Let me look that up."},
				{"type":"tool-call","toolCallId":"call_abc","toolName":"github_get_issue","input":{"number":12}}
			]},
			{"role":"tool","content":[
				{"type":"tool-result","toolCallId":"call_abc","toolName":"github_get_issue","output":{"type":"text","value":"Issue #12"}}
			]}
		],
		"steps": [],
		"system": "You are a helpful AI assistant",
		"index": 0
	}`)
	cp, resuming := parseCheckpoint(raw)
	if !resuming {
		t.Fatal("expected resuming")
	}
	if cp.Status != "running" || cp.System != "You are a helpful AI assistant" {
		t.Fatalf("unexpected checkpoint %+v", cp)
	}
	if len(cp.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d: %+v", len(cp.Messages), cp.Messages)
	}
	assistant := cp.Messages[0]
	if assistant.Role != "assistant" || assistant.Content != "Let me look that up." {
		t.Fatalf("unexpected assistant message %+v", assistant)
	}
	if len(assistant.ToolCalls) != 1 || assistant.ToolCalls[0].Name != "github_get_issue" ||
		assistant.ToolCalls[0].ID != "call_abc" || assistant.ToolCalls[0].Arguments != `{"number":12}` {
		t.Fatalf("unexpected tool calls %+v", assistant.ToolCalls)
	}
	tool := cp.Messages[1]
	if tool.Role != "tool" || tool.Content != "Issue #12" || tool.ToolCallID != "call_abc" {
		t.Fatalf("unexpected tool message %+v", tool)
	}
}

func TestParseCheckpointRoundTrip(t *testing.T) {
	original := &Checkpoint{
		Status: "ready",
		Messages: []ai.Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "calling", ToolCalls: []ai.ToolCall{{ID: "c1", Name: "tool", Arguments: `{"a":1}`}}},
			{Role: "tool", Content: "result", ToolCallID: "c1", Name: "tool"},
			{Role: "assistant", Content: "done"},
		},
		Steps:  []json.RawMessage{},
		System: "sys",
		Index:  0,
	}
	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	cp, resuming := parseCheckpoint(encoded)
	if !resuming || cp.Status != "ready" {
		t.Fatalf("unexpected checkpoint status %+v", cp)
	}
	if len(cp.Messages) != 5 {
		t.Fatalf("expected 5 messages, got %d", len(cp.Messages))
	}
	if cp.Messages[2].ToolCalls[0].Arguments != `{"a":1}` {
		t.Fatalf("tool call arguments lost: %+v", cp.Messages[2].ToolCalls)
	}
	if cp.Messages[3].ToolCallID != "c1" {
		t.Fatalf("tool call id lost: %+v", cp.Messages[3])
	}
}

func TestParseCheckpointEmptyMeansFresh(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte(``), []byte(`{}`), []byte(`{"status":""}`)} {
		cp, resuming := parseCheckpoint(raw)
		if resuming {
			t.Fatalf("expected fresh run for %q", raw)
		}
		if cp == nil || cp.Messages == nil {
			t.Fatalf("expected initialized checkpoint for %q", raw)
		}
	}
}

func TestCheckpointRequestMessages(t *testing.T) {
	cp := &Checkpoint{
		Messages: []ai.Message{
			{Role: "system", Content: "system one"},
			{Role: "user", Content: "hi"},
			{Role: "system", Content: "system two"},
			{Role: "assistant", Content: "hello"},
		},
	}
	system, messages := cp.requestMessages()
	if system != "system one\n\nsystem two" {
		t.Fatalf("system = %q", system)
	}
	if len(messages) != 2 || messages[0].Role != "user" || messages[1].Role != "assistant" {
		t.Fatalf("unexpected messages %+v", messages)
	}

	// Fallback to checkpoint.system when no system message is present.
	cp2 := &Checkpoint{
		System:   "fallback",
		Messages: []ai.Message{{Role: "user", Content: "hi"}},
	}
	if system, _ := cp2.requestMessages(); system != "fallback" {
		t.Fatalf("system fallback = %q", system)
	}
}

func TestBackoffDuration(t *testing.T) {
	tests := []struct {
		n    int
		want time.Duration
	}{
		{1, 634 * time.Millisecond},
		// Values measured from the Node formula.
		{2, 1256 * time.Millisecond},
		{3, 1855 * time.Millisecond},
		{5, 2951 * time.Millisecond},
		{10, 5000 * time.Millisecond},
		{20, 7048 * time.Millisecond},
		{50, 8743 * time.Millisecond},
		{100, 9365 * time.Millisecond},
	}
	for _, tc := range tests {
		if got := backoffDuration(tc.n); got != tc.want {
			t.Fatalf("backoffDuration(%d) = %v, want %v", tc.n, got, tc.want)
		}
	}
}

func TestBuildFollowUpPrompt(t *testing.T) {
	executions := []toolExecution{
		{
			Call:      ai.ToolCall{Name: "github_get_issue"},
			Input:     map[string]any{"number": float64(12)},
			Formatted: "Issue #12",
		},
		{
			Call:      ai.ToolCall{Name: "boom"},
			Formatted: map[string]any{"error": "failed"},
			Err:       errFake,
		},
	}
	got := buildFollowUpPrompt("Summarise issue 12", executions)
	want := `Original request: "Summarise issue 12"

Tool execution results:
Tool: github_get_issue
Input: {
  "number": 12
}
Output: "Issue #12"

Tool: boom
Input: null
Output: {
  "error": "failed"
}

Please provide a comprehensive response to the original request based on the tool execution results above.`
	if got != want {
		t.Fatalf("follow-up prompt mismatch\n got:\n%s\nwant:\n%s", got, want)
	}
}

var errFake = &fakeError{}

type fakeError struct{}

func (e *fakeError) Error() string { return "failed" }

func TestBuildSystemPrompt(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	prompt := buildSystemPrompt(now)
	if !strings.Contains(prompt, "Current Date: 2026-01-02") {
		t.Fatalf("missing date in prompt")
	}
	if !strings.Contains(prompt, "with out help") {
		t.Fatalf("missing preserved typo")
	}
	if !strings.HasPrefix(prompt, "You are a helpful AI assistant with access to various external tools and APIs.") {
		t.Fatalf("unexpected prefix: %q", prompt[:80])
	}
}

func TestTaskModelSettings(t *testing.T) {
	maxTokens, temperature := taskModelSettings(map[string]any{
		"max_tokens":  float64(1024),
		"temperature": float64(0),
	})
	if maxTokens != 1024 {
		t.Fatalf("maxTokens = %d", maxTokens)
	}
	if temperature == nil || *temperature != 0 {
		t.Fatalf("temperature = %v", temperature)
	}
	maxTokens, temperature = taskModelSettings(map[string]any{})
	if maxTokens != 0 || temperature != nil {
		t.Fatalf("expected unset, got %d/%v", maxTokens, temperature)
	}
	_, temperature = taskModelSettings(map[string]any{"temperature": float64(0.2)})
	if temperature == nil || *temperature != 0.2 {
		t.Fatalf("temperature = %v", temperature)
	}
}
