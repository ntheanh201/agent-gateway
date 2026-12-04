package agentevents_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	core "mcp-relay/api/internal/agentevents"
	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/testutil"
)

const (
	ownerID = "11111111-1111-4111-8111-111111111111"
	otherID = "22222222-2222-4222-8222-222222222222"
	profile = "33333333-3333-4333-8333-333333333333"
)

type fixture struct {
	*testutil.Env
	t            *testing.T
	agent, key   string
	keyID        string
	other, okKey string // a second agent and its key
}

func setup(t *testing.T) *fixture {
	e := testutil.New(t)
	e.App.Events.Params = core.Params{PingInterval: 100 * time.Millisecond, AckDeadline: time.Minute, MissedAcksLimit: 3, Retention: 72 * time.Hour}
	f := &fixture{Env: e, t: t}
	e.SeedUser(ownerID, "owner@example.com", "owner", "Owner")
	e.SeedUser(otherID, "other@example.com", "other", "Other")
	f.exec(`INSERT INTO profiles (id, user_id, name) VALUES ($1, $2, 'p')`, profile, ownerID)
	f.agent, f.key, f.keyID = f.newAgent("one")
	f.other, f.okKey, _ = f.newAgent("two")
	t.Cleanup(core.CloseAll)
	return f
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.DB.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatalf("exec: %v", err)
	}
}

func (f *fixture) one(sql string, args ...any) string {
	f.t.Helper()
	var s string
	if err := f.DB.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		f.t.Fatalf("query: %v", err)
	}
	return s
}

func (f *fixture) newAgent(name string) (id, key, keyID string) {
	f.t.Helper()
	id = f.one(`INSERT INTO agents (name, owner_id, profile_id, status) VALUES ($1, $2, $3, 'active') RETURNING id::text`, name, ownerID, profile)
	key, prefix, hash := agents.NewKey()
	keyID = f.one(`INSERT INTO agent_keys (agent_id, prefix, key_hash) VALUES ($1, $2, $3) RETURNING id::text`, id, prefix, hash)
	return id, key, keyID
}

