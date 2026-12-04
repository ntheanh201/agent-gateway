package agents_test

import (
	"bufio"
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// An open SSE stream is re-checked on every message: suspending the agent or
// revoking its key applies without reconnecting.
func TestOpenStreamFollowsAgentState(t *testing.T) {
	f := setup(t)
	id, key := f.agent("streamer", true, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, f.URL("/api/mcp/"+f.profileID), nil)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream: %d", resp.StatusCode)
	}
	lines := bufio.NewScanner(resp.Body)
	next := func() string {
		for lines.Scan() {
			if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				return data
			}
		}
		t.Fatalf("stream ended: %v", lines.Err())
		return ""
	}
	endpoint, err := url.Parse(next())
	if err != nil {
		t.Fatal(err)
	}
	send := func(payload string) string {
		r, body := f.bearer("", "POST", "/api/mcp/messages?"+endpoint.RawQuery, payload)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("enqueue: %d %s", r.StatusCode, body)
		}
		return next()
	}
	toolCall := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ops_get_metric","arguments":{}}}`
	if got := send(toolCall); !strings.Contains(got, "done") {
		t.Fatalf("active: %s", got)
	}
	f.as(ownerID, "POST", "/api/agents/"+id+"/suspend", nil, 200)
	if got := send(toolCall); !strings.Contains(got, "agent is suspended") {
		t.Fatalf("suspended call: %s", got)
	}
	if got := send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); !strings.Contains(got, "agent is suspended") {
		t.Fatalf("suspended list: %s", got)
	}
	f.as(ownerID, "POST", "/api/agents/"+id+"/resume", nil, 200)
	f.exec(`UPDATE agent_keys SET revoked_at = now() WHERE agent_id = $1`, id)
	if got := send(toolCall); !strings.Contains(got, "Invalid or expired agent key") {
		t.Fatalf("revoked key: %s", got)
	}
	if f.calls.Load() != 1 {
		t.Fatalf("upstream calls: %d", f.calls.Load())
	}
}
