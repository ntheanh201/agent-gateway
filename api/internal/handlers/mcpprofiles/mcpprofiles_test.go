package mcpprofiles_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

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

type mcpProfEnv struct {
	*testutil.Env
	Key       string
	UserID    string
	ProfileID string
}

func newMCPProfEnv(t *testing.T) *mcpProfEnv {
	t.Helper()
	e := testutil.New(t)
	userID := uuid(t)
	e.SeedUser(userID, "mp-"+userID+"@example.com", "mp_"+userID[:8], "MP")
	key := "mcpr_" + security.RandomToken(16)
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO api_keys (user_id, name, key_hash) VALUES ($1, $2, $3)`,
		userID, "test", security.SHA256Hex(key)); err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	var profileID string
	if err := e.DB.QueryRow(context.Background(),
		`INSERT INTO profiles (name, user_id) VALUES ('default', $1) RETURNING id`, userID).Scan(&profileID); err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	return &mcpProfEnv{Env: e, Key: key, UserID: userID, ProfileID: profileID}
}

func (e *mcpProfEnv) request(t *testing.T, method, path string, body any, accept string, auth bool) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.Server.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+e.Key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func TestRoute25AuthAndInitialize(t *testing.T) {
	e := newMCPProfEnv(t)
	path := "/api/profiles/" + e.ProfileID + "/mcp"

	// No Authorization header => authorization_required with discovery headers.
	resp, body := e.request(t, http.MethodPost, path, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}, "application/json", false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no-auth status: %d %s", resp.StatusCode, body)
	}
	payload := testutil.JSON(t, body)
	if payload["error"] != "authorization_required" {
		t.Fatalf("no-auth body: %s", body)
	}
	if !strings.Contains(resp.Header.Get("WWW-Authenticate"), "resource=") {
		t.Fatalf("WWW-Authenticate: %q", resp.Header.Get("WWW-Authenticate"))
	}

	// API key auth works and advertises protocol 2024-11-05.
	resp, body = e.request(t, http.MethodPost, path, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "initialize"}, "application/json", true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize: %d %s", resp.StatusCode, body)
	}
	result := testutil.JSON(t, body)["result"].(map[string]any)
	if result["protocolVersion"] != "2024-11-05" {
		t.Fatalf("protocol: %s", body)
	}
	if result["serverInfo"].(map[string]any)["name"] != "mcp-relay-profile-default" {
		t.Fatalf("serverInfo: %s", body)
	}

	// tools/list with no active servers => empty array.
	resp, body = e.request(t, http.MethodPost, path, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"}, "application/json", true)
	tools := testutil.JSON(t, body)["result"].(map[string]any)["tools"].([]any)
	if resp.StatusCode != http.StatusOK || len(tools) != 0 {
		t.Fatalf("tools/list: %d %s", resp.StatusCode, body)
	}

	// tools/call without a matching installation => -32602.
	resp, body = e.request(t, http.MethodPost, path, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "nope_tool"},
	}, "application/json", true)
	rpcErr := testutil.JSON(t, body)["error"].(map[string]any)
	if resp.StatusCode != http.StatusOK || rpcErr["code"] != float64(-32602) {
		t.Fatalf("tools/call error: %d %s", resp.StatusCode, body)
	}

	// notifications/initialized => 202 empty.
	resp, body = e.request(t, http.MethodPost, path, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, "application/json", true)
	if resp.StatusCode != http.StatusAccepted || len(body) != 0 {
		t.Fatalf("notification: %d %q", resp.StatusCode, body)
	}

	// Unknown method => -32601.
	resp, body = e.request(t, http.MethodPost, path, map[string]any{"jsonrpc": "2.0", "id": 9, "method": "prompts/list"}, "application/json", true)
	rpcErr = testutil.JSON(t, body)["error"].(map[string]any)
	if rpcErr["code"] != float64(-32601) || rpcErr["message"] != "Method not found: prompts/list" {
		t.Fatalf("unknown method: %s", body)
	}
}

func TestStreamableEndpoints(t *testing.T) {
	e := newMCPProfEnv(t)
	path := "/api/api/mcp/" + e.ProfileID

	// GET without SSE Accept => JSON-RPC -32000.
	resp, body := e.request(t, http.MethodGet, path, nil, "application/json", true)
	rpcErr := testutil.JSON(t, body)["error"].(map[string]any)
	if resp.StatusCode != http.StatusNotAcceptable || rpcErr["code"] != float64(-32000) {
		t.Fatalf("GET accept: %d %s", resp.StatusCode, body)
	}

	// POST requires both content types in Accept.
	resp, body = e.request(t, http.MethodPost, path, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}, "application/json", true)
	rpcErr = testutil.JSON(t, body)["error"].(map[string]any)
	if resp.StatusCode != http.StatusNotAcceptable || rpcErr["code"] != float64(-32000) {
		t.Fatalf("POST accept: %d %s", resp.StatusCode, body)
	}

	both := "application/json, text/event-stream"
	resp, body = e.request(t, http.MethodPost, path, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}, both, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST initialize: %d %s", resp.StatusCode, body)
	}
	result := testutil.JSON(t, body)["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("POST protocol: %s", body)
	}

	resp, body = e.request(t, http.MethodPost, path, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call"}, both, true)
	rpcErr = testutil.JSON(t, body)["error"].(map[string]any)
	if rpcErr["message"] != "Method not supported yet" {
		t.Fatalf("POST tools/call: %s", body)
	}

	// Notification (no id) => 202 empty.
	resp, body = e.request(t, http.MethodPost, path, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, both, true)
	if resp.StatusCode != http.StatusAccepted || len(body) != 0 {
		t.Fatalf("POST notification: %d %q", resp.StatusCode, body)
	}

	// messages without sid => 405 empty.
	resp, body = e.request(t, http.MethodPost, "/api/api/mcp/messages", map[string]any{}, "application/json", false)
	if resp.StatusCode != http.StatusMethodNotAllowed || len(body) != 0 {
		t.Fatalf("messages no sid: %d %q", resp.StatusCode, body)
	}
	// invalid sid => 400 message.
	resp, body = e.request(t, http.MethodPost, "/api/api/mcp/messages?sid=bogus", map[string]any{}, "application/json", false)
	if resp.StatusCode != http.StatusBadRequest || testutil.JSON(t, body)["message"] != "Invalid session ID" {
		t.Fatalf("messages bad sid: %d %s", resp.StatusCode, body)
	}
}

type sseEvent struct {
	Event string
	Data  string
}

func readEvents(t *testing.T, body io.Reader) <-chan sseEvent {
	t.Helper()
	ch := make(chan sseEvent, 8)
	go func() {
		defer close(ch)
		scanner := bufio.NewScanner(body)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		event := ""
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "event: ") {
				event = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				ch <- sseEvent{Event: event, Data: strings.TrimPrefix(line, "data: ")}
				event = ""
			}
		}
	}()
	return ch
}

func TestProfileSSEStream(t *testing.T) {
	e := newMCPProfEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		e.Server.URL+"/api/api/mcp/"+e.ProfileID, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+e.Key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status: %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content type: %q", ct)
	}
	events := readEvents(t, resp.Body)

	var endpoint string
	select {
	case ev := <-events:
		if ev.Event != "endpoint" {
			t.Fatalf("first event: %#v", ev)
		}
		endpoint = ev.Data
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for endpoint event")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	sid := u.Query().Get("sid")
	if sid == "" {
		t.Fatalf("endpoint has no sid: %s", endpoint)
	}
	if !strings.HasSuffix(u.Path, "/api/mcp/sse") {
		t.Fatalf("endpoint path: %s", endpoint)
	}

	// Enqueue an initialize request through the advertised endpoint.
	resp2, err := http.Post(u.String(), "application/json",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("messages status: %d", resp2.StatusCode)
	}

	select {
	case ev := <-events:
		if ev.Event != "message" {
			t.Fatalf("response event: %#v", ev)
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(ev.Data), &msg); err != nil {
			t.Fatal(err)
		}
		result, _ := msg["result"].(map[string]any)
		if result["protocolVersion"] != "2025-06-18" {
			t.Fatalf("stream initialize: %s", ev.Data)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for initialize response")
	}

	// tools/list over the stream returns an empty array.
	resp3, err := http.Post(u.String(), "application/json",
		strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	select {
	case ev := <-events:
		var msg map[string]any
		_ = json.Unmarshal([]byte(ev.Data), &msg)
		result, _ := msg["result"].(map[string]any)
		tools, _ := result["tools"].([]any)
		if len(tools) != 0 {
			t.Fatalf("stream tools: %s", ev.Data)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for tools response")
	}
}

func makeAccessToken(t *testing.T, secret string) (token, tokenID, tokenSecret string) {
	t.Helper()
	id := make([]byte, 16)
	matter := make([]byte, 32)
	_, _ = rand.Read(id)
	_, _ = rand.Read(matter)
	keyData := append(append([]byte{}, id...), matter...)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(keyData)
	token = "mcprelay_at_" + base64.RawURLEncoding.EncodeToString(keyData) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	buf := append(append(append([]byte{}, salt...), id...), matter...)
	hash := sha256.Sum256(buf)
	tokenID = hex.EncodeToString(id)
	tokenSecret = base64.RawURLEncoding.EncodeToString(salt) + "$" + base64.RawURLEncoding.EncodeToString(hash[:])
	return token, tokenID, tokenSecret
}

func TestRoute25OAuthToken(t *testing.T) {
	e := newMCPProfEnv(t)
	token, tokenID, tokenSecret := makeAccessToken(t, e.Config.SessionSecret)

	var clientUUID string
	if err := e.DB.QueryRow(context.Background(), `
		INSERT INTO oauth_clients (client_id, meta, secrets, owner_id)
		VALUES ('mcprelay_ci_test', '{}', '[]', $1) RETURNING id`, e.UserID).Scan(&clientUUID); err != nil {
		t.Fatal(err)
	}
	resource := e.Config.CORSOrigin + "/api/profiles/" + e.ProfileID + "/mcp"
	if _, err := e.DB.Exec(context.Background(), `
		INSERT INTO oauth_tokens (access_token, token_id, token_secret, client_id, user_id, resource_uri,
		                          scope, access_token_expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, '', NOW() + INTERVAL '1 hour')`,
		token, tokenID, tokenSecret, clientUUID, e.UserID, resource); err != nil {
		t.Fatal(err)
	}

	path := "/api/profiles/" + e.ProfileID + "/mcp"
	req, _ := http.NewRequest(http.MethodPost, e.Server.URL+path,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("oauth initialize: %d %s", resp.StatusCode, body)
	}
	result := testutil.JSON(t, body)["result"].(map[string]any)
	if result["protocolVersion"] != "2024-11-05" {
		t.Fatalf("oauth result: %s", body)
	}

	// A token bound to a different resource must yield 403 + WWW-Authenticate.
	otherProfile := uuid(t)
	otherResource := e.Config.CORSOrigin + "/api/profiles/" + otherProfile + "/mcp"
	if _, err := e.DB.Exec(context.Background(),
		`UPDATE oauth_tokens SET resource_uri = $1 WHERE token_id = $2`, otherResource, tokenID); err != nil {
		t.Fatal(err)
	}
	req2, _ := http.NewRequest(http.MethodPost, e.Server.URL+path,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Accept", "application/json")
	req2.Header.Set("Authorization", "Bearer "+token)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong resource: %d %s", resp2.StatusCode, body2)
	}
	if !strings.Contains(resp2.Header.Get("WWW-Authenticate"), "insufficient_scope") {
		t.Fatalf("WWW-Authenticate: %q", resp2.Header.Get("WWW-Authenticate"))
	}
}
