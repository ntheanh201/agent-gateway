package profiles_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

type profEnv struct {
	*testutil.Env
	Key    string
	UserID string
}

func newProfEnv(t *testing.T) *profEnv {
	t.Helper()
	e := testutil.New(t)
	userID := uuid(t)
	e.SeedUser(userID, "prof-"+userID+"@example.com", "prof_"+userID[:8], "Prof")
	e.GrantSuperAdmin(userID)
	key := "mcpr_" + security.RandomToken(16)
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO api_keys (user_id, name, key_hash) VALUES ($1, $2, $3)`,
		userID, "test", security.SHA256Hex(key)); err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	return &profEnv{Env: e, Key: key, UserID: userID}
}

func (e *profEnv) do(t *testing.T, method, path string, body any, authenticated bool) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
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
		req.Header.Set("Content-Type", "application/json")
	}
	if authenticated {
		req.Header.Set("Authorization", "Bearer "+e.Key)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func (e *profEnv) createProfile(t *testing.T, name string, isPublic bool) map[string]any {
	t.Helper()
	resp, body := e.do(t, http.MethodPost, "/api/profiles", map[string]any{
		"name": name, "description": "desc", "is_public": isPublic,
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile %s: %d %s", name, resp.StatusCode, body)
	}
	return testutil.JSON(t, body)["profile"].(map[string]any)
}

func (e *profEnv) seedServer(t *testing.T, name string) string {
	t.Helper()
	var id string
	err := e.DB.QueryRow(context.Background(), `
		INSERT INTO mcp_servers (name, description, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status)
		VALUES ($1, $2, 'https://mcp.example.com/mcp', 'http', 'none', '{}', '{}', $3, $4, 'published')
		RETURNING id`,
		name, name+" description",
		`[{"name":"alpha","enabled":true},{"name":"beta","enabled":false}]`,
		e.UserID).Scan(&id)
	if err != nil {
		t.Fatalf("seed server: %v", err)
	}
	return id
}

func TestProfilesCRUDAndOrdering(t *testing.T) {
	e := newProfEnv(t)
	// public listing without auth starts empty
	resp, body := e.do(t, http.MethodGet, "/api/profiles/public", nil, false)
	if resp.StatusCode != http.StatusOK || len(testutil.JSON(t, body)["profiles"].([]any)) != 0 {
		t.Fatalf("public empty: %d %s", resp.StatusCode, body)
	}

	defaultProfile := e.createProfile(t, "default", false)
	zeta := e.createProfile(t, "zeta", true)
	alpha := e.createProfile(t, "alpha", false)

	resp, body = e.do(t, http.MethodGet, "/api/profiles", nil, true)
	profiles := testutil.JSON(t, body)["profiles"].([]any)
	if len(profiles) != 3 {
		t.Fatalf("profiles: %s", body)
	}
	if profiles[0].(map[string]any)["name"] != "default" {
		t.Fatalf("default profile must sort first: %s", body)
	}
	if profiles[1].(map[string]any)["name"] != "zeta" || profiles[2].(map[string]any)["name"] != "alpha" {
		t.Fatalf("ordering: %s", body)
	}
	if profiles[0].(map[string]any)["server_count"] != "0" {
		t.Fatalf("server_count must be a JSON string: %s", body)
	}

	// duplicate name
	resp, body = e.do(t, http.MethodPost, "/api/profiles", map[string]any{"name": "zeta"}, true)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "already exists") {
		t.Fatalf("duplicate: %d %s", resp.StatusCode, body)
	}

	// unknown field rejected
	resp, _ = e.do(t, http.MethodPost, "/api/profiles", map[string]any{"name": "x", "bogus": 1}, true)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("additional property: %d", resp.StatusCode)
	}

	// public list now contains zeta
	resp, body = e.do(t, http.MethodGet, "/api/profiles/public", nil, false)
	publicList := testutil.JSON(t, body)["profiles"].([]any)
	if len(publicList) != 1 || publicList[0].(map[string]any)["name"] != "zeta" {
		t.Fatalf("public list: %s", body)
	}
	if _, ok := publicList[0].(map[string]any)["is_public"]; ok {
		t.Fatalf("public list must not expose is_public: %s", body)
	}

	// detail includes username + empty servers array
	resp, body = e.do(t, http.MethodGet, "/api/profiles/"+defaultProfile["id"].(string), nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: %d %s", resp.StatusCode, body)
	}
	detail := testutil.JSON(t, body)["profile"].(map[string]any)
	if detail["username"] == nil || len(detail["servers"].([]any)) != 0 {
		t.Fatalf("detail: %s", body)
	}

	// update
	resp, body = e.do(t, http.MethodPut, "/api/profiles/"+alpha["id"].(string), map[string]any{
		"name": "alpha-2", "is_public": true,
	}, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: %d %s", resp.StatusCode, body)
	}
	if testutil.JSON(t, body)["profile"].(map[string]any)["name"] != "alpha-2" {
		t.Fatalf("updated profile: %s", body)
	}

	// cannot delete default
	resp, body = e.do(t, http.MethodDelete, "/api/profiles/"+defaultProfile["id"].(string), nil, true)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "Cannot delete default") {
		t.Fatalf("delete default: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, http.MethodDelete, "/api/profiles/"+zeta["id"].(string), nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
}

func TestInstallationLifecycle(t *testing.T) {
	e := newProfEnv(t)
	profile := e.createProfile(t, "default", false)
	profileID := profile["id"].(string)
	serverID := e.seedServer(t, "stripe")

	// disabled registry tool rejected
	resp, body := e.do(t, http.MethodPost, "/api/profiles/"+profileID+"/servers", map[string]any{
		"server_id":     serverID,
		"name":          "stripe",
		"status":        "draft",
		"allowed_tools": []any{map[string]any{"name": "beta", "enabled": true}},
	}, true)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "Tool 'beta' is not available") {
		t.Fatalf("disabled tool: %d %s", resp.StatusCode, body)
	}

	// successful install
	resp, body = e.do(t, http.MethodPost, "/api/profiles/"+profileID+"/servers", map[string]any{
		"server_id":     serverID,
		"name":          "stripe-prod",
		"config":        map[string]any{"region": "eu"},
		"status":        "draft",
		"allowed_tools": []any{map[string]any{"name": "alpha", "enabled": true}},
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("install: %d %s", resp.StatusCode, body)
	}
	installation := testutil.JSON(t, body)["installation"].(map[string]any)
	installationID := installation["id"].(string)
	if installation["server_name"] != "stripe" || installation["config"].(map[string]any)["region"] != "eu" {
		t.Fatalf("installation: %s", body)
	}
	if len(installation["allowed_tools"].([]any)) != 1 {
		t.Fatalf("allowed_tools: %s", body)
	}

	// list reflects counts as strings
	resp, body = e.do(t, http.MethodGet, "/api/profiles", nil, true)
	first := testutil.JSON(t, body)["profiles"].([]any)[0].(map[string]any)
	if first["server_count"] != "0" || first["enabled_server_count"] != "0" {
		t.Fatalf("draft counts: %s", body)
	}

	// get config
	resp, body = e.do(t, http.MethodGet, "/api/profiles/"+profileID+"/servers/"+installationID+"/config", nil, true)
	if resp.StatusCode != http.StatusOK || testutil.JSON(t, body)["config"].(map[string]any)["region"] != "eu" {
		t.Fatalf("config: %d %s", resp.StatusCode, body)
	}

	// activate
	resp, body = e.do(t, http.MethodPut, "/api/profiles/"+profileID+"/servers/"+installationID, map[string]any{
		"status": "active",
	}, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate: %d %s", resp.StatusCode, body)
	}
	updated := testutil.JSON(t, body)["installation"].(map[string]any)
	if updated["status"] != "active" || updated["config"].(map[string]any)["region"] != "eu" {
		t.Fatalf("activated installation: %s", body)
	}
	var event string
	if err := e.DB.QueryRow(context.Background(),
		`SELECT event FROM audit_logs ORDER BY timestamp DESC LIMIT 1`).Scan(&event); err != nil {
		t.Fatal(err)
	}
	if event != "profile_server_enabled" {
		t.Fatalf("audit event: %s", event)
	}
	resp, body = e.do(t, http.MethodGet, "/api/profiles", nil, true)
	first = testutil.JSON(t, body)["profiles"].([]any)[0].(map[string]any)
	if first["server_count"] != "1" || first["enabled_server_count"] != "1" {
		t.Fatalf("active counts: %s", body)
	}

	// profile detail lists the active installation
	resp, body = e.do(t, http.MethodGet, "/api/profiles/"+profileID, nil, true)
	detail := testutil.JSON(t, body)["profile"].(map[string]any)
	if len(detail["servers"].([]any)) != 1 {
		t.Fatalf("detail servers: %s", body)
	}
	server := detail["servers"].([]any)[0].(map[string]any)
	if server["server_name"] != "stripe" || server["server_status"] != "published" {
		t.Fatalf("detail server: %s", body)
	}

	// deactivate / reactivate (super admin)
	resp, body = e.do(t, http.MethodPost, "/api/profiles/"+profileID+"/deactivate", nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deactivate: %d %s", resp.StatusCode, body)
	}
	var status string
	_ = e.DB.QueryRow(context.Background(), `SELECT status FROM profile_servers WHERE id = $1`, installationID).Scan(&status)
	if status != "draft" {
		t.Fatalf("deactivated status: %s", status)
	}
	// draft installations are hidden from profile detail
	resp, body = e.do(t, http.MethodGet, "/api/profiles/"+profileID, nil, true)
	if len(testutil.JSON(t, body)["profile"].(map[string]any)["servers"].([]any)) != 0 {
		t.Fatalf("draft should be hidden: %s", body)
	}
	resp, body = e.do(t, http.MethodPost, "/api/profiles/"+profileID+"/reactivate", nil, true)
	if resp.StatusCode != http.StatusOK || testutil.JSON(t, body)["serversReactivated"] != float64(1) {
		t.Fatalf("reactivate: %d %s", resp.StatusCode, body)
	}
	_ = e.DB.QueryRow(context.Background(), `SELECT status FROM profile_servers WHERE id = $1`, installationID).Scan(&status)
	if status != "installed" {
		t.Fatalf("reactivated status: %s", status)
	}

	// remove
	resp, body = e.do(t, http.MethodDelete, "/api/profiles/"+profileID+"/servers/"+installationID, nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete installation: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, http.MethodDelete, "/api/profiles/"+profileID+"/servers/"+installationID, nil, true)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete missing installation: %d %s", resp.StatusCode, body)
	}
}

func TestProfileAccessControl(t *testing.T) {
	e := newProfEnv(t)
	profile := e.createProfile(t, "private", false)
	profileID := profile["id"].(string)

	otherID := uuid(t)
	e.SeedUser(otherID, "other-"+otherID+"@example.com", "other_"+otherID[:8], "Other")
	otherKey := "mcpr_" + security.RandomToken(16)
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO api_keys (user_id, name, key_hash) VALUES ($1, $2, $3)`,
		otherID, "other", security.SHA256Hex(otherKey)); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, e.Server.URL+"/api/profiles/"+profileID, nil)
	req.Header.Set("Authorization", "Bearer "+otherKey)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("private profile of another user: %d", resp.StatusCode)
	}
}
