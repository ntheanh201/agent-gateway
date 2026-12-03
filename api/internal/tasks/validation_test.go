package tasks_test

import (
	"encoding/json"
	"strings"
	"testing"

	"mcp-relay/api/internal/tasks"
)

func TestSlugify(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"spec 1", "Daily Report: Q1/Q2!", "daily-report-q1q2"},
		{"spec 2", "  spaced  out ", "-spaced-out-"},
		{"spec 3", "snake_case", "snakecase"},
		{"spec 4", "Café au lait", "caf-au-lait"},
		{"spec 5", "!!!", ""},
		{"collapse whitespace runs", "a b", "a-b"},
		{"double space collides", "a  b", "a-b"},
		{"trailing punctuation", "Report!", "report"},
		{"uppercase", "ABC", "abc"},
		{"tabs and newlines", "a\tb\nc", "a-b-c"},
		{"dashes preserved", "a--b", "a--b"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tasks.Slugify(tc.in); got != tc.want {
				t.Fatalf("Slugify(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
	if got := tasks.TaskSlug("alice", "Daily Report"); got != "alice/daily-report" {
		t.Fatalf("TaskSlug = %q", got)
	}
	if got := tasks.TaskSlug("alice", "!!!"); got != "alice/" {
		t.Fatalf("TaskSlug empty = %q", got)
	}
}

func TestGetJSONDepth(t *testing.T) {
	tests := []struct {
		value string
		want  int
	}{
		{`1`, 0},
		{`{}`, 0},
		{`{"a":1}`, 1},
		{`{"a":{"b":1}}`, 2},
		{`{"a":[{"b":{"c":1}}]}`, 4},
		{`{"a":{},"b":{"c":{"d":1}}}`, 3},
	}
	for _, tc := range tests {
		var v any
		if err := json.Unmarshal([]byte(tc.value), &v); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.value, err)
		}
		if got := tasks.GetJSONDepth(v, 0); got != tc.want {
			t.Fatalf("GetJSONDepth(%s) = %d, want %d", tc.value, got, tc.want)
		}
	}
}

func TestValidateOutputConfig(t *testing.T) {
	tests := []struct {
		name string
		cfg  *tasks.OutputConfig
		want string
	}{
		{"nil config", nil, ""},
		{"log", &tasks.OutputConfig{Action: "log", Config: map[string]any{}}, ""},
		{"email missing address", &tasks.OutputConfig{Action: "email", Config: map[string]any{}}, "Email address is required for email output"},
		{"email present", &tasks.OutputConfig{Action: "email", Config: map[string]any{"email": "a@b.co"}}, ""},
		{"webhook missing url", &tasks.OutputConfig{Action: "webhook", Config: map[string]any{}}, "URL is required for webhook output"},
		{"webhook bad protocol", &tasks.OutputConfig{Action: "webhook", Config: map[string]any{"url": "ftp://example.com/x"}}, "Webhook URL must use HTTP or HTTPS protocol"},
		{"webhook invalid format", &tasks.OutputConfig{Action: "webhook", Config: map[string]any{"url": "not a url"}}, "Invalid webhook URL format"},
		{"webhook hostname too long", &tasks.OutputConfig{Action: "webhook", Config: map[string]any{"url": "http://" + strings.Repeat("a", 255) + ".com/x"}}, "Webhook URL blocked: hostname too long (259 chars)"},
		{"webhook valid", &tasks.OutputConfig{Action: "webhook", Config: map[string]any{"url": "https://example.com/hook"}}, ""},
		{"task missing slug", &tasks.OutputConfig{Action: "task", Config: map[string]any{}}, "Target task slug is required for task output"},
		{"task bad slug", &tasks.OutputConfig{Action: "task", Config: map[string]any{"task": "nodash"}}, "Task slug must be in format: username/taskname"},
		{"task good slug", &tasks.OutputConfig{Action: "task", Config: map[string]any{"task": "alice/next-task"}}, ""},
		{"schema invalid json", &tasks.OutputConfig{Action: "structured", Config: map[string]any{"schema": "{"}}, "Invalid JSON schema"},
		{"schema too deep", &tasks.OutputConfig{Action: "structured", Config: map[string]any{"schema": deepSchema(21)}}, "Schema exceeds maximum nesting depth of 20"},
		{"schema too large", &tasks.OutputConfig{Action: "structured", Config: map[string]any{"schema": `{"a":"` + strings.Repeat("x", 10000) + `"}`}}, "Schema exceeds maximum size of 10000 bytes"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tasks.ValidateOutputConfig(tc.cfg); got != tc.want {
				t.Fatalf("ValidateOutputConfig() = %q, want %q", got, tc.want)
			}
		})
	}
}

// deepSchema builds a schema object nested n levels deep.
func deepSchema(depth int) string {
	inner := `{"type":"string"}`
	for i := 0; i < depth; i++ {
		inner = `{"type":"object","properties":{"a":` + inner + `}}`
	}
	return inner
}

func TestValidateAgainstSchema(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"a": map[string]any{"type": "number"},
			"b": map[string]any{"type": "string", "minLength": 2},
		},
		"required": []any{"a"},
	}
	if msg := tasks.ValidateAgainstSchema(schema, map[string]any{"a": float64(1), "b": "ok"}); msg != "" {
		t.Fatalf("expected valid, got %q", msg)
	}
	if msg := tasks.ValidateAgainstSchema(schema, map[string]any{"b": "ok"}); msg != " must have required property 'a'" {
		t.Fatalf("unexpected message %q", msg)
	}
	if msg := tasks.ValidateAgainstSchema(schema, map[string]any{"a": "x"}); msg != "/a must be number" {
		t.Fatalf("unexpected message %q", msg)
	}
	if msg := tasks.ValidateAgainstSchema(schema, map[string]any{"a": float64(1), "b": "x"}); msg != "/b must NOT have fewer than 2 characters" {
		t.Fatalf("unexpected message %q", msg)
	}
}

func TestParseOutputSchema(t *testing.T) {
	// Missing/invalid schema falls back to the default required-result schema.
	for _, input := range []any{nil, "{", 42} {
		parsed := tasks.ParseOutputSchema(input)
		m := parsed.(map[string]any)
		required := m["required"].([]any)
		if len(required) != 1 || required[0] != "result" {
			t.Fatalf("expected default schema for %v, got %v", input, parsed)
		}
	}
	parsed := tasks.ParseOutputSchema(`{"type":"object","required":["x"]}`)
	m := parsed.(map[string]any)
	if m["required"].([]any)[0] != "x" {
		t.Fatalf("custom schema not parsed: %v", m)
	}
}
