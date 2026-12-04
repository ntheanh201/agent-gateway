package otlp_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	resource "go.opentelemetry.io/proto/otlp/resource/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/otelx"
	"mcp-relay/api/internal/testutil"
	"mcp-relay/api/internal/tracectx"
)

const (
	ownerID = "11111111-1111-4111-8111-111111111111"
	adminID = "22222222-2222-4222-8222-222222222222"
	otherID = "33333333-3333-4333-8333-333333333333"
	traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	gwSpan  = "00f067aa0ba902b7"
)

type obj = map[string]any

type fixture struct {
	*testutil.Env
	t       *testing.T
	agentID string
	key     string
}

func setup(t *testing.T) *fixture {
	f := &fixture{Env: testutil.New(t), t: t}
	f.SeedUser(ownerID, "owner@example.com", "owner", "Owner")
	f.SeedUser(adminID, "admin@example.com", "admin", "Admin")
	f.SeedUser(otherID, "other@example.com", "other", "Other")
	f.GrantSuperAdmin(adminID)
	f.agentID = f.console(ownerID, "POST", "/api/agents", obj{"name": "reporter", "kind": "external"}, 200)["id"].(string)
	f.key = f.console(ownerID, "POST", "/api/agents/"+f.agentID+"/keys", nil, 200)["key"].(string)
	f.console(adminID, "POST", "/api/agents/"+f.agentID+"/approve", nil, 200)
	return f
}

func (f *fixture) console(userID, method, path string, body any, want int) obj {
	f.t.Helper()
	f.LoginAs(userID)
	resp, data := f.Do(method, path, body)
	if resp.StatusCode != want {
		f.t.Fatalf("%s %s: got %d want %d: %s", method, path, resp.StatusCode, want, data)
	}
	return testutil.JSON(f.t, data)
}

func (f *fixture) post(key, contentType string, body []byte, want int, header ...string) []byte {
	f.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, f.URL("/v1/traces"), bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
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
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		f.t.Fatalf("POST /v1/traces: got %d want %d: %s", resp.StatusCode, want, data)
	}
	return data
}

