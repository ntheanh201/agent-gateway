package a2aproxy_test

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"mcp-relay/api/internal/otelx"
)

// Every A2A call is exported once; the target's traceparent names that span.
func TestCallSpans(t *testing.T) {
	f := setup(t)
	memory := tracetest.NewInMemoryExporter()
	shutdown := otelx.SetExporter(memory, "")
	defer func() { _ = shutdown(context.Background()) }()
	header := []string{"traceparent", "00-" + traceID + "-" + spanID + "-01"}
	f.call(f.callerKey, "POST", "/a2a/planner", send("hi"), 403, header...) // not allowed yet
	f.allow()
	f.call(f.callerKey, "POST", "/a2a/planner", send("hi"), 200, header...)
	spans := memory.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans: %+v", spans)
	}
	for i, decision := range []string{"blocked", "allowed"} {
		s := spans[i]
		attrs := map[string]string{}
		for _, a := range s.Attributes {
			attrs[string(a.Key)] = a.Value.Emit()
		}
		if s.Name != "invoke_agent planner" || s.SpanContext.TraceID().String() != traceID || s.Parent.SpanID().String() != spanID ||
			attrs["gen_ai.operation.name"] != "invoke_agent" || attrs["gen_ai.agent.name"] != "planner" ||
			attrs["gen_ai.agent.id"] != f.targetID || attrs["agent_gateway.caller.agent.id"] != f.callerID ||
			attrs["agent_gateway.decision"] != decision {
			t.Fatalf("%s: %s %v", decision, s.Name, attrs)
		}
	}
	forwarded := f.last().header.Get("traceparent")
	if want := "00-" + traceID + "-" + spans[1].SpanContext.SpanID().String() + "-01"; forwarded != want {
		t.Fatalf("traceparent %q, want %q", forwarded, want)
	}
}
