package agentapi_test

import (
	"strings"
	"testing"
)

type obj = map[string]any

// One piece of work: a read, a Proposal, its approval and its execution are one
// trace, and only those party to it see it.
func TestTrace(t *testing.T) {
	f := setup(t)
	id, key := f.agent("shift-assistant", "users", nil)
	f.grant(aliceID, id, "destructive")

	const traceID, parentID = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	traceparent := "00-" + traceID + "-" + parentID + "-01"
	read := f.ok(f.call(key, "POST", "/agent/v1/tools/ops_get_metric", obj{}, "Act-For", aliceID, "traceparent", traceparent), 200)
	if h := read.header.Get("traceparent"); !strings.HasPrefix(h, "00-"+traceID+"-") || strings.Contains(h, parentID) {
		t.Fatalf("response traceparent: %q", h)
	}
	proposal := f.ok(f.call(key, "POST", "/agent/v1/proposals",
		obj{"method": "POST", "path": "/agent/v1/tools/ops_restart_service", "body": obj{"service_id": "svc-1"}},
		"Act-For", aliceID, "traceparent", traceparent), 201)
	pid := proposal.body["id"].(string)
	if proposal.body["trace_id"] != traceID {
		t.Fatalf("proposal: %s", proposal.raw)
	}
	f.as(aliceID, "POST", "/api/gateway/proposals/"+pid+"/approve", nil, 200)

	// Without a traceparent a request starts its own trace.
	own := f.ok(f.call(key, "POST", "/agent/v1/mcp", rpc("tools/call", obj{"name": "ops_get_metric", "arguments": obj{}}), "Act-For", aliceID), 200)
	other := strings.Split(own.header.Get("traceparent"), "-")[1]
	if other == traceID || f.value(`SELECT count(*)::text FROM gateway_events WHERE trace_id = $1 AND parent_span_id IS NULL`, other) != "1" {
		t.Fatalf("new trace %q", other)
	}

	detail := f.as(aliceID, "GET", "/api/gateway/traces/"+traceID, nil, 200)
	spans := detail["spans"].([]any)
	byKind := map[string][]map[string]any{}
	kinds := []string{}
	for _, s := range spans {
		m := s.(map[string]any)
		kinds = append(kinds, m["kind"].(string))
		byKind[m["kind"].(string)] = append(byKind[m["kind"].(string)], m)
	}
	if strings.Join(kinds, " ") != "tool tool proposal approval execution" {
		t.Fatalf("kinds: %v", kinds)
	}
	p, approval, execution := byKind["proposal"][0], byKind["approval"][0], byKind["execution"][0]
	for _, tool := range byKind["tool"] {
		if tool["parent_span_id"] != parentID || tool["caller"] != "shift-assistant" || tool["target"] != "Ops" {
			t.Fatalf("tool span: %v", tool)
		}
	}
	if p["parent_span_id"] != byKind["tool"][1]["span_id"] || p["status"] != "executed" ||
		approval["parent_span_id"] != p["span_id"] || approval["caller"] != "alice@example.com" || approval["decision"] != "approved" ||
		execution["parent_span_id"] != p["span_id"] || execution["decision"] != "executed" ||
		p["ref"].(map[string]any)["id"] != pid || approval["span_id"] == execution["span_id"] {
		t.Fatalf("tree: %v", spans)
	}

	list := f.as(aliceID, "GET", "/api/gateway/traces?window=1h&agent=shift-assistant", nil, 200)["traces"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["trace_id"] != other {
		t.Fatalf("list: %v", list)
	}
	sum := list[1].(map[string]any)
	if sum["spans"] != 5.0 || sum["tool_calls"] != 2.0 || sum["proposals"] != 1.0 || sum["a2a_calls"] != 0.0 ||
		sum["blocked"] != 0.0 || sum["agents"].([]any)[0] != "shift-assistant" ||
		sum["root"].(map[string]any)["name"] != "ops_get_metric" {
		t.Fatalf("summary: %v", sum)
	}
	// The agent's owner and an administrator see it; another user does not.
	f.as(ownerID, "GET", "/api/gateway/traces/"+traceID, nil, 200)
	f.as(adminID, "GET", "/api/gateway/traces/"+traceID, nil, 200)
	f.as(bobID, "GET", "/api/gateway/traces/"+traceID, nil, 404)
	if n := len(f.as(bobID, "GET", "/api/gateway/traces", nil, 200)["traces"].([]any)); n != 0 {
		t.Fatalf("bob sees %d traces", n)
	}
	if n := len(f.as(adminID, "GET", "/api/gateway/traces?limit=1", nil, 200)["traces"].([]any)); n != 1 {
		t.Fatalf("limit: %d", n)
	}
	if n := len(f.as(adminID, "GET", "/api/gateway/traces?agent=nobody", nil, 200)["traces"].([]any)); n != 0 {
		t.Fatalf("unknown agent: %d", n)
	}

	// A rejection is a span too.
	second := f.ok(f.call(key, "POST", "/agent/v1/proposals",
		obj{"method": "POST", "path": "/agent/v1/tools/ops_restart_service", "body": obj{"service_id": "svc-2"}},
		"Act-For", aliceID), 201).body
	f.as(aliceID, "POST", "/api/gateway/proposals/"+second["id"].(string)+"/reject", nil, 200)
	rejected := f.as(aliceID, "GET", "/api/gateway/traces/"+second["trace_id"].(string), nil, 200)["spans"].([]any)
	if len(rejected) != 3 || rejected[2].(map[string]any)["decision"] != "rejected" {
		t.Fatalf("rejected: %v", rejected)
	}
}
