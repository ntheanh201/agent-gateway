package runs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	runhandlers "mcp-relay/api/internal/handlers/runs"
	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/testutil"
)

const (
	runsUserID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	runsTaskID = "ffffffff-ffff-4fff-8fff-ffffffffffff"
)

type runsHarness struct {
	t      *testing.T
	env    *testutil.Env
	server *httptest.Server
	client *http.Client
	apiKey string
}

func newRunsHarness(t *testing.T) *runsHarness {
	t.Helper()
	env := testutil.New(t)
	ctx := context.Background()
	env.SeedUser(runsUserID, "alice@example.com", "alice", "Alice")

	apiKey := "mcpr_runs_" + testutil.RandomID()
	if _, err := env.DB.Exec(ctx, `
		INSERT INTO api_keys (user_id, name, key_hash, scopes) VALUES ($1, 'test', $2, '[]')`,
		runsUserID, security.SHA256Hex(apiKey)); err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	if _, err := env.DB.Exec(ctx, `
		INSERT INTO tasks (id, slug, name, prompt_template, owner_id)
		VALUES ($1, 'alice/demo', 'Demo', 'prompt', $2)`, runsTaskID, runsUserID); err != nil {
		t.Fatalf("seed task: %v", err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r := chi.NewRouter()
	runhandlers.NewHandler(env.DB, env.App.Auth, env.App.Audit, log).Register(r)
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	env.Config.CORSOrigin = server.URL

	return &runsHarness{t: t, env: env, server: server, client: server.Client(), apiKey: apiKey}
}

func (h *runsHarness) request(method, path string) (int, map[string]any) {
	h.t.Helper()
	req, err := http.NewRequest(method, h.server.URL+path, bytes.NewReader(nil))
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+h.apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return resp.StatusCode, out
}

func (h *runsHarness) seedRun(name, status string, turns string) string {
	h.t.Helper()
	if turns == "" {
		turns = "[]"
	}
	var id string
	err := h.env.DB.QueryRow(context.Background(), `
		INSERT INTO runs (task_id, name, slug, status, payload, inference_turns, output, started_at)
		VALUES ($1, $2, $3, $4::run_status, '{"topic":"sales"}', $5::jsonb, 'final text', NOW())
		RETURNING id`, runsTaskID, name, "alice/demo/"+name, status, turns).Scan(&id)
	if err != nil {
		h.t.Fatalf("seed run: %v", err)
	}
	return id
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestRunDetailAndList(t *testing.T) {
	h := newRunsHarness(t)
	turns := `[{"id":"t1","type":"user","content":"hi","timestamp":"2026-01-01T00:00:00.000Z"},
		{"id":"t2","type":"assistant","content":"hello","timestamp":"2026-01-01T00:00:01.000Z"}]`
	runID := h.seedRun("run-1", "completed", turns)

	status, detail := h.request(http.MethodGet, "/api/runs/alice/demo/run-1")
	if status != http.StatusOK {
		t.Fatalf("detail status=%d body=%v", status, detail)
	}
	wantKeys := []string{"completed_at", "created_at", "id", "inference_turns", "model_provider_id",
		"model_provider_name", "modified_at", "name", "output", "payload", "profile_id", "profile_name",
		"provider_type", "slug", "started_at", "status", "task_id", "task_name", "task_slug", "tool_calls_count"}
	if got := sortedKeys(detail); strings.Join(got, ",") != strings.Join(wantKeys, ",") {
		t.Fatalf("detail keys = %v", got)
	}
	if detail["id"] != runID || detail["task_slug"] != "alice/demo" || detail["task_name"] != "Demo" {
		t.Fatalf("detail = %v", detail)
	}
	if detail["status"] != "completed" || detail["output"] != "final text" {
		t.Fatalf("detail = %v", detail)
	}
	inference := detail["inference_turns"].([]any)
	if len(inference) != 2 {
		t.Fatalf("inference turns = %v", inference)
	}

	// The run name path segment mismatches -> 404.
	if status, body := h.request(http.MethodGet, "/api/runs/alice/demo/missing"); status != http.StatusNotFound || body["error"] != "Run not found" {
		t.Fatalf("missing run: %d %v", status, body)
	}
	// Constructed slug that does not belong to the caller -> 404.
	if status, body := h.request(http.MethodGet, "/api/runs/bob/demo/run-1"); status != http.StatusNotFound || body["error"] != "Run not found" {
		t.Fatalf("other user: %d %v", status, body)
	}

	// List.
	h.seedRun("run-2", "pending", "")
	status, list := h.request(http.MethodGet, "/api/runs")
	if status != http.StatusOK {
		t.Fatalf("list status=%d", status)
	}
	runs := list["runs"].([]any)
	if len(runs) != 2 {
		t.Fatalf("runs = %d", len(runs))
	}
	for _, item := range runs {
		if _, ok := item.(map[string]any)["task_name"]; !ok {
			t.Fatalf("missing task_name: %v", item)
		}
	}
}

func TestRunPoll(t *testing.T) {
	h := newRunsHarness(t)
	h.seedRun("run-1", "running", `[{"id":"t1","type":"user","content":"hi","timestamp":"2026-01-01T00:00:00.000Z"}]`)

	status, poll := h.request(http.MethodGet, "/api/runs/alice/demo/run-1/poll")
	if status != http.StatusOK {
		t.Fatalf("poll status=%d body=%v", status, poll)
	}
	wantKeys := []string{"completed_at", "id", "inference_turns", "modified_at", "output", "started_at", "status", "tool_calls_count"}
	if got := sortedKeys(poll); strings.Join(got, ",") != strings.Join(wantKeys, ",") {
		t.Fatalf("poll keys = %v", got)
	}
	if poll["status"] != "running" || len(poll["inference_turns"].([]any)) != 1 {
		t.Fatalf("poll = %v", poll)
	}
	status, body := h.request(http.MethodGet, "/api/runs/alice/demo/nope/poll")
	if status != http.StatusNotFound || body["error"] != "Run not found" {
		t.Fatalf("poll missing: %d %v", status, body)
	}
}

func TestRunStop(t *testing.T) {
	h := newRunsHarness(t)
	h.seedRun("run-running", "running", "")
	status, body := h.request(http.MethodPost, "/api/runs/alice/demo/run-running/stop")
	if status != http.StatusOK {
		t.Fatalf("stop status=%d body=%v", status, body)
	}
	if body["status"] != "stopped" || body["completed_at"] == nil || body["id"] == nil {
		t.Fatalf("stop body = %v", body)
	}
	var completedAt *string
	if err := h.env.DB.QueryRow(context.Background(),
		`SELECT completed_at::text FROM runs WHERE name = 'run-running'`).Scan(&completedAt); err != nil {
		t.Fatalf("query: %v", err)
	}
	if completedAt == nil {
		t.Fatal("completed_at not set")
	}

	// Completed runs cannot be stopped.
	h.seedRun("run-completed", "completed", "")
	status, body = h.request(http.MethodPost, "/api/runs/alice/demo/run-completed/stop")
	if status != http.StatusBadRequest || body["error"] != "Cannot stop run with status: completed" {
		t.Fatalf("completed stop: %d %v", status, body)
	}

	if status, body := h.request(http.MethodPost, "/api/runs/alice/demo/missing/stop"); status != http.StatusNotFound || body["error"] != "Run not found" {
		t.Fatalf("missing stop: %d %v", status, body)
	}

	// Audit event.
	var event string
	if err := h.env.DB.QueryRow(context.Background(),
		`SELECT event FROM audit_logs WHERE event = 'task_run_stopped'`).Scan(&event); err != nil {
		t.Fatalf("audit: %v", err)
	}
}

func TestRunUnauthenticated(t *testing.T) {
	h := newRunsHarness(t)
	req, _ := http.NewRequest(http.MethodGet, h.server.URL+"/api/runs", nil)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
