package app_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-relay/api/internal/testutil"
)

const (
	adminID    = "11111111-1111-1111-1111-111111111111"
	adminEmail = "admin@example.com"
)

func seedAdmin(e *testutil.Env) string {
	e.SeedUser(adminID, adminEmail, "admin", "Admin User")
	e.GrantSuperAdmin(adminID)
	e.LoginAs(adminID)
	return adminID
}

func TestUsersMeSchemaCoercion(t *testing.T) {
	e := testutil.New(t)
	e.SeedUser(adminID, adminEmail, "admin", "")
	e.LoginAs(adminID)

	resp, body := e.Do(http.MethodGet, "/api/users/me", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	var me map[string]any
	if err := json.Unmarshal(body, &me); err != nil {
		t.Fatal(err)
	}
	// The Fastify response schema coerces null name/picture to "".
	if me["name"] != "" || me["picture"] != "" {
		t.Fatalf("expected empty strings for name/picture, got %s", body)
	}
}

func TestUsersListAndDetail(t *testing.T) {
	e := testutil.New(t)
	seedAdmin(e)
	otherID := e.SeedUser("22222222-2222-2222-2222-222222222222", "bob@example.com", "bob", "Bob")

	resp, body := e.Do(http.MethodGet, "/api/users", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list = %d %s", resp.StatusCode, body)
	}
	users := testutil.JSON(t, body)["users"].([]any)
	if len(users) != 2 {
		t.Fatalf("expected 2 users, got %d", len(users))
	}
	first := users[0].(map[string]any)
	if first["name"] == nil || first["picture"] == nil {
		t.Fatalf("expected name/picture strings, got %v", first)
	}

	resp, body = e.Do(http.MethodGet, "/api/users/"+otherID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail = %d %s", resp.StatusCode, body)
	}
	user := testutil.JSON(t, body)["user"].(map[string]any)
	if user["username"] != "bob" {
		t.Fatalf("unexpected user: %s", body)
	}

	// Missing user is a 500 in the original (Error thrown without statusCode).
	resp, body = e.Do(http.MethodGet, "/api/users/33333333-3333-3333-3333-333333333333", nil)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("missing user = %d %s", resp.StatusCode, body)
	}
	if testutil.JSON(t, body)["error"] != "Internal Server Error" {
		t.Fatalf("body = %s", body)
	}
}

