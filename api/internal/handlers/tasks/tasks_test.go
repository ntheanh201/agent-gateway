package tasks_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	taskhandlers "mcp-relay/api/internal/handlers/tasks"
	"mcp-relay/api/internal/security"
	tasklib "mcp-relay/api/internal/tasks"
	"mcp-relay/api/internal/testutil"
)

const (
	apiUserID    = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	apiProfileID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	otherUserID  = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
)

type apiHarness struct {
	t      *testing.T
	env    *testutil.Env
	server *httptest.Server
	client *http.Client
	apiKey string
}

func newAPIHarness(t *testing.T) *apiHarness {
	t.Helper()
	env := testutil.New(t)
	ctx := context.Background()
	env.SeedUser(apiUserID, "alice@example.com", "alice", "Alice")
	env.SeedUser(otherUserID, "bob@example.com", "bob", "Bob")

	apiKey := "mcpr_test_" + testutil.RandomID()
	if _, err := env.DB.Exec(ctx, `
		INSERT INTO api_keys (user_id, name, key_hash, scopes) VALUES ($1, 'test', $2, '[]')`,
		apiUserID, security.SHA256Hex(apiKey)); err != nil {
		t.Fatalf("seed api key: %v", err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r := chi.NewRouter()
	taskhandlers.NewHandler(env.DB, env.Config, env.App.Auth, env.App.Audit, log).Register(r)
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	env.Config.CORSOrigin = server.URL

	return &apiHarness{t: t, env: env, server: server, client: server.Client(), apiKey: apiKey}
}

func (h *apiHarness) request(method, path string, body any) (int, map[string]any) {
	h.t.Helper()
	var reader io.Reader
	contentType := ""
	switch b := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(b)
		contentType = "application/json"
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			h.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
		contentType = "application/json"
	}
	req, err := http.NewRequest(method, h.server.URL+path, reader)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+h.apiKey)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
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

func (h *apiHarness) createProfile(userID, name string) string {
	h.t.Helper()
	var id string
	if err := h.env.DB.QueryRow(context.Background(),
		`INSERT INTO profiles (name, user_id) VALUES ($1, $2) RETURNING id`, name, userID).Scan(&id); err != nil {
		h.t.Fatalf("seed profile: %v", err)
	}
	return id
}

func (h *apiHarness) createProvider(name string) string {
	h.t.Helper()
	var id string
	if err := h.env.DB.QueryRow(context.Background(),
		`INSERT INTO model_providers (name, provider_type, settings) VALUES ($1, 'openai', '{"model":"m"}') RETURNING id`,
		name).Scan(&id); err != nil {
		h.t.Fatalf("seed provider: %v", err)
	}
	return id
}

func (h *apiHarness) taskBody(profileID, providerID, name string) map[string]any {
	return map[string]any{
		"name":                      name,
		"description":               "desc",
		"prompt_template":           "Summarise {{topic}}",
		"default_profile_id":        profileID,
		"default_model_provider_id": providerID,
		"settings":                  map[string]any{"max_tokens": float64(512)},
		"output_config":             map[string]any{"action": "log", "config": map[string]any{}},
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestTaskCRUD(t *testing.T) {
	h := newAPIHarness(t)
	profileID := h.createProfile(apiUserID, "default")
	providerID := h.createProvider("openai-prod")

	status, created := h.request(http.MethodPost, "/api/tasks", h.taskBody(profileID, providerID, "Daily Report: Q1/Q2!"))
	if status != http.StatusOK {
		t.Fatalf("create status = %d body=%v", status, created)
	}
	wantKeys := []string{"created_at", "default_model_provider_id", "default_profile_id", "description", "id",
		"is_active", "modified_at", "name", "output_config", "prompt_template", "settings", "slug"}
	if got := keys(created); strings.Join(got, ",") != strings.Join(wantKeys, ",") {
		t.Fatalf("create keys = %v", got)
	}
	if created["slug"] != "alice/daily-report-q1q2" {
		t.Fatalf("slug = %v", created["slug"])
	}
	if created["description"] != "desc" || created["is_active"] != true {
		t.Fatalf("unexpected create body: %v", created)
	}
	taskID := created["id"].(string)

	// List includes join columns, total_runs and latest_run.
	status, list := h.request(http.MethodGet, "/api/tasks", nil)
	if status != http.StatusOK {
		t.Fatalf("list status = %d", status)
	}
	tasksList := list["tasks"].([]any)
	if len(tasksList) != 1 {
		t.Fatalf("tasks = %v", list)
	}
	item := tasksList[0].(map[string]any)
	if item["total_runs"] != float64(0) || item["latest_run"] != nil {
		t.Fatalf("unexpected totals: %v", item)
	}
	if item["default_profile_name"] != "default" || item["default_model_provider_name"] != "openai-prod" || item["default_provider_type"] != "openai" {
		t.Fatalf("unexpected joins: %v", item)
	}

	// Detail exposes profile/provider names.
	status, detail := h.request(http.MethodGet, "/api/tasks/"+taskID, nil)
	if status != http.StatusOK {
		t.Fatalf("get status = %d body=%v", status, detail)
	}
	if detail["default_profile_name"] != "default" || detail["default_provider_type"] != "openai" {
		t.Fatalf("detail = %v", detail)
	}
	if _, ok := detail["total_runs"]; ok {
		t.Fatal("detail must not include total_runs")
	}

	// Rename recomputes the slug.
	status, updated := h.request(http.MethodPut, "/api/tasks/"+taskID, map[string]any{"name": "New Name"})
	if status != http.StatusOK || updated["slug"] != "alice/new-name" || updated["name"] != "New Name" {
		t.Fatalf("update status=%d body=%v", status, updated)
	}

	// Empty update.
	status, body := h.request(http.MethodPut, "/api/tasks/"+taskID, map[string]any{})
	if status != http.StatusBadRequest || body["error"] != "No fields to update" {
		t.Fatalf("empty update status=%d body=%v", status, body)
	}

	// Delete then 404.
	status, body = h.request(http.MethodDelete, "/api/tasks/"+taskID, nil)
	if status != http.StatusOK || body["success"] != true {
		t.Fatalf("delete status=%d body=%v", status, body)
	}
	status, body = h.request(http.MethodGet, "/api/tasks/"+taskID, nil)
	if status != http.StatusNotFound || body["error"] != "Task not found" {
		t.Fatalf("get deleted status=%d body=%v", status, body)
	}

	// Audit events.
	rows, err := h.env.DB.Query(context.Background(), `SELECT event FROM audit_logs ORDER BY timestamp`)
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	defer rows.Close()
	events := []string{}
	for rows.Next() {
		var event string
		_ = rows.Scan(&event)
		events = append(events, event)
	}
	for _, want := range []string{"task_created", "task_updated", "task_deleted"} {
		found := false
		for _, event := range events {
			if event == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing audit event %s in %v", want, events)
		}
	}
}

func TestTaskValidation(t *testing.T) {
	h := newAPIHarness(t)
	profileID := h.createProfile(apiUserID, "default")
	providerID := h.createProvider("openai-prod")

	body := h.taskBody(profileID, providerID, "Task")
	delete(body, "name")
	status, resp := h.request(http.MethodPost, "/api/tasks", body)
	if status != http.StatusBadRequest || resp["message"] != "body must have required property 'name'" {
		t.Fatalf("missing name: %d %v", status, resp)
	}

	body = h.taskBody(profileID, providerID, "Task")
	body["name"] = strings.Repeat("x", 101)
	status, resp = h.request(http.MethodPost, "/api/tasks", body)
	if status != http.StatusBadRequest || resp["message"] != "body/name must NOT have more than 100 characters" {
		t.Fatalf("long name: %d %v", status, resp)
	}

	body = h.taskBody(profileID, providerID, "Task")
	body["default_profile_id"] = "not-a-uuid"
	status, resp = h.request(http.MethodPost, "/api/tasks", body)
	if status != http.StatusBadRequest || resp["message"] != `body/default_profile_id must match format "uuid"` {
		t.Fatalf("uuid: %d %v", status, resp)
	}

	body = h.taskBody(profileID, providerID, "Task")
	body["settings"] = map[string]any{"max_tokens": float64(0)}
	status, resp = h.request(http.MethodPost, "/api/tasks", body)
	if status != http.StatusBadRequest || resp["message"] != "body/settings/max_tokens must be >= 1" {
		t.Fatalf("max tokens: %d %v", status, resp)
	}

	body = h.taskBody(profileID, providerID, "Task")
	body["output_config"] = map[string]any{"action": "email", "config": map[string]any{}}
	status, resp = h.request(http.MethodPost, "/api/tasks", body)
	if status != http.StatusBadRequest || resp["error"] != "Email address is required for email output" {
		t.Fatalf("email output: %d %v", status, resp)
	}

	body = h.taskBody(profileID, providerID, "Task")
	body["output_config"] = map[string]any{"action": "webhook", "config": map[string]any{"url": "ftp://example.com/x"}}
	status, resp = h.request(http.MethodPost, "/api/tasks", body)
	if status != http.StatusBadRequest || resp["error"] != "Webhook URL must use HTTP or HTTPS protocol" {
		t.Fatalf("webhook output: %d %v", status, resp)
	}

	body = h.taskBody(profileID, providerID, "Task")
	body["output_config"] = map[string]any{"action": "task", "config": map[string]any{"task": "alice/missing"}}
	status, resp = h.request(http.MethodPost, "/api/tasks", body)
	if status != http.StatusBadRequest || resp["error"] != "Target task does not exist" {
		t.Fatalf("task output: %d %v", status, resp)
	}

	// Non-object bodies.
	status, resp = h.request(http.MethodPost, "/api/tasks", "[1,2]")
	if status != http.StatusBadRequest || resp["message"] != "body must be object" {
		t.Fatalf("array body: %d %v", status, resp)
	}

	// Other users' profile.
	otherProfile := h.createProfile(otherUserID, "other")
	body = h.taskBody(otherProfile, providerID, "Task")
	status, resp = h.request(http.MethodPost, "/api/tasks", body)
	if status != http.StatusNotFound || resp["error"] != "Profile not found" {
		t.Fatalf("other profile: %d %v", status, resp)
	}

	// Unknown provider.
	body = h.taskBody(profileID, "dddddddd-dddd-4ddd-8ddd-dddddddddddd", "Task")
	status, resp = h.request(http.MethodPost, "/api/tasks", body)
	if status != http.StatusNotFound || resp["error"] != "Model provider not found" {
		t.Fatalf("unknown provider: %d %v", status, resp)
	}

	// Invalid UUID path param surfaces as a generic 500, like the original.
	status, _ = h.request(http.MethodGet, "/api/tasks/not-a-uuid", nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("invalid uuid path status = %d", status)
	}
}

func TestTaskChainValidationViaUpdate(t *testing.T) {
	h := newAPIHarness(t)
	profileID := h.createProfile(apiUserID, "default")
	providerID := h.createProvider("openai-prod")

	create := func(name string) string {
		status, body := h.request(http.MethodPost, "/api/tasks", h.taskBody(profileID, providerID, name))
		if status != http.StatusOK {
			t.Fatalf("create %s: %d %v", name, status, body)
		}
		return body["id"].(string)
	}
	taskA := create("Task A")
	taskB := create("Task B")

	// A -> B is valid.
	status, body := h.request(http.MethodPut, "/api/tasks/"+taskA, map[string]any{
		"output_config": map[string]any{"action": "task", "config": map[string]any{"task": "alice/task-b"}},
	})
	if status != http.StatusOK {
		t.Fatalf("A->B status=%d body=%v", status, body)
	}
	// A -> A is a self reference.
	status, body = h.request(http.MethodPut, "/api/tasks/"+taskA, map[string]any{
		"output_config": map[string]any{"action": "task", "config": map[string]any{"task": "alice/task-a"}},
	})
	if status != http.StatusBadRequest || body["error"] != "Task cannot call itself" {
		t.Fatalf("A->A status=%d body=%v", status, body)
	}
	// B -> A creates a cycle.
	status, body = h.request(http.MethodPut, "/api/tasks/"+taskB, map[string]any{
		"output_config": map[string]any{"action": "task", "config": map[string]any{"task": "alice/task-a"}},
	})
	if status != http.StatusBadRequest || body["error"] != "Cyclic task call detected" {
		t.Fatalf("B->A status=%d body=%v", status, body)
	}
}

func TestRunCreationAndPagination(t *testing.T) {
	h := newAPIHarness(t)
	profileID := h.createProfile(apiUserID, "default")
	providerID := h.createProvider("openai-prod")
	status, task := h.request(http.MethodPost, "/api/tasks", h.taskBody(profileID, providerID, "Runner"))
	if status != http.StatusOK {
		t.Fatalf("create task: %d %v", status, task)
	}
	taskID := task["id"].(string)

	status, run := h.request(http.MethodPost, "/api/tasks/"+taskID+"/run", map[string]any{
		"name":    "run-one",
		"payload": map[string]any{"topic": "sales"},
	})
	if status != http.StatusOK {
		t.Fatalf("run status=%d body=%v", status, run)
	}
	if run["status"] != "pending" || run["slug"] != "alice/runner/run-one" || run["name"] != "run-one" {
		t.Fatalf("unexpected run %v", run)
	}
	if run["output"] != nil || run["started_at"] != nil || run["completed_at"] != nil {
		t.Fatalf("unexpected run timing %v", run)
	}
	payload := run["payload"].(map[string]any)
	if payload["topic"] != "sales" {
		t.Fatalf("payload = %v", payload)
	}

	// Duplicate run name.
	status, body := h.request(http.MethodPost, "/api/tasks/"+taskID+"/run", map[string]any{"name": "run-one"})
	if status != http.StatusConflict || body["error"] != "A run with this name already exists for this task" {
		t.Fatalf("duplicate run: %d %v", status, body)
	}

	// Create two more runs.
	for _, name := range []string{"run-two", "run-three"} {
		if status, body := h.request(http.MethodPost, "/api/tasks/"+taskID+"/run", map[string]any{"name": name}); status != http.StatusOK {
			t.Fatalf("create %s: %d %v", name, status, body)
		}
	}
	// Make the ordering deterministic (run-three newest).
	if _, err := h.env.DB.Exec(context.Background(), `
		UPDATE runs SET created_at = NOW() - make_interval(mins => CASE name
			WHEN 'run-one' THEN 3 WHEN 'run-two' THEN 2 ELSE 1 END)
		WHERE task_id = $1`, taskID); err != nil {
		t.Fatalf("order runs: %v", err)
	}

	// limit=0 returns no runs but keeps the full total.
	status, body = h.request(http.MethodGet, "/api/tasks/"+taskID+"/runs?limit=0", nil)
	if status != http.StatusOK {
		t.Fatalf("limit=0 status=%d", status)
	}
	pagination := body["pagination"].(map[string]any)
	// Node computes hasMore as rows.length > limit, so limit=0 reports hasNext
	// true with an empty page and a null cursor (the spec text says false).
	if len(body["runs"].([]any)) != 0 || pagination["total"] != float64(3) || pagination["hasNext"] != true || pagination["limit"] != float64(0) {
		t.Fatalf("limit=0 body=%v", body)
	}

	// limit=abc and negative limits are PostgreSQL errors -> 500.
	if status, _ := h.request(http.MethodGet, "/api/tasks/"+taskID+"/runs?limit=abc", nil); status != http.StatusInternalServerError {
		t.Fatalf("limit=abc status=%d", status)
	}
	if status, _ := h.request(http.MethodGet, "/api/tasks/"+taskID+"/runs?limit=-5", nil); status != http.StatusInternalServerError {
		t.Fatalf("limit=-5 status=%d", status)
	}

	// First page (limit=2) exposes a cursor.
	status, body = h.request(http.MethodGet, "/api/tasks/"+taskID+"/runs?limit=2", nil)
	if status != http.StatusOK {
		t.Fatalf("page 1 status=%d", status)
	}
	pagination = body["pagination"].(map[string]any)
	if pagination["hasNext"] != true || pagination["total"] != float64(3) || pagination["limit"] != float64(2) {
		t.Fatalf("page 1 pagination=%v", pagination)
	}
	cursor, ok := pagination["cursor"].(string)
	if !ok || cursor == "" {
		t.Fatalf("missing cursor: %v", pagination)
	}
	if runs := body["runs"].([]any); len(runs) != 2 {
		t.Fatalf("page 1 runs = %d", len(runs))
	}

	status, body = h.request(http.MethodGet, "/api/tasks/"+taskID+"/runs?limit=2&cursor="+url.QueryEscape(cursor), nil)
	if status != http.StatusOK {
		t.Fatalf("page 2 status=%d body=%v", status, body)
	}
	pagination = body["pagination"].(map[string]any)
	if pagination["hasNext"] != false || pagination["cursor"] != nil {
		t.Fatalf("page 2 pagination=%v", pagination)
	}
	if runs := body["runs"].([]any); len(runs) != 1 {
		t.Fatalf("page 2 runs = %d", len(runs))
	}
	// The first page returned the newest two runs.
	page1 := []string{}
	// (re-fetch to get names)
	_, body = h.request(http.MethodGet, "/api/tasks/"+taskID+"/runs?limit=2", nil)
	for _, r := range body["runs"].([]any) {
		page1 = append(page1, r.(map[string]any)["name"].(string))
	}
	if strings.Join(page1, ",") != "run-three,run-two" {
		t.Fatalf("page order = %v", page1)
	}

	// Runs listing exposes full inference turns.
	for _, r := range body["runs"].([]any) {
		if _, ok := r.(map[string]any)["inference_turns"]; !ok {
			t.Fatalf("missing inference_turns: %v", r)
		}
	}
}

func TestRunCreationInactiveTask(t *testing.T) {
	h := newAPIHarness(t)
	profileID := h.createProfile(apiUserID, "default")
	providerID := h.createProvider("openai-prod")
	_, task := h.request(http.MethodPost, "/api/tasks", h.taskBody(profileID, providerID, "Inactive"))
	taskID := task["id"].(string)
	if _, err := h.env.DB.Exec(context.Background(), `UPDATE tasks SET is_active = false WHERE id = $1`, taskID); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	status, body := h.request(http.MethodPost, "/api/tasks/"+taskID+"/run", map[string]any{})
	if status != http.StatusNotFound || body["error"] != "Task not found or inactive" {
		t.Fatalf("inactive run: %d %v", status, body)
	}
}

func TestSignedWebhookURLGeneration(t *testing.T) {
	h := newAPIHarness(t)
	profileID := h.createProfile(apiUserID, "default")
	providerID := h.createProvider("openai-prod")
	_, task := h.request(http.MethodPost, "/api/tasks", h.taskBody(profileID, providerID, "Signed"))
	taskID := task["id"].(string)

	status, body := h.request(http.MethodPost, "/api/tasks/"+taskID+"/signed", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("signed status=%d body=%v", status, body)
	}
	signedURL, _ := body["url"].(string)
	if !strings.Contains(signedURL, "/api/webhooks/alice/signed?username=alice&nonce=") || !strings.Contains(signedURL, "&sig=") {
		t.Fatalf("signed url = %q", signedURL)
	}
	if _, ok := body["expiresAt"]; ok {
		t.Fatalf("expiresAt must be omitted: %v", body)
	}

	parsed, err := url.Parse(signedURL)
	if err != nil {
		t.Fatalf("parse signed url: %v", err)
	}
	signer := tasklib.NewWebhookSigner(h.env.Config)
	if !signer.VerifySignature(parsed.RequestURI()) {
		t.Fatalf("generated signature does not verify: %s", signedURL)
	}

	status, body = h.request(http.MethodPost, "/api/tasks/"+taskID+"/signed", map[string]any{"expiresIn": float64(3600)})
	if status != http.StatusOK {
		t.Fatalf("signed with expiry status=%d body=%v", status, body)
	}
	if _, ok := body["expiresAt"].(string); !ok {
		t.Fatalf("missing expiresAt: %v", body)
	}

	status, body = h.request(http.MethodPost, "/api/tasks/"+taskID+"/signed", map[string]any{"expiresIn": float64(10)})
	if status != http.StatusBadRequest || body["message"] != "body/expiresIn must be >= 60" {
		t.Fatalf("expiry bound: %d %v", status, body)
	}
}

func TestUnauthenticated(t *testing.T) {
	h := newAPIHarness(t)
	req, _ := http.NewRequest(http.MethodGet, h.server.URL+"/api/tasks", nil)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), "Unauthorized") {
		t.Fatalf("body = %s", raw)
	}
}

func TestUnsupportedContentType(t *testing.T) {
	h := newAPIHarness(t)
	profileID := h.createProfile(apiUserID, "default")
	providerID := h.createProvider("openai-prod")
	raw, _ := json.Marshal(h.taskBody(profileID, providerID, "Task"))
	req, _ := http.NewRequest(http.MethodPost, h.server.URL+"/api/tasks", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+h.apiKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "Unsupported Media Type: application/x-www-form-urlencoded") {
		t.Fatalf("body = %s", body)
	}
}
