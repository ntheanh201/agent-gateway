package otelx_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"mcp-relay/api/internal/otelx"
)

const (
	tid = "4bf92f3577b34da6a3ce929d0e0e4736"
	sid = "00f067aa0ba902b7"
	pid = "b7ad6b7169203331"
)

func TestEmit(t *testing.T) {
	ctx := context.Background()
	otelx.Emit(ctx, otelx.Span{TraceID: tid, SpanID: sid, Name: "before"}) // off: a no-op
	if otelx.Enabled() {
		t.Fatal("enabled without a pipeline")
	}
	memory := tracetest.NewInMemoryExporter()
	shutdown := otelx.SetExporter(memory, "gateway-test")
	start := time.Now().Add(-time.Second)
	otelx.Emit(ctx, otelx.Span{
		TraceID: tid, SpanID: sid, ParentSpanID: pid, Name: "tools/call x", Kind: otelx.KindServer,
		Start: start, End: start.Add(time.Second), Status: otelx.StatusError,
		Attrs: map[string]any{"gen_ai.tool.name": "x", "n": int64(3), "empty": "", "kinds": []string{"policy"}},
	})
	otelx.Emit(ctx, otelx.Span{TraceID: tid, SpanID: pid, Name: "root", Start: start})
	otelx.Emit(ctx, otelx.Span{TraceID: "nope", SpanID: sid, Name: "dropped"})
	spans := memory.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans: %+v", spans)
	}
	s := spans[0]
	if s.SpanContext.TraceID().String() != tid || s.SpanContext.SpanID().String() != sid ||
		s.Parent.SpanID().String() != pid || s.Parent.TraceID().String() != tid ||
		s.SpanKind != trace.SpanKindServer || s.Status.Code != codes.Error || s.EndTime.Sub(s.StartTime) != time.Second {
		t.Fatalf("span: %+v", s)
	}
	attrs := map[string]string{}
	for _, a := range s.Attributes {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	if len(attrs) != 3 || attrs["gen_ai.tool.name"] != "x" || attrs["n"] != "3" {
		t.Fatalf("attributes: %v", attrs)
	}
	if name, _ := s.Resource.Set().Value("service.name"); name.AsString() != "gateway-test" {
		t.Fatalf("resource: %v", s.Resource)
	}
	if spans[1].Parent.IsValid() || spans[1].EndTime.Before(spans[1].StartTime) {
		t.Fatalf("root span: %+v", spans[1])
	}
	if err := shutdown(ctx); err != nil || otelx.Enabled() {
		t.Fatal("not shut down", err)
	}
}

// Init exports over OTLP/HTTP to the endpoint of the standard variable, and
// shutdown flushes what is queued.
func TestInitExportsOverOTLP(t *testing.T) {
	got := make(chan *collector.ExportTraceServiceRequest, 4)
	collectorServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		request := &collector.ExportTraceServiceRequest{}
		if r.URL.Path != "/v1/traces" || proto.Unmarshal(body, request) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		got <- request
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer collectorServer.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collectorServer.URL)
	ctx := context.Background()
	shutdown, err := otelx.Init(ctx, otelx.Options{Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	otelx.Emit(ctx, otelx.Span{TraceID: tid, SpanID: sid, Name: "queued", Start: time.Now()})
	if err := shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case request := <-got:
		rs := request.ResourceSpans[0]
		service := ""
		for _, a := range rs.Resource.Attributes {
			if a.Key == "service.name" {
				service = a.Value.GetStringValue()
			}
		}
		if service != otelx.DefaultServiceName || rs.ScopeSpans[0].Spans[0].Name != "queued" {
			t.Fatalf("exported %v", request)
		}
	default:
		t.Fatal("shutdown did not flush")
	}
}