func (f *fixture) count() int {
	f.t.Helper()
	var n int
	if err := f.DB.QueryRow(context.Background(), `SELECT count(*) FROM agent_spans`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func jsonSpans(spans ...string) []byte {
	return []byte(`{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"someone-else"}}]},
		"scopeSpans":[{"scope":{"name":"lab"},"spans":[` + strings.Join(spans, ",") + `]}]}]}`)
}

func jsonSpan(trace, span, parent, name string) string {
	now := time.Now().UnixNano()
	return fmt.Sprintf(`{"traceId":%q,"spanId":%q,"parentSpanId":%q,"name":%q,"kind":2,
		"startTimeUnixNano":"%d","endTimeUnixNano":"%d","status":{"code":2,"message":"mail jane.doe@example.com"},
		"attributes":[{"key":"gen_ai.usage.input_tokens","value":{"intValue":"7"}},{"key":"note","value":{"stringValue":"call 0912345678"}}],
		"links":[{"traceId":"zz"}],"unknownField":1}`, trace, span, parent, name, now-5e6, now)
}

func id(s string) []byte { b, _ := hex.DecodeString(s); return b }

func TestIngestAuth(t *testing.T) {
	f := setup(t)
	body := jsonSpans(jsonSpan(traceID, "aaaaaaaaaaaaaaaa", gwSpan, "work"))
	f.post("", "application/json", body, 401)
	f.post("mcpr_0123456789abcdef", "application/json", body, 401)
	f.post("agt_not-a-key", "application/json", body, 401)
	f.LoginAs(adminID) // a console session is not enough either
	if resp, _ := f.Do(http.MethodPost, "/v1/traces", obj{}); resp.StatusCode != 401 {
		t.Fatal("session accepted", resp.StatusCode)
	}
	f.console(adminID, "POST", "/api/agents/"+f.agentID+"/suspend", nil, 200)
	f.post(f.key, "application/json", body, 403)
	if n := f.count(); n != 0 {
		t.Fatal("stored", n)
	}
}

func TestIngestLimits(t *testing.T) {
	f := setup(t)
	f.post(f.key, "text/plain", []byte("x"), 415)
	f.post(f.key, "application/json", []byte("not json"), 400)
	f.post(f.key, "application/x-protobuf", []byte("not protobuf"), 400)
	f.post(f.key, "application/json", bytes.Repeat([]byte(" "), 1<<20+1), 413)
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	_, _ = w.Write(bytes.Repeat([]byte(" "), 5<<20))
	_ = w.Close()
	f.post(f.key, "application/json", z.Bytes(), 413, "Content-Encoding", "gzip")

	// Bad spans are rejected one by one.
	data := f.post(f.key, "application/json", jsonSpans(
		jsonSpan("zz", "aaaaaaaaaaaaaaaa", "", "bad trace"),
		jsonSpan(traceID, "aaaaaaaaaaaaaaaa", "xx", "bad parent"),
		jsonSpan(traceID, "bbbbbbbbbbbbbbbb", "", "good")), 200)
	if !strings.Contains(string(data), `"rejectedSpans":"2"`) || f.count() != 1 {
		t.Fatal(string(data), f.count())
	}
	for range 200 {
		req, _ := http.NewRequest(http.MethodPost, f.URL("/v1/traces"), strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+f.key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 429 {
			if resp.Header.Get("Retry-After") == "" {
				t.Fatal("no Retry-After")
			}
			return
		}
	}
	t.Fatal("never rate limited")
}

// Spans sent as JSON and protobuf are stored under the sending agent and merged
// into the trace of the gateway's own spans.
func TestIngestAndMerge(t *testing.T) {
	f := setup(t)
	if _, err := f.DB.Exec(context.Background(), `
		INSERT INTO a2a_calls (trace_id, span_id, caller_agent_id, method, decision, latency_ms, started_at)
		VALUES ($1, $2, $3, 'SendMessage', 'allowed', 50, now() - interval '1 second')`, traceID, gwSpan, f.agentID); err != nil {
		t.Fatal(err)
	}
	body := jsonSpans(jsonSpan(traceID, "aaaaaaaaaaaaaaaa", gwSpan, "json work"))
	f.post(f.key, "application/json", body, 200)
	f.post(f.key, "application/json", body, 200) // a retry is not a second span

	now := uint64(time.Now().UnixNano())
	request := &collector.ExportTraceServiceRequest{ResourceSpans: []*trace.ResourceSpans{{
		Resource: &resource.Resource{},
		ScopeSpans: []*trace.ScopeSpans{{Spans: []*trace.Span{{
			TraceId: id(traceID), SpanId: id("cccccccccccccccc"), ParentSpanId: id("aaaaaaaaaaaaaaaa"),
			Name: "protobuf work", StartTimeUnixNano: now, EndTimeUnixNano: now + 1e6,
			Attributes: []*common.KeyValue{{Key: "ok", Value: &common.AnyValue{Value: &common.AnyValue_BoolValue{BoolValue: true}}}},
		}}}},
	}}}
	raw, err := proto.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	_, _ = w.Write(raw)
	_ = w.Close()
	data := f.post(f.key, "application/x-protobuf", z.Bytes(), 200, "Content-Encoding", "gzip")
	if err := proto.Unmarshal(data, &collector.ExportTraceServiceResponse{}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(); n != 2 {
		t.Fatal("stored", n)
	}
	var stored string
	if err := f.DB.QueryRow(context.Background(),
		`SELECT attributes::text || status_message || findings::text FROM agent_spans WHERE name = 'json work'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "0912345678") || strings.Contains(stored, "jane.doe@") || !strings.Contains(stored, `"gen_ai.usage.input_tokens": 7`) {
		t.Fatal(stored)
	}

	for _, user := range []string{adminID, ownerID} {
		spans := f.console(user, "GET", "/api/gateway/traces/"+traceID, nil, 200)["spans"].([]any)
		byName := map[string]obj{}
		for _, s := range spans {
			byName[s.(obj)["name"].(string)] = s.(obj)
		}
		a, c := byName["json work"], byName["protobuf work"]
		if len(spans) != 3 || a == nil || c == nil || a["kind"] != "agent" || a["parent_span_id"] != gwSpan ||
			a["caller"] != "reporter" || a["status"] != "error" || c["parent_span_id"] != "aaaaaaaaaaaaaaaa" {
			t.Fatalf("spans: %v", spans)
		}
	}
	f.console(otherID, "GET", "/api/gateway/traces/"+traceID, nil, 404)
	list := f.console(ownerID, "GET", "/api/gateway/traces", nil, 200)["traces"].([]any)
	if len(list) != 1 || list[0].(obj)["spans"] != 3.0 {
		b, _ := json.Marshal(list)
		t.Fatal(string(b))
	}
}

// An agent that only reports its own spans (no call through the gateway yet)
// still gets its traces listed, for its owner and the admins only.
func TestAgentOnlyTraceListed(t *testing.T) {
	f := setup(t)
	const root, child = "dddddddddddddddd", "eeeeeeeeeeeeeeee"
	f.post(f.key, "application/json", jsonSpans(jsonSpan(traceID, root, "", "assign task"),
		jsonSpan(traceID, child, root, "POST /issues")), 200)

	for _, user := range []string{ownerID, adminID} {
		list := f.console(user, "GET", "/api/gateway/traces", nil, 200)["traces"].([]any)
		if len(list) != 1 {
			b, _ := json.Marshal(list)
			t.Fatal(user, string(b))
		}
		got := list[0].(obj)
		r := got["root"].(obj)
		if got["trace_id"] != traceID || got["spans"] != 2.0 || r["kind"] != "agent" || r["name"] != "assign task" ||
			len(got["agents"].([]any)) != 1 || got["agents"].([]any)[0] != "reporter" {
			b, _ := json.Marshal(got)
			t.Fatal(string(b))
		}
	}
	if list := f.console(otherID, "GET", "/api/gateway/traces", nil, 200)["traces"].([]any); len(list) != 0 {
		t.Fatal("other user sees", list)
	}
	byAgent := f.console(ownerID, "GET", "/api/gateway/traces?agent=reporter", nil, 200)["traces"].([]any)
	other := f.console(ownerID, "GET", "/api/gateway/traces?agent=nobody", nil, 200)["traces"].([]any)
	if len(byAgent) != 1 || len(other) != 0 {
		t.Fatal(len(byAgent), len(other))
	}
}

// A proposal, its approval and its execution are exported as one tree.
func TestGateSpans(t *testing.T) {
	f := setup(t)
	memory := tracetest.NewInMemoryExporter()
	shutdown := otelx.SetExporter(memory, "")
	defer func() { _ = shutdown(context.Background()) }()
	var profile, server string
	ctx := context.Background()
	if err := f.DB.QueryRow(ctx, `INSERT INTO profiles (name, user_id) VALUES ('p', $1) RETURNING id::text`, ownerID).Scan(&profile); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.QueryRow(ctx, `INSERT INTO mcp_servers (name, endpoint, transport, auth_type, submitter_id, status)
		VALUES ('Ops', 'http://ops', 'http', 'none', $1, 'published') RETURNING id::text`, ownerID).Scan(&server); err != nil {
		t.Fatal(err)
	}
	g := gate.New(f.DB, f.Config, nil)
	request := tracectx.Span{TraceID: traceID, SpanID: gwSpan, ParentSpanID: "b7ad6b7169203331", Sampled: true}
	traced := tracectx.With(ctx, request)
	invoke := func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"content":[{"type":"text","text":"done"}]}`), nil
	}
	_, out, err := g.Handle(traced, gate.Call{
		UserID: ownerID, ProfileID: profile, ServerID: server, ServerName: "Ops", ToolName: "ops_restart",
		UpstreamTool: "restart", Rule: gate.Rule{Risk: gate.RiskWrite}, Arguments: json.RawMessage(`{"service":"value-x"}`),
	}, invoke)
	if err != nil || out.Proposal == nil {
		t.Fatal(out, err)
	}
	p, err := g.Claim(ctx, out.Proposal.ID, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Execute(ctx, p, invoke); err != nil {
		t.Fatal(err)
	}
	spans := map[string]tracetest.SpanStub{}
	attrs := map[string]map[string]string{}
	for _, s := range memory.GetSpans() {
		m := map[string]string{}
		for _, a := range s.Attributes {
			m[string(a.Key)] = a.Value.Emit()
			if strings.Contains(a.Value.Emit(), "value-x") {
				t.Fatal("arguments exported")
			}
		}
		record := m["agent_gateway.record"]
		spans[record], attrs[record] = s, m
		if s.SpanContext.TraceID().String() != traceID {
			t.Fatal("other trace", s.Name)
		}
	}
	if len(spans) != 4 {
		t.Fatalf("records: %v", attrs)
	}
	call, proposal, approval, execution := spans["tool_call"], spans["proposal"], spans["approval"], spans["execution"]
	if call.SpanContext.SpanID().String() != gwSpan || call.Parent.SpanID().String() != request.ParentSpanID ||
		proposal.Parent.SpanID().String() != gwSpan ||
		approval.Parent.SpanID() != proposal.SpanContext.SpanID() || execution.Parent.SpanID() != proposal.SpanContext.SpanID() {
		t.Fatalf("tree: %+v", attrs)
	}
	a := attrs["tool_call"]
	if call.Name != "tools/call ops_restart" || a["gen_ai.operation.name"] != "execute_tool" || a["gen_ai.tool.name"] != "ops_restart" ||
		a["mcp.method.name"] != "tools/call" || a["agent_gateway.decision"] != "proposal" ||
		attrs["approval"]["agent_gateway.approver.id"] != ownerID || attrs["execution"]["agent_gateway.decision"] != "executed" {
		t.Fatalf("attributes: %v", attrs)
	}
}

// Ingested spans are forwarded to the gateway's collector under the agent's
// registered name, redacted as stored, whatever service.name they reported.
func TestIngestForwards(t *testing.T) {
	f := setup(t)
	memory := tracetest.NewInMemoryExporter()
	shutdown := otelx.SetExporter(memory, "")
	defer func() { _ = shutdown(context.Background()) }()

	f.post(f.key, "application/json", jsonSpans(jsonSpan(traceID, "aaaaaaaaaaaaaaaa", gwSpan, "json work")), 200)
	got := memory.GetSpans()
	if len(got) != 1 {
		t.Fatal("forwarded", len(got))
	}
	s := got[0]
	service := ""
	for _, kv := range s.Resource.Attributes() {
		if kv.Key == "service.name" {
			service = kv.Value.AsString()
		}
	}
	if service != "reporter" || s.Name != "json work" || s.Parent.SpanID().String() != gwSpan || s.SpanContext.TraceID().String() != traceID {
		t.Fatalf("span: service=%q name=%q parent=%s", service, s.Name, s.Parent.SpanID())
	}
	for _, kv := range s.Attributes {
		if strings.Contains(kv.Value.Emit(), "0912345678") {
			t.Fatal("not redacted:", kv.Key)
		}
	}
}
