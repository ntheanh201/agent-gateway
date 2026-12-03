package mcpsse_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"mcp-relay/api/internal/mcpclient"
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

type sseEnv struct {
	*testutil.Env
	Key    string
	UserID string
}

func newSSEEnv(t *testing.T) *sseEnv {
	t.Helper()
	e := testutil.New(t)
	userID := uuid(t)
	e.SeedUser(userID, "sse-"+userID+"@example.com", "sse_"+userID[:8], "SSE")
	key := "mcpr_" + security.RandomToken(16)
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO api_keys (user_id, name, key_hash) VALUES ($1, $2, $3)`,
		userID, "test", security.SHA256Hex(key)); err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	return &sseEnv{Env: e, Key: key, UserID: userID}
}

func (e *sseEnv) seedServer(t *testing.T, name, authType string) string {
	t.Helper()
	var id string
	if err := e.DB.QueryRow(context.Background(), `
		INSERT INTO mcp_servers (name, endpoint, transport, auth_type, auth_config, headers, allowed_tools, submitter_id, status)
		VALUES ($1, 'https://mcp.example.com/mcp', 'http', $2, '{}', '{}', '[]', $3, 'published')
		RETURNING id`, name, authType, e.UserID).Scan(&id); err != nil {
		t.Fatalf("seed server: %v", err)
	}
	return id
}

type frame struct {
	event string
	data  string
}

func readFrames(t *testing.T, body io.Reader) <-chan frame {
	t.Helper()
	ch := make(chan frame, 16)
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
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ch <- frame{event: event, data: strings.TrimPrefix(line, "data: ")}
				event = ""
			}
		}
	}()
	return ch
}

func TestRegistrySSEStream(t *testing.T) {
	e := newSSEEnv(t)
	serverID := e.seedServer(t, "stripe", "none")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		e.Server.URL+"/api/mcp/servers/"+serverID+"/sse", nil)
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
		t.Fatalf("status: %d", resp.StatusCode)
	}
	for _, header := range []string{"Content-Type", "Cache-Control", "Connection"} {
		if resp.Header.Get(header) == "" {
			t.Fatalf("missing header %s", header)
		}
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("ACAO: %q", resp.Header.Get("Access-Control-Allow-Origin"))
	}

	frames := readFrames(t, resp.Body)
	var first frame
	select {
	case first = <-frames:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for session frame")
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(first.data), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope["type"] != "session" {
		t.Fatalf("first frame: %s", first.data)
	}
	server := envelope["server"].(map[string]any)
	if server["id"] != serverID || server["transport"] != "http" {
		t.Fatalf("server envelope: %s", first.data)
	}
	sessionID, err := mcpclient.UnsealString(envelope["sid"].(string), e.Config.SessionSecret)
	if err != nil {
		t.Fatalf("unseal sid: %v", err)
	}
	if !strings.HasPrefix(sessionID, "test_"+e.UserID+"_"+serverID+"_") {
		t.Fatalf("session id format: %s", sessionID)
	}

	// Queue a message and expect it on the stream.
	if _, err := e.DB.Exec(context.Background(),
		`INSERT INTO sse_session_queue (sse_session_id, data, created_at) VALUES ($1, $2, NOW())`,
		sessionID, `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`); err != nil {
		t.Fatalf("insert queue: %v", err)
	}
	select {
	case msg := <-frames:
		if msg.event != "" {
			t.Fatalf("route 12 frames must not carry event: %#v", msg)
		}
		if !strings.Contains(msg.data, `"ok":true`) {
			t.Fatalf("queued frame: %s", msg.data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for queued message")
	}
	cancel()
}

func TestRegistrySSEOAuthRequiresToken(t *testing.T) {
	e := newSSEEnv(t)
	serverID := e.seedServer(t, "oauth-server", "oauth")
	req, _ := http.NewRequest(http.MethodGet, e.Server.URL+"/api/mcp/servers/"+serverID+"/sse", nil)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+e.Key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status: %d %s", resp.StatusCode, body)
	}
	payload := testutil.JSON(t, body)
	if payload["error"] != "OAuth token required. Please authenticate first." {
		t.Fatalf("body: %s", body)
	}
	if !strings.Contains(payload["authUrl"].(string), "/api/oauth/login/"+serverID) {
		t.Fatalf("authUrl: %s", body)
	}
}

func TestRegistrySSEUnknownServer(t *testing.T) {
	e := newSSEEnv(t)
	req, _ := http.NewRequest(http.MethodGet, e.Server.URL+"/api/mcp/servers/"+uuid(t)+"/sse", nil)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+e.Key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status: %d", resp.StatusCode)
	}
}