func (f *fixture) emit(eventType string, data map[string]any) {
	f.t.Helper()
	if err := core.Emit(context.Background(), f.DB, f.agent, ownerID, eventType, data); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) call(method, path, key string, header ...string) (*http.Response, []byte) {
	f.t.Helper()
	req, _ := http.NewRequest(method, f.URL(path), nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func (f *fixture) ack(id string) {
	f.t.Helper()
	if resp, body := f.call("POST", "/agent/v1/events/"+id+"/ack", f.key); resp.StatusCode != 204 {
		f.t.Fatalf("ack %s: %d %s", id, resp.StatusCode, body)
	}
}

func (f *fixture) problem(resp *http.Response, body []byte, status int, problemType string) {
	f.t.Helper()
	if resp.StatusCode != status || resp.Header.Get("Content-Type") != "application/problem+json" ||
		testutil.JSON(f.t, body)["type"] != "urn:agentapp:problem:"+problemType {
		f.t.Fatalf("want %d %s, got %d %s %s", status, problemType, resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
}

type message struct {
	id    string
	event core.CloudEvent
	data  map[string]any
}

type sse struct {
	t        *testing.T
	messages chan message
	pings    chan struct{}
	closed   chan struct{}
	cancel   context.CancelFunc
}

// open is a real SSE client against the test server.
func (f *fixture) open(query string, header ...string) *sse {
	f.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", f.URL("/agent/v1/events/stream"+query), nil)
	req.Header.Set("Authorization", "Bearer "+f.key)
	req.Header.Set("Accept", "text/event-stream")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		f.t.Fatalf("stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	s := &sse{t: f.t, messages: make(chan message, 100), pings: make(chan struct{}, 1000), closed: make(chan struct{}), cancel: cancel}
	f.t.Cleanup(cancel)
	go func() {
		defer close(s.closed)
		defer resp.Body.Close()
		scan := bufio.NewScanner(resp.Body)
		var m message
		for scan.Scan() {
			line := scan.Text()
			switch {
			case strings.HasPrefix(line, ":"):
				select {
				case s.pings <- struct{}{}:
				default:
				}
			case strings.HasPrefix(line, "id: "):
				m.id = line[4:]
			case strings.HasPrefix(line, "data: "):
				_ = json.Unmarshal([]byte(line[6:]), &m.event)
				_ = json.Unmarshal(m.event.Data, &m.data)
			case line == "" && m.id != "":
				s.messages <- m
				m = message{}
			}
		}
	}()
	return s
}

func (s *sse) next() message {
	s.t.Helper()
	select {
	case m := <-s.messages:
		return m
	case <-time.After(5 * time.Second):
		s.t.Fatal("no event")
		return message{}
	}
}

func (s *sse) silent(d time.Duration) {
	s.t.Helper()
	select {
	case m := <-s.messages:
		s.t.Fatalf("unexpected event %s %s", m.id, m.event.Type)
	case <-time.After(d):
	}
}

func (s *sse) ended() {
	s.t.Helper()
	select {
	case <-s.closed:
	case <-time.After(5 * time.Second):
		s.t.Fatal("stream still open")
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out: " + what)
}

func TestStreamFormatPingTypesAndAck(t *testing.T) {
	f := setup(t)
	s := f.open("?types=" + core.GrantCreated)
	f.emit(core.ProposalRejected, map[string]any{"id": "p0"})
	f.emit(core.GrantCreated, map[string]any{"grant_id": "g1", "token": "abc", "note": "key agt_abcdefghijklmnop here"})
	m := s.next()
	ce := m.event
	if m.id != ce.ID || ce.SpecVersion != "1.0" || ce.Type != core.GrantCreated || ce.Source != f.Config.CORSOrigin+"/agent/v1" ||
		ce.DataContentType != "application/json" || ce.Time == "" {
		t.Fatalf("cloud event: %+v", m)
	}
	if m.data["user"] != ownerID || m.data["grant_id"] != "g1" || strings.Contains(string(ce.Data), "agt_") || m.data["token"] != "[redacted]" {
		t.Fatalf("data: %s", ce.Data)
	}
	f.emit(core.GrantCreated, nil)
	if n := s.next(); n.id <= m.id {
		t.Fatalf("ids not increasing: %s %s", m.id, n.id)
	}
	s.silent(200 * time.Millisecond) // the unsubscribed type never arrives
	for range 3 {
		select {
		case <-s.pings:
		case <-time.After(time.Second):
			t.Fatal("no ping")
		}
	}
	f.ack(m.id)
	f.ack(m.id) // repeatable
	resp, body := f.call("POST", "/agent/v1/events/"+core.FormatID(999999)+"/ack", f.key)
	f.problem(resp, body, 404, "not-found")
	resp, body = f.call("POST", "/agent/v1/events/nonsense/ack", f.key)
	f.problem(resp, body, 404, "not-found")
	resp, body = f.call("POST", "/agent/v1/events/"+m.id+"/ack", f.okKey) // another agent's event
	f.problem(resp, body, 404, "not-found")
	// Idempotency-Key: same request replays, another request with the key is refused.
	f.call("POST", "/agent/v1/events/"+m.id+"/ack", f.key, "Idempotency-Key", "k1")
	if resp, _ := f.call("POST", "/agent/v1/events/"+m.id+"/ack", f.key, "Idempotency-Key", "k1"); resp.StatusCode != 204 || resp.Header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %v", resp.StatusCode, resp.Header)
	}
	resp, body = f.call("POST", "/agent/v1/events/"+core.FormatID(1)+"x/ack", f.key, "Idempotency-Key", "k1")
	f.problem(resp, body, 422, "idempotency-key-reuse")
}

func (f *fixture) catchUp(query string) []core.CloudEvent {
	f.t.Helper()
	resp, body := f.call("GET", "/agent/v1/events"+query, f.key)
	if resp.StatusCode != 200 {
		f.t.Fatalf("catch up: %d %s", resp.StatusCode, body)
	}
	var out struct {
		Events []core.CloudEvent `json:"events"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		f.t.Fatal(err)
	}
	return out.Events
}

func ids(events []core.CloudEvent) []string {
	out := []string{}
	for _, e := range events {
		out = append(out, e.ID)
	}
	return out
}

func TestResumeCatchUpAndGap(t *testing.T) {
	f := setup(t)
	for range 4 {
		f.emit(core.GrantCreated, nil)
	}
	all := ids(f.catchUp(""))
	if len(all) != 4 || !slices.IsSorted(all) {
		t.Fatalf("log: %v", all)
	}
	if got := ids(f.catchUp("?after=" + all[1] + "&limit=1")); !slices.Equal(got, all[2:3]) {
		t.Fatalf("after+limit: %v", got)
	}

	// Resume resends everything after the id, acknowledged or not, in order.
	f.ack(all[2])
	s := f.open("", "Last-Event-ID", all[0])
	for _, want := range all[1:] {
		if m := s.next(); m.id != want {
			t.Fatalf("resume: got %s want %s", m.id, want)
		}
	}
	s.cancel()
	s.ended()

	// Retention removes the first two.
	f.exec(`UPDATE agent_events SET created_at = now() - interval '73 hours' WHERE id <= $1::bigint`, all[1])
	f.exec(`UPDATE agent_events SET created_at = now() - interval '71 hours' WHERE id > $1::bigint`, all[1])
	if err := f.App.Events.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := ids(f.catchUp("")); !slices.Equal(got, all[2:]) {
		t.Fatalf("retention: %v", got)
	}
	if got := ids(f.catchUp("?after=" + all[1])); !slices.Equal(got, all[2:]) {
		t.Fatalf("nothing lost after the watermark: %v", got)
	}
	resp, body := f.call("GET", "/agent/v1/events?after="+all[0], f.key)
	f.problem(resp, body, 410, "cursor-expired")
	resp, body = f.call("GET", "/agent/v1/events?after=zzz", f.key)
	f.problem(resp, body, 400, "bad-request")

	s = f.open("?types="+core.GrantCreated, "Last-Event-ID", all[0])
	gap := s.next()
	if gap.event.Type != core.StreamGap || gap.data["user"] != ownerID || gap.id <= all[0] || gap.id >= all[2] {
		t.Fatalf("gap: %+v", gap)
	}
	if a, b := s.next(), s.next(); a.id != all[2] || b.id != all[3] {
		t.Fatalf("after gap: %s %s", a.id, b.id)
	}
	f.ack(gap.id)
}

func TestResendOneConnectionAndPresence(t *testing.T) {
	f := setup(t)
	f.App.Events.Params.AckDeadline = 400 * time.Millisecond
	a, b := f.open(""), f.open("")
	eventually(t, "two streams", func() bool { return core.OpenStreams(f.agent) == 2 })
	f.emit(core.GrantCreated, nil)
	recv := func() (message, *sse) {
		select {
		case m := <-a.messages:
			return m, a
		case m := <-b.messages:
			return m, b
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
			return message{}, nil
		}
	}
	first, on := recv()
	select { // delivered to one connection only
	case <-a.messages:
		t.Fatal("sent twice")
	case <-b.messages:
		t.Fatal("sent twice")
	case <-time.After(200 * time.Millisecond):
	}
	// Unacknowledged: resent, here to the other connection, and still listed.
	second, on2 := recv()
	if second.id != first.id || on2 == on {
		t.Fatalf("resend: %s %s same=%v", first.id, second.id, on == on2)
	}
	if got := ids(f.catchUp("")); !slices.Equal(got, []string{first.id}) {
		t.Fatalf("missed ack must stay in the log: %v", got)
	}
	presence := func() (bool, int) {
		online, seen, missed, err := core.Presence(context.Background(), f.DB, f.agent)
		if err != nil || seen == nil {
			t.Fatalf("presence: %v %v", seen, err)
		}
		return online, missed
	}
	eventually(t, "offline", func() bool { online, missed := presence(); return !online && missed >= 3 })
	f.ack(first.id)
	if online, missed := presence(); !online || missed != 0 {
		t.Fatalf("after ack: %v %d", online, missed)
	}

	f.LoginAs(ownerID)
	resp, body := f.Do("GET", "/api/agents/"+f.agent+"/presence", nil)
	v := testutil.JSON(t, body)
	if resp.StatusCode != 200 || v["online"] != true || v["open_streams"] != float64(2) || v["missed_acks"] != float64(0) || v["last_seen"] == nil {
		t.Fatalf("presence api: %d %s", resp.StatusCode, body)
	}
	f.LoginAs(otherID)
	if resp, _ := f.Do("GET", "/api/agents/"+f.agent+"/presence", nil); resp.StatusCode != 404 {
		t.Fatalf("stranger: %d", resp.StatusCode)
	}
	if resp, _ := f.call("GET", "/api/agents/"+f.agent+"/presence", f.key); resp.StatusCode < 400 {
		t.Fatalf("agent key on console route: %d", resp.StatusCode)
	}
}

// An event written to a connection that dropped is delivered again.
func TestRedeliveryAfterDisconnect(t *testing.T) {
	f := setup(t)
	f.App.Events.Params.AckDeadline = 300 * time.Millisecond
	s := f.open("")
	f.emit(core.GrantRevoked, nil)
	m := s.next()
	s.cancel()
	s.ended()
	if again := f.open("").next(); again.id != m.id {
		t.Fatalf("redelivery: %s %s", m.id, again.id)
	}
}

func TestAuthAndDisable(t *testing.T) {
	f := setup(t)
	for _, key := range []string{"", "mcpr_whatever", "agt_unknown"} {
		resp, body := f.call("GET", "/agent/v1/events", key)
		f.problem(resp, body, 401, "unauthorized")
	}
	f.LoginAs(ownerID) // a session is not an agent key
	if resp, _ := f.Do("GET", "/agent/v1/events", nil); resp.StatusCode != 401 {
		t.Fatalf("session: %d", resp.StatusCode)
	}

	s := f.open("")
	core.CloseAgent(f.agent)
	s.ended()
	eventually(t, "unsubscribed", func() bool { return core.OpenStreams(f.agent) == 0 })

	// Without a CloseAgent call the stream still notices.
	s = f.open("")
	f.exec(`UPDATE agents SET status = 'suspended' WHERE id = $1`, f.agent)
	s.ended()
	for _, path := range []string{"/agent/v1/events/stream", "/agent/v1/events"} {
		resp, body := f.call("GET", path, f.key)
		f.problem(resp, body, 403, "agent-disabled")
	}
	f.exec(`UPDATE agents SET status = 'active' WHERE id = $1`, f.agent)

	s = f.open("")
	f.exec(`INSERT INTO gateway_settings (key, value) VALUES ('kill_switch', 'true')`)
	s.ended()
	resp, body := f.call("GET", "/agent/v1/events", f.key)
	f.problem(resp, body, 403, "agent-disabled")
	f.exec(`DELETE FROM gateway_settings`)

	s = f.open("")
	f.exec(`UPDATE agent_keys SET revoked_at = now() WHERE id = $1`, f.keyID)
	s.ended()
	f.exec(`UPDATE agents SET status = 'revoked' WHERE id = $1`, f.agent)
	resp, body = f.call("GET", "/agent/v1/events", f.key)
	f.problem(resp, body, 403, "agent-disabled")
}

func TestProposalExpiryEmittedOnce(t *testing.T) {
	f := setup(t)
	insert := func(state, dedupe, in string) string {
		return f.one(`INSERT INTO proposals (profile_id, user_id, tool_name, upstream_tool, arguments, risk, effect, state, dedupe_key, expires_at, agent_id)
			VALUES ($1, $2, 't', 't', '{}', 'write', 'does t', $3, $4, now() + $5::interval, $6) RETURNING id::text`,
			profile, ownerID, state, dedupe, in, f.agent)
	}
	overdue := insert("pending", "a", "-1 second")
	lazily := insert("expired", "b", "-1 hour") // already expired by the gate
	insert("pending", "c", "1 hour")
	s := f.open("")
	for range 3 {
		if err := f.App.Events.Sweep(context.Background(), false); err != nil {
			t.Fatal(err)
		}
	}
	got := map[any]bool{}
	for range 2 {
		m := s.next()
		if m.event.Type != core.ProposalExpired || m.data["user"] != ownerID || m.data["state"] != "expired" {
			t.Fatalf("expiry event: %+v", m)
		}
		got[m.data["id"]] = true
	}
	if !got[overdue] || !got[lazily] {
		t.Fatalf("expired ids: %v", got)
	}
	s.silent(200 * time.Millisecond)
	if n := len(f.catchUp("")); n != 2 {
		t.Fatalf("events: %d", n)
	}
}

func TestSweepsStopEndsStreams(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.App.Events.Start(ctx)
	s := f.open("")
	cancel()
	s.ended()
	f.App.Events.Stop()
}
