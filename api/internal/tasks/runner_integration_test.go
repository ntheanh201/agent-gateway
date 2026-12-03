package tasks_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mcp-relay/api/internal/ai"
	"mcp-relay/api/internal/modelproviders"
	"mcp-relay/api/internal/profilemcp"
	"mcp-relay/api/internal/tasks"
	"mcp-relay/api/internal/testutil"
)

const (
	harnessUserID     = "11111111-1111-4111-8111-111111111111"
	harnessProfileID  = "22222222-2222-4222-8222-222222222222"
	harnessProviderID = "33333333-3333-4333-8333-333333333333"
)

// The profile MCP executor satisfies the runner's narrow tool interface
// directly, so app wiring can pass it without an adapter.
var _ tasks.ToolExecutor = (*profilemcp.Executor)(nil)

// fakeProvider is an OpenAI-compatible /v1/chat/completions server.
type fakeProvider struct {
	mu       sync.Mutex
	requests []map[string]any
	respond  func(call int, request map[string]any) (int, any)
}

func (f *fakeProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var request map[string]any
	_ = json.NewDecoder(r.Body).Decode(&request)
	f.mu.Lock()
	f.requests = append(f.requests, request)
	call := len(f.requests)
	f.mu.Unlock()

	status := http.StatusOK
	var response any
	if f.respond != nil {
		status, response = f.respond(call, request)
	} else {
		response = textResponse("ok")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}

func (f *fakeProvider) request(i int) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.requests) {
		return nil
	}
	return f.requests[i]
}

func (f *fakeProvider) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func textResponse(text string) map[string]any {
	return map[string]any{
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": text},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
	}
}

