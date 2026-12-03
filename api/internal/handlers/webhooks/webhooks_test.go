package webhooks_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	webhookhandlers "mcp-relay/api/internal/handlers/webhooks"
	"mcp-relay/api/internal/security"
	tasklib "mcp-relay/api/internal/tasks"
	"mcp-relay/api/internal/testutil"
)

const webhookUserID = "abcdabcd-abcd-4abc-8abc-abcdabcdabcd"

type webhookHarness struct {
	t      *testing.T
	env    *testutil.Env
	server *httptest.Server
	client *http.Client
	apiKey string
}

func newWebhookHarness(t *testing.T) *webhookHarness {
	t.Helper()
	env := testutil.New(t)
	ctx := context.Background()
	env.SeedUser(webhookUserID, "alice@example.com", "alice", "Alice")

	apiKey := "mcpr_wh_" + testutil.RandomID()
	if _, err := env.DB.Exec(ctx, `
		INSERT INTO api_keys (user_id, name, key_hash, scopes) VALUES ($1, 'test', $2, '[]')`,
		webhookUserID, security.SHA256Hex(apiKey)); err != nil {
		t.Fatalf("seed api key: %v", err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r := chi.NewRouter()
	webhookhandlers.NewHandler(env.DB, env.Config, env.App.Auth, env.App.Audit, log).Register(r)
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	env.Config.CORSOrigin = server.URL

	return &webhookHarness{t: t, env: env, server: server, client: server.Client(), apiKey: apiKey}
}

func (h *webhookHarness) createTask(name string) {
	h.t.Helper()
	if _, err := h.env.DB.Exec(context.Background(), `
		INSERT INTO tasks (slug, name, prompt_template, owner_id, is_active)
		VALUES ($1, $2, 'prompt', $3, true)
		ON CONFLICT (slug) DO NOTHING`, "alice/"+name, name, webhookUserID); err != nil {
		h.t.Fatalf("seed task: %v", err)
	}
}

func (h *webhookHarness) do(path, body, contentType string, headers map[string]string) (int, map[string]any) {
	h.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(http.MethodPost, h.server.URL+path, reader)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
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

func bearer(key string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + key}
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestWebhookAPIToken(t *testing.T) {
	h := newWebhookHarness(t)
	h.createTask("demo")

	status, body := h.do("/api/webhooks/alice/demo", `{"topic":"sales"}`, "application/json", bearer(h.apiKey))
	if status != http.StatusCreated {
		t.Fatalf("status=%d body=%v", status, body)
	}
	wantKeys := []string{"created_at", "id", "model_provider_id", "name", "payload", "profile_id", "slug", "status", "task_id"}
	if got := sortedKeys(body); strings.Join(got, ",") != strings.Join(wantKeys, ",") {
		t.Fatalf("keys = %v", got)
	}
	if body["status"] != "pending" || body["task_id"] == "" {
		t.Fatalf("body = %v", body)
	}
	name := body["name"].(string)
	if !strings.HasPrefix(name, "webhook-") {
		t.Fatalf("run name = %q", name)
	}
	if body["slug"] != "alice/demo/"+name {
		t.Fatalf("run slug = %v", body["slug"])
	}
	payload := body["payload"].(map[string]any)
	if payload["topic"] != "sales" {
		t.Fatalf("payload = %v", payload)
	}

	var runPayload []byte
	if err := h.env.DB.QueryRow(context.Background(),
		`SELECT payload FROM runs WHERE id = $1`, body["id"]).Scan(&runPayload); err != nil {
		t.Fatalf("query run: %v", err)
	}
	if strings.TrimSpace(string(runPayload)) != `{"topic": "sales"}` {
		t.Fatalf("stored payload = %s", runPayload)
	}

	// Audit event carries the documented details.
	var (
		method        string
		signedExpired *bool
		userID        string
	)
	if err := h.env.DB.QueryRow(context.Background(), `
		SELECT details->>'authentication_method', (details->>'signed_url_expired')::bool, user_id
		FROM audit_logs WHERE event = 'task_run_created'`).Scan(&method, &signedExpired, &userID); err != nil {
		t.Fatalf("audit: %v", err)
	}
	if method != "api_token" || signedExpired != nil || userID != webhookUserID {
		t.Fatalf("audit method=%q expired=%v user=%q", method, signedExpired, userID)
	}
}

func TestWebhookAuthMatrix(t *testing.T) {
	h := newWebhookHarness(t)
	h.createTask("demo")

	status, body := h.do("/api/webhooks/alice/demo", `{}`, "application/json", bearer("mcpr_invalid"))
	if status != http.StatusUnauthorized || body["error"] != "Invalid or expired API key" {
		t.Fatalf("invalid key: %d %v", status, body)
	}

	status, body = h.do("/api/webhooks/alice/demo", `{}`, "application/json", map[string]string{"Authorization": "Basic xxx"})
	if status != http.StatusUnauthorized || body["error"] != "Unauthorized" {
		t.Fatalf("basic auth: %d %v", status, body)
	}

	status, body = h.do("/api/webhooks/alice/demo", `{}`, "application/json", nil)
	if status != http.StatusUnauthorized || body["error"] != "Authentication required. Use API token or signed URL." {
		t.Fatalf("no auth: %d %v", status, body)
	}

	// A partial signed query is treated as no auth material.
	status, body = h.do("/api/webhooks/alice/demo?username=alice&nonce=n", `{}`, "application/json", nil)
	if status != http.StatusUnauthorized || body["error"] != "Authentication required. Use API token or signed URL." {
		t.Fatalf("partial signed: %d %v", status, body)
	}

	// Any Authorization header suppresses the signed-URL branch.
	signer := tasklib.NewWebhookSigner(h.env.Config)
	signed, _ := signer.CreateSignedURL("alice", "demo", nil)
	parsed, _ := url.Parse(signed)
	status, body = h.do(parsed.RequestURI(), `{}`, "application/json", bearer("mcpr_invalid"))
	if status != http.StatusUnauthorized || body["error"] != "Invalid or expired API key" {
		t.Fatalf("auth header suppresses signed: %d %v", status, body)
	}
}

func TestWebhookSignedURL(t *testing.T) {
	h := newWebhookHarness(t)
	h.createTask("demo")
	signer := tasklib.NewWebhookSigner(h.env.Config)

	signed, _ := signer.CreateSignedURL("alice", "demo", nil)
	parsed, err := url.Parse(signed)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	status, body := h.do(parsed.RequestURI(), `{"topic":"signed"}`, "application/json", nil)
	if status != http.StatusCreated {
		t.Fatalf("signed status=%d body=%v", status, body)
	}
	payload := body["payload"].(map[string]any)
	if payload["topic"] != "signed" {
		t.Fatalf("payload = %v", payload)
	}

	// Expired URL: signature is valid but expiresAt is in the past.
	pastSigner := tasklib.NewWebhookSigner(h.env.Config)
	pastSigner.Now = func() time.Time { return time.Now().Add(-2 * time.Hour) }
	expiresIn := 3600.0
	expired, _ := pastSigner.CreateSignedURL("alice", "demo", &expiresIn)
	expiredURL, _ := url.Parse(expired)
	status, body = h.do(expiredURL.RequestURI(), `{}`, "application/json", nil)
	if status != http.StatusUnauthorized || body["error"] != "Signed URL has expired. Generate a new one from the task settings." {
		t.Fatalf("expired: %d %v", status, body)
	}
	var expiredEvent string
	if err := h.env.DB.QueryRow(context.Background(),
		`SELECT event FROM audit_logs WHERE event = 'webhook_expired_url_rejected'`).Scan(&expiredEvent); err != nil {
		t.Fatalf("expired audit: %v", err)
	}

	// Invalid signature.
	tampered := *expiredURL
	tampered.RawQuery = strings.Replace(expiredURL.RawQuery, "sig=", "sig=AAAA", 1)
	status, body = h.do(tampered.RequestURI(), `{}`, "application/json", nil)
	if status != http.StatusUnauthorized || body["error"] != "Signed URL has expired. Generate a new one from the task settings." {
		t.Fatalf("tampered (expiry checked first): %d %v", status, body)
	}

	// Invalid signature on a fresh URL.
	fresh, _ := signer.CreateSignedURL("alice", "demo", nil)
	freshURL, _ := url.Parse(fresh)
	badSig := *freshURL
	index := strings.Index(badSig.RawQuery, "sig=")
	badSig.RawQuery = badSig.RawQuery[:index] + "sig=AAAA" + badSig.RawQuery[index+len("sig=")+4:]
	status, body = h.do(badSig.RequestURI(), `{}`, "application/json", nil)
	if status != http.StatusUnauthorized || body["error"] != "Invalid signature" {
		t.Fatalf("bad sig: %d %v", status, body)
	}

	// Malformed expiration date fails before signature verification.
	urlToVerify := h.server.URL + "/api/webhooks/alice/demo?username=alice&nonce=n1&expiresAt=notadate"
	sig := signer.Signature(urlToVerify)
	status, body = h.do("/api/webhooks/alice/demo?username=alice&nonce=n1&expiresAt=notadate&sig="+sig, `{}`, "application/json", nil)
	if status != http.StatusUnauthorized || body["error"] != "Invalid expiration date" {
		t.Fatalf("bad expiry: %d %v", status, body)
	}

	// Valid signature for an unknown username.
	ghost, _ := signer.CreateSignedURL("ghost", "demo", nil)
	ghostURL, _ := url.Parse(ghost)
	status, body = h.do(ghostURL.RequestURI(), `{}`, "application/json", nil)
	if status != http.StatusUnauthorized || body["error"] != "Invalid user" {
		t.Fatalf("unknown user: %d %v", status, body)
	}
}

func TestWebhookTaskLookup(t *testing.T) {
	h := newWebhookHarness(t)
	status, body := h.do("/api/webhooks/alice/missing", `{}`, "application/json", bearer(h.apiKey))
	if status != http.StatusNotFound ||
		body["error"] != "Task not found or inactive. Verify the task name and ensure it's active." {
		t.Fatalf("missing task: %d %v", status, body)
	}

	h.createTask("inactive")
	if _, err := h.env.DB.Exec(context.Background(),
		`UPDATE tasks SET is_active = false WHERE slug = 'alice/inactive'`); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	status, body = h.do("/api/webhooks/alice/inactive", `{}`, "application/json", bearer(h.apiKey))
	if status != http.StatusNotFound ||
		body["error"] != "Task not found or inactive. Verify the task name and ensure it's active." {
		t.Fatalf("inactive task: %d %v", status, body)
	}
}

func TestWebhookPayloadQuirks(t *testing.T) {
	h := newWebhookHarness(t)

	// Empty body -> {}.
	h.createTask("empty")
	status, body := h.do("/api/webhooks/alice/empty", "", "application/json", bearer(h.apiKey))
	if status != http.StatusCreated {
		t.Fatalf("empty body: %d %v", status, body)
	}
	if payload := body["payload"].(map[string]any); len(payload) != 0 {
		t.Fatalf("empty payload = %v", payload)
	}

	// Array payload is stored as-is.
	h.createTask("array")
	status, body = h.do("/api/webhooks/alice/array", `[1,2]`, "application/json", bearer(h.apiKey))
	if status != http.StatusCreated {
		t.Fatalf("array body: %d %v", status, body)
	}
	if arr := body["payload"].([]any); len(arr) != 2 {
		t.Fatalf("array payload = %v", arr)
	}

	// A JSON string body fails the jsonb insert (documented quirk).
	h.createTask("string")
	status, body = h.do("/api/webhooks/alice/string", `"hi"`, "application/json", bearer(h.apiKey))
	if status != http.StatusInternalServerError || body["error"] != "Failed to create task run" {
		t.Fatalf("string body: %d %v", status, body)
	}

	// text/plain that is not valid JSON fails the insert.
	h.createTask("text")
	status, body = h.do("/api/webhooks/alice/text", `hi`, "text/plain", bearer(h.apiKey))
	if status != http.StatusInternalServerError || body["error"] != "Failed to create task run" {
		t.Fatalf("text body: %d %v", status, body)
	}

	// text/plain that happens to be valid JSON is accepted.
	h.createTask("textjson")
	status, body = h.do("/api/webhooks/alice/textjson", `{"a":1}`, "text/plain", bearer(h.apiKey))
	if status != http.StatusCreated {
		t.Fatalf("text json body: %d %v", status, body)
	}
	if payload := body["payload"].(map[string]any); payload["a"] != float64(1) {
		t.Fatalf("text json payload = %v", payload)
	}

	// Unsupported content type with a body.
	h.createTask("form")
	status, body = h.do("/api/webhooks/alice/form", `a=1`, "application/x-www-form-urlencoded", bearer(h.apiKey))
	if status != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported media: %d %v", status, body)
	}
}

func TestWebhookMalformedJSON(t *testing.T) {
	h := newWebhookHarness(t)
	h.createTask("badjson")
	status, body := h.do("/api/webhooks/alice/badjson", `{`, "application/json", bearer(h.apiKey))
	if status != http.StatusBadRequest {
		t.Fatalf("malformed json: %d %v", status, body)
	}
	if !strings.Contains(fmt.Sprint(body["message"]), "not valid JSON") {
		t.Fatalf("body = %v", body)
	}
}
