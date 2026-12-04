package mcpservers_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/testutil"
)

func uuid(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

type registryEnv struct {
	*testutil.Env
	Server *httptest.Server
	Key    string
	UserID string
}

func newRegistryEnv(t *testing.T) *registryEnv {
	t.Helper()
	e := testutil.New(t)
	userID := uuid(t)
	e.SeedUser(userID, "owner-"+userID+"@example.com", "owner_"+strings.ReplaceAll(userID[:8], "-", ""), "Owner")
	e.GrantSuperAdmin(userID)
	key := "mcpr_" + security.RandomToken(16)
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO api_keys (user_id, name, key_hash) VALUES ($1, $2, $3)`,
		userID, "test", security.SHA256Hex(key)); err != nil {
		t.Fatalf("seed api key: %v", err)
	}

	return &registryEnv{Env: e, Server: e.Server, Key: key, UserID: userID}
}

func (e *registryEnv) do(t *testing.T, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	contentType := "application/json"
	switch b := body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(b)
	case string:
		reader = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.Server.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+e.Key)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func (e *registryEnv) doMultipart(t *testing.T, method, path string, fields map[string]string, filename string, file []byte) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	if filename != "" {
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name="logo"; filename="%s"`, filename)}
		h["Content-Type"] = []string{"image/png"}
		part, err := w.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(file)
	}
	_ = w.Close()
	req, err := http.NewRequest(method, e.Server.URL+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+e.Key)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func TestCreateListReviewDelete(t *testing.T) {
	e := newRegistryEnv(t)

	// Non-multipart is rejected with the Fastify multipart error.
	resp, body := e.do(t, http.MethodPost, "/api/mcp/servers", map[string]any{"name": "x"})
	if resp.StatusCode != http.StatusNotAcceptable || !strings.Contains(string(body), "the request is not multipart") {
		t.Fatalf("expected 406, got %d %s", resp.StatusCode, body)
	}

	createFields := map[string]string{
		"name":            "stripe",
		"description":     "Stripe tools",
		"endpoint":        "https://mcp.example.com/mcp",
		"transport":       "http",
		"auth_type":       "oauth",
		"auth_config":     `{"clientId":"abc","clientSecret":"plain-secret"}`,
		"headers":         `{"X-Tenant":"acme"}`,
		"allowed_tools":   `[{"name":"charges.list","enabled":true}]`,
		"submission_note": "please review",
	}
	resp, body = e.doMultipart(t, http.MethodPost, "/api/mcp/servers", createFields, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	created := testutil.JSON(t, body)["server"].(map[string]any)
	id := created["id"].(string)
	if created["status"] != "pending" || created["name"] != "stripe" {
		t.Fatalf("created: %#v", created)
	}
	if _, ok := created["headers"]; ok {
		t.Fatalf("headers must be omitted: %#v", created)
	}
	authCfg := created["auth_config"].(map[string]any)
	if authCfg["clientSecret"] != "***MASKED***" {
		t.Fatalf("auth_config not masked: %#v", authCfg)
	}
	if _, ok := created["allowed_tools"]; ok {
		t.Fatalf("allowed_tools must not be returned: %#v", created)
	}

	// Published listing (default) excludes pending servers; status=all includes it.
	resp, body = e.do(t, http.MethodGet, "/api/mcp/servers", nil)
	if resp.StatusCode != http.StatusOK || len(testutil.JSON(t, body)["servers"].([]any)) != 0 {
		t.Fatalf("published list: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, http.MethodGet, "/api/mcp/servers?status=all", nil)
	servers := testutil.JSON(t, body)["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("all list: %s", body)
	}
	listed := servers[0].(map[string]any)
	if listed["submission_note"] != "please review" || listed["review_type"] != "new" {
		t.Fatalf("listed review fields: %#v", listed)
	}
	if listed["auth_config"].(map[string]any)["clientSecret"] != "***MASKED***" {
		t.Fatalf("list auth_config not masked: %#v", listed)
	}
	if listed["headers"].(map[string]any)["X-Tenant"] != "acme" {
		t.Fatalf("list headers: %#v", listed)
	}

	// Detail uses the pending snapshot and exposes user_has_pending_review.
	resp, body = e.do(t, http.MethodGet, "/api/mcp/servers/"+id, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: %d %s", resp.StatusCode, body)
	}
	detail := testutil.JSON(t, body)["server"].(map[string]any)
	if detail["user_has_pending_review"] != true || detail["name"] != "stripe" {
		t.Fatalf("detail: %#v", detail)
	}
	if detail["submission_note"] != "please review" {
		t.Fatalf("detail note: %#v", detail)
	}

	// Approve applies the snapshot and publishes.
	resp, body = e.do(t, http.MethodPost, "/api/mcp/servers/"+id+"/review", map[string]any{"status": "approved", "reason": "ok"})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"success":true`) {
		t.Fatalf("review: %d %s", resp.StatusCode, body)
	}
	var status string
	if err := e.DB.QueryRow(context.Background(), `SELECT status FROM mcp_servers WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "published" {
		t.Fatalf("status after approve: %s", status)
	}
	resp, body = e.do(t, http.MethodGet, "/api/mcp/servers", nil)
	if len(testutil.JSON(t, body)["servers"].([]any)) != 1 {
		t.Fatalf("published list after approve: %s", body)
	}

	// check-name
	resp, body = e.do(t, http.MethodGet, "/api/mcp/servers/check-name?name=STRIPE", nil)
	check := testutil.JSON(t, body)
	if resp.StatusCode != http.StatusOK || check["exists"] != true || check["isOwner"] != true {
		t.Fatalf("check-name: %d %s", resp.StatusCode, body)
	}

	resp, body = e.do(t, http.MethodDelete, "/api/mcp/servers/"+id, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, http.MethodDelete, "/api/mcp/servers/"+id, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete missing: %d %s", resp.StatusCode, body)
	}
}

func TestCreateValidation(t *testing.T) {
	e := newRegistryEnv(t)
	base := map[string]string{
		"name": "dup", "endpoint": "https://x.example/mcp", "transport": "http", "auth_type": "none",
	}
	resp, body := e.doMultipart(t, http.MethodPost, "/api/mcp/servers", map[string]string{"name": "only"}, "", nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "Missing required fields") {
		t.Fatalf("missing fields: %d %s", resp.StatusCode, body)
	}
	longNote := strings.Repeat("a", 1001)
	fieldsLong := make(map[string]string, len(base)+1)
	for k, v := range base {
		fieldsLong[k] = v
	}
	fieldsLong["submission_note"] = longNote
	resp, body = e.doMultipart(t, http.MethodPost, "/api/mcp/servers", fieldsLong, "", nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "Submission note") {
		t.Fatalf("long note: %d %s", resp.StatusCode, body)
	}
	resp, _ = e.doMultipart(t, http.MethodPost, "/api/mcp/servers", base, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first create failed: %d", resp.StatusCode)
	}
	resp, body = e.doMultipart(t, http.MethodPost, "/api/mcp/servers", base, "", nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "already exists") {
		t.Fatalf("duplicate: %d %s", resp.StatusCode, body)
	}
}

func TestUnknownIDReturns404(t *testing.T) {
	e := newRegistryEnv(t)
	resp, body := e.do(t, http.MethodGet, "/api/mcp/servers/"+uuid(t), nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get unknown: %d %s", resp.StatusCode, body)
	}
}

func (e *registryEnv) addManager(t *testing.T) string {
	t.Helper()
	id := uuid(t)
	e.SeedUser(id, "mgr-"+id+"@example.com", "mgr_"+id[:8], "Manager")
	e.GrantSuperAdmin(id)
	key := "mcpr_" + security.RandomToken(16)
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO api_keys (user_id, name, key_hash) VALUES ($1, $2, $3)`,
		id, "mgr", security.SHA256Hex(key)); err != nil {
		t.Fatal(err)
	}
	return key
}

func (e *registryEnv) doMultipartAs(t *testing.T, method, path, key string, fields map[string]string) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	_ = w.Close()
	req, err := http.NewRequest(method, e.Server.URL+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func TestUpdateCreatesReviewAndLocks(t *testing.T) {
	e := newRegistryEnv(t)
	resp, body := e.doMultipart(t, http.MethodPost, "/api/mcp/servers", map[string]string{
		"name": "listed", "endpoint": "https://mcp.example.com/mcp", "transport": "http", "auth_type": "none",
	}, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	id := testutil.JSON(t, body)["server"].(map[string]any)["id"].(string)
	resp, body = e.do(t, http.MethodPost, "/api/mcp/servers/"+id+"/review", map[string]any{"status": "approved"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve: %d %s", resp.StatusCode, body)
	}

	manager2 := e.addManager(t)
	resp, body = e.doMultipartAs(t, http.MethodPut, "/api/mcp/servers/"+id, manager2, map[string]string{
		"name": "listed-renamed", "endpoint": "https://mcp2.example.com/mcp",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: %d %s", resp.StatusCode, body)
	}
	server := testutil.JSON(t, body)["server"].(map[string]any)
	if server["pending_review"] != true || server["status"] != "published" {
		t.Fatalf("update response: %s", body)
	}
	proposed := server["proposed_changes"].(map[string]any)
	if proposed["name"] != "listed-renamed" {
		t.Fatalf("proposed changes: %s", body)
	}
	// The server row itself is untouched until approval.
	var storedName, storedEndpoint string
	if err := e.DB.QueryRow(context.Background(),
		`SELECT name, endpoint FROM mcp_servers WHERE id = $1`, id).Scan(&storedName, &storedEndpoint); err != nil {
		t.Fatal(err)
	}
	if storedName != "listed" || storedEndpoint != "https://mcp.example.com/mcp" {
		t.Fatalf("server was modified before approval: %s %s", storedName, storedEndpoint)
	}

	// GET returns the proposed values and the pending flag.
	resp, body = e.do(t, http.MethodGet, "/api/mcp/servers/"+id, nil)
	detail := testutil.JSON(t, body)["server"].(map[string]any)
	if detail["name"] != "listed-renamed" || detail["user_has_pending_review"] != true {
		t.Fatalf("detail: %s", body)
	}

	// A different reviewer cannot update while that review is open.
	manager3 := e.addManager(t)
	resp, body = e.doMultipartAs(t, http.MethodPut, "/api/mcp/servers/"+id, manager3, map[string]string{
		"name": "other-change",
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "active review") {
		t.Fatalf("lock: %d %s", resp.StatusCode, body)
	}
}

func TestCreateStatusNeedsRegistryManager(t *testing.T) {
	e := newRegistryEnv(t)
	plain := uuid(t)
	e.SeedUser(plain, "member-"+plain+"@example.com", "member_"+strings.ReplaceAll(plain[:8], "-", ""), "Member")
	key := "mcpr_" + security.RandomToken(16)
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO api_keys (user_id, name, key_hash) VALUES ($1, $2, $3)`, plain, "member", security.SHA256Hex(key)); err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	admin := e.Key
	fields := func(name, status string) map[string]string {
		f := map[string]string{"name": name, "endpoint": "https://x.example/mcp", "transport": "http", "auth_type": "none"}
		if status != "" {
			f["status"] = status
		}
		return f
	}
	e.Key = key
	if resp, body := e.doMultipart(t, http.MethodPost, "/api/mcp/servers", fields("self-published", "published"), "", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member set status published: %d %s", resp.StatusCode, body)
	}
	for _, status := range []string{"", "pending"} {
		resp, body := e.doMultipart(t, http.MethodPost, "/api/mcp/servers", fields("member-"+status+"x", status), "", nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"pending"`) {
			t.Fatalf("member create (status %q): %d %s", status, resp.StatusCode, body)
		}
	}
	e.Key = admin
	if resp, body := e.doMultipart(t, http.MethodPost, "/api/mcp/servers", fields("admin-published", "published"), "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("manager set status published: %d %s", resp.StatusCode, body)
	}
}