func toolCallResponse(id, name, arguments string) map[string]any {
	return map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{
				"role":    "assistant",
				"content": nil,
				"tool_calls": []any{map[string]any{
					"id": id, "type": "function",
					"function": map[string]any{"name": name, "arguments": arguments},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
	}
}

type runnerHarness struct {
	t      *testing.T
	env    *testutil.Env
	log    *slog.Logger
	fake   *fakeProvider
	server *httptest.Server
}

func newRunnerHarness(t *testing.T) *runnerHarness {
	t.Helper()
	env := testutil.New(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctx := context.Background()
	env.SeedUser(harnessUserID, "alice@example.com", "alice", "Alice")
	if _, err := env.DB.Exec(ctx,
		`INSERT INTO profiles (id, name, user_id) VALUES ($1, 'default', $2)`,
		harnessProfileID, harnessUserID); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	fake := &fakeProvider{}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	providers := modelproviders.New(env.DB, env.Config, log)
	sealed, err := providers.EncryptSecrets(ai.Secrets{Key: "test-key"})
	if err != nil {
		t.Fatalf("seal secrets: %v", err)
	}
	if _, err := env.DB.Exec(ctx, `
		INSERT INTO model_providers (id, name, provider_type, base_url, settings, secrets)
		VALUES ($1, 'mock-openai', 'openai', $2, $3, $4)`,
		harnessProviderID, server.URL+"/v1",
		map[string]any{"model": "test-model"}, sealed); err != nil {
		t.Fatalf("seed provider: %v", err)
	}

	return &runnerHarness{t: t, env: env, log: log, fake: fake, server: server}
}

func (h *runnerHarness) runner(exec tasks.ToolExecutor) *tasks.Runner {
	return tasks.NewRunner(h.env.DB, h.env.Config, h.log, exec)
}

func (h *runnerHarness) createTask(slug, name, prompt string, settings map[string]any, outputConfig any) string {
	h.t.Helper()
	if settings == nil {
		settings = map[string]any{}
	}
	var output any
	if outputConfig != nil {
		raw, err := json.Marshal(outputConfig)
		if err != nil {
			h.t.Fatalf("marshal output config: %v", err)
		}
		output = json.RawMessage(raw)
	}
	var id string
	if err := h.env.DB.QueryRow(context.Background(), `
		INSERT INTO tasks (slug, name, prompt_template, default_profile_id,
			default_model_provider_id, settings, output_config, owner_id, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, true)
		RETURNING id`,
		slug, name, prompt, harnessProfileID, harnessProviderID, settings, output, harnessUserID,
	).Scan(&id); err != nil {
		h.t.Fatalf("seed task: %v", err)
	}
	return id
}

func (h *runnerHarness) createRun(taskID, name string, payload map[string]any, checkpoint any) string {
	h.t.Helper()
	if payload == nil {
		payload = map[string]any{}
	}
	checkpointRaw := []byte("{}")
	if checkpoint != nil {
		raw, err := json.Marshal(checkpoint)
		if err != nil {
			h.t.Fatalf("marshal checkpoint: %v", err)
		}
		checkpointRaw = raw
	}
	var id string
	if err := h.env.DB.QueryRow(context.Background(), `
		INSERT INTO runs (task_id, name, slug, profile_id, model_provider_id, payload, checkpoint, status, started_at)
		VALUES ($1, $2, $3, NULL, NULL, $4, $5, 'running', NOW())
		RETURNING id`,
		taskID, name, "alice/task/"+name, payload, checkpointRaw,
	).Scan(&id); err != nil {
		h.t.Fatalf("seed run: %v", err)
	}
	return id
}

func (h *runnerHarness) runForExecution(runID string) *tasks.Run {
	h.t.Helper()
	var (
		run        tasks.Run
		slug       *string
		checkpoint []byte
	)
	if err := h.env.DB.QueryRow(context.Background(), `
		SELECT id, task_id, name, slug, status::text, checkpoint FROM runs WHERE id = $1`, runID,
	).Scan(&run.ID, &run.TaskID, &run.Name, &slug, &run.Status, &checkpoint); err != nil {
		h.t.Fatalf("load run: %v", err)
	}
	run.Slug = slug
	run.Checkpoint = checkpoint
	return &run
}

type runSnapshot struct {
	Status         string
	Output         *string
	ToolCallsCount int
	InferenceTurns []tasks.InferenceTurn
	Checkpoint     []byte
}

func (h *runnerHarness) snapshot(runID string) runSnapshot {
	h.t.Helper()
	var (
		snap  runSnapshot
		turns []byte
	)
	if err := h.env.DB.QueryRow(context.Background(), `
		SELECT status::text, output, COALESCE(tool_calls_count, 0), inference_turns, checkpoint
		FROM runs WHERE id = $1`, runID,
	).Scan(&snap.Status, &snap.Output, &snap.ToolCallsCount, &turns, &snap.Checkpoint); err != nil {
		h.t.Fatalf("snapshot run: %v", err)
	}
	_ = json.Unmarshal(turns, &snap.InferenceTurns)
	snap.InferenceTurns = append([]tasks.InferenceTurn{}, snap.InferenceTurns...)
	return snap
}

type mockExecutor struct {
	mu     sync.Mutex
	tools  []ai.ToolDef
	calls  []mockCall
	result func(name string, args json.RawMessage) (string, error)
}

type mockCall struct {
	ProfileID string
	UserID    string
	Name      string
	Args      json.RawMessage
}

func (m *mockExecutor) ListTools(ctx context.Context, profileID, userID string) ([]ai.ToolDef, error) {
	return m.tools, nil
}

func (m *mockExecutor) CallTool(ctx context.Context, profileID, userID, toolName string, args json.RawMessage) (string, error) {
	m.mu.Lock()
	m.calls = append(m.calls, mockCall{ProfileID: profileID, UserID: userID, Name: toolName, Args: args})
	m.mu.Unlock()
	if m.result != nil {
		return m.result(toolName, args)
	}
	return "tool output", nil
}

func TestExecuteRunWithToolLoop(t *testing.T) {
	h := newRunnerHarness(t)
	taskID := h.createTask("alice/summarise", "Summarise", "Summarise {{topic}}", map[string]any{"max_tokens": float64(1024)}, nil)
	runID := h.createRun(taskID, "run-1", map[string]any{"topic": "sales"}, nil)

	h.fake.respond = func(call int, request map[string]any) (int, any) {
		if call == 1 {
			return http.StatusOK, toolCallResponse("call_1", "get_issue", `{"number":12}`)
		}
		return http.StatusOK, textResponse("Here is the summary")
	}
	executor := &mockExecutor{
		tools: []ai.ToolDef{{Name: "get_issue", Description: "Get an issue", Parameters: json.RawMessage(`{"type":"object"}`)}},
		result: func(name string, args json.RawMessage) (string, error) {
			if name != "get_issue" {
				t.Errorf("unexpected tool %q", name)
			}
			if string(args) != `{"number":12}` {
				t.Errorf("unexpected args %s", args)
			}
			return "Issue #12", nil
		},
	}

	runner := h.runner(executor)
	runner.ExecuteRun(context.Background(), h.runForExecution(runID))

	snap := h.snapshot(runID)
	if snap.Status != "completed" {
		t.Fatalf("status = %q, output=%v", snap.Status, deref(snap.Output))
	}
	if snap.Output == nil || *snap.Output != "Here is the summary" {
		t.Fatalf("output = %v", snap.Output)
	}
	if snap.ToolCallsCount != 1 {
		t.Fatalf("tool_calls_count = %d", snap.ToolCallsCount)
	}
	wantTypes := []string{"user", "tool_call", "tool_response", "assistant"}
	if len(snap.InferenceTurns) != len(wantTypes) {
		t.Fatalf("turns = %d: %+v", len(snap.InferenceTurns), snap.InferenceTurns)
	}
	for i, want := range wantTypes {
		if snap.InferenceTurns[i].Type != want {
			t.Fatalf("turn %d type = %q, want %q", i, snap.InferenceTurns[i].Type, want)
		}
	}
	if snap.InferenceTurns[0].Content != "Summarise sales" {
		t.Fatalf("expanded prompt = %q", snap.InferenceTurns[0].Content)
	}
	toolCall := snap.InferenceTurns[1]
	if toolCall.Content != "Called get_issue" || toolCall.ToolCall == nil {
		t.Fatalf("unexpected tool call turn %+v", toolCall)
	}
	if toolCall.ToolCall.Input != `{"number":12}` {
		t.Fatalf("tool input = %q", toolCall.ToolCall.Input)
	}
	if toolCall.ToolCall.Output != `"Issue #12"` {
		t.Fatalf("tool output = %q", toolCall.ToolCall.Output)
	}

	var checkpoint tasks.Checkpoint
	if err := json.Unmarshal(snap.Checkpoint, &checkpoint); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if checkpoint.Status != "ready" {
		t.Fatalf("checkpoint status = %q", checkpoint.Status)
	}
	if len(checkpoint.Messages) != 5 {
		t.Fatalf("checkpoint messages = %d: %+v", len(checkpoint.Messages), checkpoint.Messages)
	}
	if checkpoint.Messages[0].Role != "system" || !strings.Contains(checkpoint.Messages[0].Content, "Current Date:") {
		t.Fatalf("system prompt missing: %+v", checkpoint.Messages[0])
	}

	// First request: system + user messages, tools, max_tokens.
	first := h.fake.request(0)
	if first == nil {
		t.Fatal("no provider request recorded")
	}
	if got := first["max_tokens"]; got != float64(1024) {
		t.Fatalf("max_tokens = %v", got)
	}
	if _, ok := first["tools"]; !ok {
		t.Fatal("tools missing from request")
	}
	messages := first["messages"].([]any)
	if messages[0].(map[string]any)["role"] != "system" {
		t.Fatalf("missing system message: %v", messages)
	}
	if messages[1].(map[string]any)["content"] != "Summarise sales" {
		t.Fatalf("unexpected user message: %v", messages[1])
	}

	// Follow-up request carries the assistant tool call and the tool result.
	second := h.fake.request(1)
	secondMessages := second["messages"].([]any)
	var sawToolResult bool
	for _, message := range secondMessages {
		m := message.(map[string]any)
		if m["role"] == "tool" && m["content"] == "Issue #12" && m["tool_call_id"] == "call_1" {
			sawToolResult = true
		}
	}
	if !sawToolResult {
		t.Fatalf("tool result missing from second request: %v", secondMessages)
	}
	if len(executor.calls) != 1 || executor.calls[0].ProfileID != harnessProfileID || executor.calls[0].UserID != harnessUserID {
		t.Fatalf("executor calls = %+v", executor.calls)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestExecuteRunMultipleToolRounds(t *testing.T) {
	h := newRunnerHarness(t)
	taskID := h.createTask("alice/multi", "Multi", "Do {{thing}}", nil, nil)
	runID := h.createRun(taskID, "run-1", map[string]any{"thing": "it"}, nil)

	h.fake.respond = func(call int, request map[string]any) (int, any) {
		switch call {
		case 1:
			return http.StatusOK, toolCallResponse("call_1", "tool_a", `{"step":1}`)
		case 2:
			return http.StatusOK, toolCallResponse("call_2", "tool_b", `{"step":2}`)
		default:
			return http.StatusOK, textResponse("done after three rounds")
		}
	}
	executor := &mockExecutor{
		tools: []ai.ToolDef{{Name: "tool_a"}, {Name: "tool_b"}},
	}
	runner := h.runner(executor)
	runner.ExecuteRun(context.Background(), h.runForExecution(runID))

	if h.fake.count() != 3 {
		t.Fatalf("expected 3 provider calls (MAX_TOOL_ROUNDTRIPS loop), got %d", h.fake.count())
	}
	snap := h.snapshot(runID)
	if snap.Status != "completed" || snap.ToolCallsCount != 2 {
		t.Fatalf("status=%q tool_calls=%d", snap.Status, snap.ToolCallsCount)
	}
	if len(executor.calls) != 2 {
		t.Fatalf("executor calls = %d", len(executor.calls))
	}
	types := []string{}
	for _, turn := range snap.InferenceTurns {
		types = append(types, turn.Type)
	}
	want := "user tool_call tool_response tool_call tool_response assistant"
	if strings.Join(types, " ") != want {
		t.Fatalf("turns = %v", types)
	}
}

func TestExecuteRunResumesCheckpoint(t *testing.T) {
	h := newRunnerHarness(t)
	taskID := h.createTask("alice/resume", "Resume", "Original prompt that is not re-rendered", nil, nil)
	checkpoint := map[string]any{
		"status": "running",
		"messages": []any{
			map[string]any{"role": "system", "content": "resume system prompt"},
			map[string]any{"role": "user", "content": "resume user prompt"},
		},
		"steps":  []any{},
		"system": "resume system prompt",
		"index":  0,
	}
	runID := h.createRun(taskID, "run-1", nil, checkpoint)

	h.fake.respond = func(call int, request map[string]any) (int, any) {
		return http.StatusOK, textResponse("resumed answer")
	}
	runner := h.runner(nil)
	runner.ExecuteRun(context.Background(), h.runForExecution(runID))

	snap := h.snapshot(runID)
	if snap.Status != "completed" || snap.Output == nil || *snap.Output != "resumed answer" {
		t.Fatalf("status=%q output=%v", snap.Status, snap.Output)
	}
	// No fresh user inference turn is appended when resuming.
	if len(snap.InferenceTurns) != 1 || snap.InferenceTurns[0].Type != "assistant" {
		t.Fatalf("turns = %+v", snap.InferenceTurns)
	}
	first := h.fake.request(0)
	messages := first["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("expected system+user messages, got %v", messages)
	}
	if messages[0].(map[string]any)["content"] != "resume system prompt" {
		t.Fatalf("system = %v", messages[0])
	}
	if messages[1].(map[string]any)["content"] != "resume user prompt" {
		t.Fatalf("user = %v", messages[1])
	}
	if _, ok := first["tools"]; ok {
		t.Fatalf("unexpected tools in request: %v", first["tools"])
	}
}

func TestExecuteRunProviderFailure(t *testing.T) {
	h := newRunnerHarness(t)
	taskID := h.createTask("alice/fails", "Fails", "prompt", nil, nil)
	runID := h.createRun(taskID, "run-1", nil, nil)

	h.fake.respond = func(call int, request map[string]any) (int, any) {
		return http.StatusInternalServerError, map[string]any{"error": "boom"}
	}
	runner := h.runner(nil)
	runner.ExecuteRun(context.Background(), h.runForExecution(runID))

	snap := h.snapshot(runID)
	if snap.Status != "failed" {
		t.Fatalf("status = %q", snap.Status)
	}
	if snap.Output == nil || !strings.Contains(*snap.Output, "HTTP 500") {
		t.Fatalf("output = %v", snap.Output)
	}
}

func TestExecuteRunOutputWebhook(t *testing.T) {
	h := newRunnerHarness(t)
	h.env.Config.WebhookPolicyAllowInternal = []string{"*"}

	var (
		mu       sync.Mutex
		received []string
	)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received = append(received, string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	taskID := h.createTask("alice/webhook", "Webhook", "prompt", nil, map[string]any{
		"action": "webhook",
		"config": map[string]any{"url": receiver.URL},
	})
	runID := h.createRun(taskID, "run-1", nil, nil)

	h.fake.respond = func(call int, request map[string]any) (int, any) {
		if call == 1 {
			return http.StatusOK, textResponse("final answer")
		}
		return http.StatusOK, toolCallResponse("call_out", "output", `{"result":"payload"}`)
	}
	runner := h.runner(nil)
	runner.ExecuteRun(context.Background(), h.runForExecution(runID))

	snap := h.snapshot(runID)
	if snap.Status != "completed" {
		t.Fatalf("status = %q output=%v", snap.Status, derep(snap.Output))
	}
	if snap.Output == nil || *snap.Output != "final answer" {
		t.Fatalf("output = %v (runs.output must stay the assistant text)", snap.Output)
	}
	if snap.ToolCallsCount != 1 {
		t.Fatalf("tool_calls_count = %d", snap.ToolCallsCount)
	}
	mu.Lock()
	got := received
	mu.Unlock()
	if len(got) != 1 || got[0] != `{"result":"payload"}` {
		t.Fatalf("webhook bodies = %v", got)
	}
	var sawOutputTurn bool
	for _, turn := range snap.InferenceTurns {
		if turn.Type == "tool_call" && turn.Content == "Called output tool: output" {
			sawOutputTurn = true
		}
	}
	if !sawOutputTurn {
		t.Fatalf("output tool turns missing: %+v", snap.InferenceTurns)
	}
}

func derep(s *string) string { return deref(s) }

func TestExecuteRunOutputTaskChain(t *testing.T) {
	h := newRunnerHarness(t)
	targetID := h.createTask("alice/next", "Next", "Next {{topic}}", nil, nil)
	sourceID := h.createTask("alice/source", "Source", "Source", nil, map[string]any{
		"action": "task",
		"config": map[string]any{"task": "alice/next"},
	})
	runID := h.createRun(sourceID, "run-1", nil, nil)

	h.fake.respond = func(call int, request map[string]any) (int, any) {
		if call == 1 {
			return http.StatusOK, textResponse("chaining")
		}
		return http.StatusOK, toolCallResponse("call_out", "output", `{"topic":"x"}`)
	}
	runner := h.runner(nil)
	runner.ExecuteRun(context.Background(), h.runForExecution(runID))

	snap := h.snapshot(runID)
	if snap.Status != "completed" {
		t.Fatalf("status = %q output=%v", snap.Status, derep(snap.Output))
	}
	var (
		count   int
		payload []byte
		runName string
		runSlug *string
		status  string
	)
	if err := h.env.DB.QueryRow(context.Background(), `
		SELECT COUNT(*), MIN(payload::text), MIN(name), MIN(slug), MIN(status::text)
		FROM runs WHERE task_id = $1 AND name LIKE 'task-output-%'`, targetID,
	).Scan(&count, &payload, &runName, &runSlug, &status); err != nil {
		t.Fatalf("query chained run: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 chained run, got %d", count)
	}
	if strings.TrimSpace(string(payload)) != `{"topic": "x"}` {
		t.Fatalf("payload = %s", payload)
	}
	if !strings.HasPrefix(runName, "task-output-") {
		t.Fatalf("run name = %q", runName)
	}
	if runSlug == nil || !strings.HasPrefix(*runSlug, "alice/next/task-output-") {
		t.Fatalf("run slug = %v", runSlug)
	}
	if status != "pending" {
		t.Fatalf("chained run status = %q", status)
	}
}

func TestExecuteRunStructuredInvalidCompletes(t *testing.T) {
	h := newRunnerHarness(t)
	taskID := h.createTask("alice/structured", "Structured", "prompt", nil, map[string]any{
		"action": "structured",
		"config": map[string]any{"schema": `{"type":"object","properties":{"a":{"type":"number"}},"required":["a"]}`},
	})
	runID := h.createRun(taskID, "run-1", nil, nil)

	h.fake.respond = func(call int, request map[string]any) (int, any) {
		if call == 1 {
			return http.StatusOK, textResponse("assistant text")
		}
		return http.StatusOK, toolCallResponse("call_out", "output", `{"b":1}`)
	}
	runner := h.runner(nil)
	runner.ExecuteRun(context.Background(), h.runForExecution(runID))

	snap := h.snapshot(runID)
	if snap.Status != "completed" {
		t.Fatalf("status = %q", snap.Status)
	}
	if snap.ToolCallsCount != 0 {
		t.Fatalf("invalid structured output must not execute the tool, count=%d", snap.ToolCallsCount)
	}
}

func TestExecuteRunMissingProfileFails(t *testing.T) {
	h := newRunnerHarness(t)
	taskID := h.createTask("alice/noprofile", "NoProfile", "prompt", nil, nil)
	if _, err := h.env.DB.Exec(context.Background(),
		`UPDATE tasks SET default_profile_id = NULL WHERE id = $1`, taskID); err != nil {
		t.Fatalf("clear profile: %v", err)
	}
	runID := h.createRun(taskID, "run-1", nil, nil)

	runner := h.runner(nil)
	runner.ExecuteRun(context.Background(), h.runForExecution(runID))

	snap := h.snapshot(runID)
	if snap.Status != "failed" || snap.Output == nil || !strings.Contains(*snap.Output, "Profile not found for run") {
		t.Fatalf("status=%q output=%v", snap.Status, snap.Output)
	}
}

func TestRecoverOrphanedRuns(t *testing.T) {
	h := newRunnerHarness(t)
	taskID := h.createTask("alice/orphan", "Orphan", "prompt", nil, nil)
	// Skip claiming: inactive tasks are never claimed.
	if _, err := h.env.DB.Exec(context.Background(),
		`UPDATE tasks SET is_active = false WHERE id = $1`, taskID); err != nil {
		t.Fatalf("deactivate: %v", err)
	}

	insertRunning := func(name string, minutes int) string {
		var id string
		if err := h.env.DB.QueryRow(context.Background(), `
			INSERT INTO runs (task_id, name, slug, status, started_at)
			VALUES ($1, $2, $3, 'running', NOW() - make_interval(mins => $4))
			RETURNING id`, taskID, name, "alice/orphan/"+name, minutes).Scan(&id); err != nil {
			t.Fatalf("insert running run: %v", err)
		}
		return id
	}
	oldID := insertRunning("old", 31)
	recentID := insertRunning("recent", 29)

	runner := h.runner(nil)
	runner.Start(context.Background())
	runner.Stop()

	var (
		oldStatus    string
		oldStartedAt *time.Time
		recentStatus string
	)
	if err := h.env.DB.QueryRow(context.Background(),
		`SELECT status::text, started_at FROM runs WHERE id = $1`, oldID).Scan(&oldStatus, &oldStartedAt); err != nil {
		t.Fatalf("query old: %v", err)
	}
	if err := h.env.DB.QueryRow(context.Background(),
		`SELECT status::text FROM runs WHERE id = $1`, recentID).Scan(&recentStatus); err != nil {
		t.Fatalf("query recent: %v", err)
	}
	if oldStatus != "pending" || oldStartedAt != nil {
		t.Fatalf("old run status=%q started_at=%v", oldStatus, oldStartedAt)
	}
	if recentStatus != "running" {
		t.Fatalf("recent run status = %q", recentStatus)
	}
}

func TestProcessNextPendingRunClaimsOldestFirst(t *testing.T) {
	h := newRunnerHarness(t)
	taskID := h.createTask("alice/order", "Order", "prompt", nil, nil)

	insert := func(name string, agoMinutes int) string {
		var id string
		if err := h.env.DB.QueryRow(context.Background(), `
			INSERT INTO runs (task_id, name, slug, status, created_at)
			VALUES ($1, $2, $3, 'pending', NOW() - make_interval(mins => $4))
			RETURNING id`, taskID, name, "alice/order/"+name, agoMinutes).Scan(&id); err != nil {
			t.Fatalf("insert: %v", err)
		}
		return id
	}
	first := insert("first", 3)
	second := insert("second", 2)
	third := insert("third", 1)

	h.fake.respond = func(call int, request map[string]any) (int, any) {
		return http.StatusOK, textResponse("ok")
	}
	runner := h.runner(nil)
	defer runner.Stop()

	var claimed []string
	for i := 0; i < 3; i++ {
		run, err := runner.ProcessNextPendingRun(context.Background())
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		if run == nil {
			t.Fatal("expected a claimed run")
		}
		claimed = append(claimed, run.ID)
	}
	if claimed[0] != first || claimed[1] != second || claimed[2] != third {
		t.Fatalf("claim order = %v", claimed)
	}
	if run, err := runner.ProcessNextPendingRun(context.Background()); err != nil || run != nil {
		t.Fatalf("expected empty queue, got run=%v err=%v", run, err)
	}
}

func TestOutputToolDefs(t *testing.T) {
	h := newRunnerHarness(t)
	deps := &tasks.OutputDeps{DB: h.env.DB, Config: h.env.Config, Log: h.log}

	logDef, err := deps.CreateOutputToolDef(context.Background(), &tasks.OutputConfig{Action: "log", Config: map[string]any{}})
	if err != nil || logDef.Name != "output" || logDef.Description != "Returns a result" {
		t.Fatalf("log def = %+v err=%v", logDef, err)
	}
	emailDef, err := deps.CreateOutputToolDef(context.Background(), &tasks.OutputConfig{Action: "email", Config: map[string]any{"email": "a@b.co"}})
	if err != nil || emailDef.Description != "sends an email" {
		t.Fatalf("email def = %+v err=%v", emailDef, err)
	}
	webhookDef, err := deps.CreateOutputToolDef(context.Background(), &tasks.OutputConfig{Action: "webhook", Config: map[string]any{"url": "https://example.com/x"}})
	if err != nil || webhookDef.Description != "Send result to webhook URL" {
		t.Fatalf("webhook def = %+v err=%v", webhookDef, err)
	}

	h.createTask("alice/target", "Target", "Write {{topic}} about {{subject}}", nil, nil)
	taskDef, err := deps.CreateOutputToolDef(context.Background(), &tasks.OutputConfig{Action: "task", Config: map[string]any{"task": "alice/target"}})
	if err != nil {
		t.Fatalf("task def: %v", err)
	}
	var schema map[string]any
	if err := json.Unmarshal(taskDef.Parameters, &schema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	props := schema["properties"].(map[string]any)
	if _, ok := props["topic"]; !ok {
		t.Fatalf("missing template variable: %v", props)
	}
	if _, ok := props["subject"]; !ok {
		t.Fatalf("missing template variable: %v", props)
	}
	if _, err := deps.CreateOutputToolDef(context.Background(), &tasks.OutputConfig{Action: "bogus", Config: map[string]any{}}); err == nil {
		t.Fatal("expected unknown action error")
	}
}
