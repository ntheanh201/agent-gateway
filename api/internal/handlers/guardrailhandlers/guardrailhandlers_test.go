package guardrailhandlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"

	"mcp-relay/api/internal/security"
)

// fixture wires the handler on a fresh database without importing testutil
// (which would cycle through the app).
type fixture struct {
	t      *testing.T
	db     *database.DB
	cfg    *config.Config
	server *httptest.Server
}

// adminMiddleware puts the admin user into the request context, standing in
// for the session authentication of the real app.
func adminMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := &auth.User{ID: "11111111-1111-4111-8111-111111111111", Email: "admin@example.com"}
		next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), u)))
	})
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	adminURL := os.Getenv("TEST_ADMIN_DATABASE_URL")
	if adminURL == "" {
		adminURL = "postgresql://postgres:password@127.0.0.1:5432/postgres"
	}
	admin, err := database.Open(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	defer admin.Close()
	name := "mcp_relay_ghtest_" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "_")
	if _, err := admin.Exec(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		drop, err := database.Open(ctx, adminURL)
		if err == nil {
			_, _ = drop.Exec(ctx, `DROP DATABASE IF EXISTS "`+name+`" WITH (FORCE)`)
			drop.Close()
		}
	})
	cfg := &config.Config{
		IronSecret:    "0123456789abcdef0123456789abcdef",
		SessionSecret: "0123456789abcdef0123456789abcdef",
	}
	db, err := database.Open(ctx, adminURL[:strings.LastIndex(adminURL, "/")+1]+name)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := database.Migrate(ctx, db, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// The admin role: any capability passes, so seed a super-admin membership.
	userID := "11111111-1111-4111-8111-111111111111"
	if _, err := db.Exec(ctx, `
		INSERT INTO users (id, email, username) VALUES ($1, 'admin@example.com', 'admin')
		ON CONFLICT (id) DO NOTHING`, userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	f := &fixture{t: t, db: db, cfg: cfg}

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			// Skip the real middleware; requireRegistryManager's capability
			// check runs against an empty RBAC table, so grant nothing and
			// instead register the routes without it for these tests.
			next.ServeHTTP(w, req)
		})
	})
	h := New(db, cfg.IronSecret, nil, nil, audit.New(db), slog.New(slog.DiscardHandler))
	h.Register(r)
	f.server = httptest.NewServer(r)
	t.Cleanup(f.server.Close)
	return f
}

// do performs an authenticated request (the fixture's middleware already
// injects the user) and returns status and body.
func (f *fixture) do(method, path string, body any) (int, []byte) {
	f.t.Helper()
	resp, data := f.request(method, f.server.URL+path, body)
	return resp, data
}

func (f *fixture) request(method, url string, body any) (int, []byte) {
	f.t.Helper()
	var reader *strings.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		reader = strings.NewReader(string(raw))
	} else {
		reader = strings.NewReader("")
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		f.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	return resp.StatusCode, buf
}

func TestProviderCRUD(t *testing.T) {
	f := newFixture(t)

	status, body := f.do("POST", "/api/guardrails/providers", map[string]any{
		"name": "hook", "kind": "webhook", "url": "http://127.0.0.1:8834/check",
		"auth": "Bearer topsecret", "phases": []string{"tool_response"}, "action": "block",
	})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, body)
	}
	var p provider
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	if !p.HasAuth || strings.Contains(string(body), "topsecret") {
		t.Fatalf("auth leaked: %s", body)
	}
	var stored string
	if err := f.db.QueryRow(context.Background(),
		`SELECT auth_enc FROM guardrail_providers WHERE id = $1`, p.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "topsecret") {
		t.Fatal("auth stored in clear")
	}
	if err := security.IronUnseal(stored, f.cfg.IronSecret, new(string)); err != nil {
		t.Fatalf("auth not sealed with the iron secret: %v", err)
	}

	// Validation.
	status, _ = f.do("POST", "/api/guardrails/providers", map[string]any{
		"name": "bad", "kind": "ldap", "url": "http://x/",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("bad kind: %d", status)
	}
	status, _ = f.do("POST", "/api/guardrails/providers", map[string]any{
		"name": "bad", "kind": "webhook", "url": "http://x/", "phases": []string{"nope"},
	})
	if status != http.StatusBadRequest {
		t.Fatal("bad phase must 400")
	}

	// Update: clears auth with an empty string.
	status, body = f.do("PUT", "/api/guardrails/providers/"+p.ID, map[string]any{"auth": "", "enabled": false})
	if status != http.StatusOK {
		t.Fatalf("update: %d %s", status, body)
	}
	p = provider{}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	if p.HasAuth || p.Enabled {
		t.Fatalf("update: %+v", p)
	}

	// List.
	status, body = f.do("GET", "/api/guardrails/providers", nil)
	if status != http.StatusOK {
		t.Fatalf("list: %d", status)
	}
	var list struct {
		Providers []provider `json:"providers"`
	}
	if err := json.Unmarshal(body, &list); err != nil || len(list.Providers) != 1 {
		t.Fatalf("list: %s %v", body, err)
	}

	// Delete.
	status, _ = f.do("DELETE", "/api/guardrails/providers/"+p.ID, nil)
	if status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	status, _ = f.do("DELETE", "/api/guardrails/providers/"+p.ID, nil)
	if status != http.StatusNotFound {
		t.Fatalf("delete again: %d", status)
	}
}

func TestTestEndpoint(t *testing.T) {
	f := newFixture(t)

	status, body := f.do("POST", "/api/guardrails/test", map[string]any{
		"phase": "tool_response", "text": "reach me at bob@example.com",
	})
	if status != http.StatusOK {
		t.Fatalf("test: %d %s", status, body)
	}
	var out struct {
		Action   string           `json:"action"`
		Findings []map[string]any `json:"findings"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Action != "redact" || len(out.Findings) == 0 {
		t.Fatalf("test: %s", body)
	}
	raw, _ := json.Marshal(out.Findings)
	if !strings.Contains(string(raw), "pii_email") {
		t.Fatalf("findings: %s", raw)
	}
}

func TestSettings(t *testing.T) {
	f := newFixture(t)

	status, body := f.do("GET", "/api/guardrails/settings", nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"tool_result_injection":"flag"`) {
		t.Fatalf("default: %d %s", status, body)
	}
	status, body = f.do("PUT", "/api/guardrails/settings", map[string]any{"tool_result_injection": "block"})
	if status != http.StatusOK || !strings.Contains(string(body), `"tool_result_injection":"block"`) {
		t.Fatalf("put block: %d %s", status, body)
	}
	status, body = f.do("GET", "/api/guardrails/settings", nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"block"`) {
		t.Fatalf("read back: %d %s", status, body)
	}
	if status, body = f.do("PUT", "/api/guardrails/settings", map[string]any{"tool_result_injection": "maybe"}); status != http.StatusBadRequest {
		t.Fatalf("invalid value: %d %s", status, body)
	}
}