func TestUsersForbiddenWithoutCapability(t *testing.T) {
	e := testutil.New(t)
	userID := e.SeedUser(adminID, adminEmail, "admin", "Admin")
	e.LoginAs(userID)

	resp, body := e.Do(http.MethodGet, "/api/users", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	parsed := testutil.JSON(t, body)
	if parsed["code"] != "FORBIDDEN" {
		t.Fatalf("body = %s", body)
	}
	caps := parsed["required_capabilities"].([]any)
	if len(caps) != 1 || caps[0] != "manage-user-profiles" {
		t.Fatalf("caps = %v", caps)
	}
}

func TestApiKeysCRUD(t *testing.T) {
	e := testutil.New(t)
	seedAdmin(e)

	resp, body := e.Do(http.MethodPost, "/api/api-keys", map[string]any{"name": "ci"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create = %d %s", resp.StatusCode, body)
	}
	key := testutil.JSON(t, body)["api_key"].(map[string]any)
	if key["key"] == "" || !strings.HasPrefix(key["key"].(string), "mcpr_") {
		t.Fatalf("key = %v", key["key"])
	}
	scopes := key["scopes"].([]any)
	if len(scopes) != 1 || scopes[0] != "read" {
		t.Fatalf("scopes = %v", scopes)
	}
	if key["expires_at"] != nil {
		t.Fatalf("expires_at = %v", key["expires_at"])
	}

	resp, body = e.Do(http.MethodGet, "/api/api-keys", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list = %d %s", resp.StatusCode, body)
	}
	keys := testutil.JSON(t, body)["api_keys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("keys = %s", body)
	}
	if _, ok := keys[0].(map[string]any)["key"]; ok {
		t.Fatalf("list must not include the plaintext key")
	}

	// Validation: empty name.
	resp, body = e.Do(http.MethodPost, "/api/api-keys", map[string]any{"name": ""})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty name = %d %s", resp.StatusCode, body)
	}

	// Delete and then delete again -> 404.
	resp, body = e.Do(http.MethodDelete, "/api/api-keys/"+key["id"].(string), nil)
	if resp.StatusCode != http.StatusOK || string(body) != `{"success":true}` {
		t.Fatalf("delete = %d %s", resp.StatusCode, body)
	}
	resp, body = e.Do(http.MethodDelete, "/api/api-keys/"+key["id"].(string), nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second delete = %d %s", resp.StatusCode, body)
	}
}

func TestRbacRolesAssignRevoke(t *testing.T) {
	e := testutil.New(t)
	seedAdmin(e)
	target := e.SeedUser("22222222-2222-2222-2222-222222222222", "bob@example.com", "bob", "Bob")

	resp, body := e.Do(http.MethodGet, "/api/rbac/roles", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("roles = %d %s", resp.StatusCode, body)
	}
	roles := testutil.JSON(t, body)["roles"].([]any)
	if len(roles) < 3 {
		t.Fatalf("expected seeded roles, got %s", body)
	}
	var auditorID string
	for _, raw := range roles {
		role := raw.(map[string]any)
		if role["name"] == "Auditor" {
			auditorID = role["id"].(string)
		}
	}
	if auditorID == "" {
		t.Fatal("Auditor role not found")
	}

	resp, body = e.Do(http.MethodPost, "/api/rbac/assign-role", map[string]any{
		"user_id": target, "role_id": auditorID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign = %d %s", resp.StatusCode, body)
	}
	if testutil.JSON(t, body)["message"] != "Role assigned successfully" {
		t.Fatalf("assign body = %s", body)
	}

	// Duplicate assignment -> 409.
	resp, body = e.Do(http.MethodPost, "/api/rbac/assign-role", map[string]any{
		"user_id": target, "role_id": auditorID,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate assign = %d %s", resp.StatusCode, body)
	}

	resp, body = e.Do(http.MethodGet, "/api/rbac/users/"+target+"/roles", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user roles = %d %s", resp.StatusCode, body)
	}
	if len(testutil.JSON(t, body)["roles"].([]any)) != 1 {
		t.Fatalf("user roles body = %s", body)
	}

	resp, body = e.Do(http.MethodPost, "/api/rbac/revoke-role", map[string]any{
		"user_id": target, "role_id": auditorID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke = %d %s", resp.StatusCode, body)
	}

	// Missing body fields -> 400.
	resp, body = e.Do(http.MethodPost, "/api/rbac/assign-role", map[string]any{})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad assign = %d %s", resp.StatusCode, body)
	}
}

func TestBulkAssignRoles(t *testing.T) {
	e := testutil.New(t)
	seedAdmin(e)
	target := e.SeedUser("22222222-2222-2222-2222-222222222222", "bob@example.com", "bob", "Bob")

	resp, body := e.Do(http.MethodGet, "/api/rbac/roles", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("roles = %d %s", resp.StatusCode, body)
	}
	var roleID string
	for _, raw := range testutil.JSON(t, body)["roles"].([]any) {
		role := raw.(map[string]any)
		if role["name"] == "Auditor" {
			roleID = role["id"].(string)
		}
	}

	resp, body = e.Do(http.MethodPost, "/api/rbac/bulk-assign-roles", map[string]any{
		"assignments": []map[string]any{
			{"user_id": target, "role_id": roleID},
			{"user_id": target, "role_id": roleID},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bulk = %d %s", resp.StatusCode, body)
	}
	parsed := testutil.JSON(t, body)
	if parsed["successful_assignments"].(float64) != 1 || parsed["failed_assignments"].(float64) != 1 {
		t.Fatalf("bulk body = %s", body)
	}
}

func TestAuditLogsListStatsAndDetail(t *testing.T) {
	e := testutil.New(t)
	seedAdmin(e)

	// Generate an audit event through the API.
	resp, body := e.Do(http.MethodPost, "/api/api-keys", map[string]any{"name": "audited"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create key = %d %s", resp.StatusCode, body)
	}

	resp, body = e.Do(http.MethodGet, "/api/admin/audit-logs", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logs = %d %s", resp.StatusCode, body)
	}
	logs := testutil.JSON(t, body)["logs"].([]any)
	if len(logs) == 0 {
		t.Fatalf("expected audit logs, got %s", body)
	}
	logID := logs[0].(map[string]any)["id"].(string)

	// Stats counts are strings because node-postgres returns int8 as text.
	resp, body = e.Do(http.MethodGet, "/api/admin/audit-logs/stats", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stats = %d %s", resp.StatusCode, body)
	}
	stats := testutil.JSON(t, body)
	eventStats := stats["event_stats"].([]any)
	if len(eventStats) == 0 {
		t.Fatalf("expected event stats, got %s", body)
	}
	if _, ok := eventStats[0].(map[string]any)["count"].(string); !ok {
		t.Fatalf("event_stats count should be a string: %s", body)
	}
	summary := stats["summary"].(map[string]any)
	if _, ok := summary["total_events"].(float64); !ok {
		t.Fatalf("total_events should be a parsed number: %s", body)
	}

	resp, body = e.Do(http.MethodGet, "/api/admin/audit-logs/"+logID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail = %d %s", resp.StatusCode, body)
	}
	if testutil.JSON(t, body)["audit_log"] == nil {
		t.Fatalf("detail body = %s", body)
	}

	resp, body = e.Do(http.MethodGet, "/api/admin/audit-logs/33333333-3333-3333-3333-333333333333", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing detail = %d %s", resp.StatusCode, body)
	}

	// Own logs endpoint.
	resp, body = e.Do(http.MethodGet, "/api/audit-logs/my", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("my logs = %d %s", resp.StatusCode, body)
	}
}

func TestModelProviderCRUDAndValidation(t *testing.T) {
	e := testutil.New(t)
	seedAdmin(e)

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`))
	}))
	defer provider.Close()

	baseURL := provider.URL + "/v1"

	// Validation endpoint.
	resp, body := e.Do(http.MethodPost, "/api/model-providers/validate", map[string]any{
		"provider_type": "openai-compatible",
		"base_url":      baseURL,
		"settings":      map[string]any{"model": "mock-model"},
		"secrets":       map[string]any{"key": "sk-test"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("validate = %d %s", resp.StatusCode, body)
	}
	if testutil.JSON(t, body)["valid"] != true {
		t.Fatalf("validate body = %s", body)
	}

	// Missing key -> 400 on create with the invalid-configuration message.
	resp, body = e.Do(http.MethodPost, "/api/model-providers", map[string]any{
		"name":          "bad",
		"provider_type": "openai-compatible",
		"base_url":      baseURL,
		"settings":      map[string]any{"model": "mock-model"},
		"secrets":       map[string]any{},
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "API key is required") {
		t.Fatalf("missing key = %d %s", resp.StatusCode, body)
	}

	// Create.
	resp, body = e.Do(http.MethodPost, "/api/model-providers", map[string]any{
		"name":          "mock",
		"provider_type": "openai-compatible",
		"base_url":      baseURL,
		"settings":      map[string]any{"model": "mock-model", "max_tokens": 64},
		"secrets":       map[string]any{"key": "sk-test"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create = %d %s", resp.StatusCode, body)
	}
	created := testutil.JSON(t, body)["provider"].(map[string]any)
	id := created["id"].(string)
	if _, ok := created["secrets"]; ok {
		t.Fatalf("provider response leaked secrets")
	}

	// Secrets are Iron-sealed in the DB.
	var sealed string
	if err := e.DB.QueryRow(t.Context(), `SELECT secrets FROM model_providers WHERE id = $1`, id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, "Fe26.2") {
		t.Fatalf("secrets not sealed: %s", sealed)
	}

	// Duplicate name -> 409.
	resp, body = e.Do(http.MethodPost, "/api/model-providers", map[string]any{
		"name":          "mock",
		"provider_type": "openai-compatible",
		"base_url":      baseURL,
		"settings":      map[string]any{"model": "mock-model"},
		"secrets":       map[string]any{"key": "sk-test"},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate = %d %s", resp.StatusCode, body)
	}

	// Update without secrets keeps the stored secret.
	resp, body = e.Do(http.MethodPut, "/api/model-providers/"+id, map[string]any{
		"name":          "mock renamed",
		"provider_type": "openai-compatible",
		"base_url":      baseURL,
		"settings":      map[string]any{"model": "mock-model-2"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update = %d %s", resp.StatusCode, body)
	}
	var sealedAfter string
	_ = e.DB.QueryRow(t.Context(), `SELECT secrets FROM model_providers WHERE id = $1`, id).Scan(&sealedAfter)
	if sealedAfter != sealed {
		t.Fatalf("secrets changed on update without secrets")
	}

	// List.
	resp, body = e.Do(http.MethodGet, "/api/model-providers", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list = %d %s", resp.StatusCode, body)
	}
	if len(testutil.JSON(t, body)["providers"].([]any)) != 1 {
		t.Fatalf("list body = %s", body)
	}

	// Delete.
	resp, body = e.Do(http.MethodDelete, "/api/model-providers/"+id, nil)
	if resp.StatusCode != http.StatusOK || string(body) != `{"success":true}` {
		t.Fatalf("delete = %d %s", resp.StatusCode, body)
	}
	resp, body = e.Do(http.MethodDelete, "/api/model-providers/"+id, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second delete = %d %s", resp.StatusCode, body)
	}
}

func TestModelProviderRequiresCapability(t *testing.T) {
	e := testutil.New(t)
	userID := e.SeedUser(adminID, adminEmail, "admin", "Admin")
	e.LoginAs(userID)

	resp, body := e.Do(http.MethodGet, "/api/model-providers", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	if testutil.JSON(t, body)["error"] != "Model provider management privileges required" {
		t.Fatalf("body = %s", body)
	}
}
