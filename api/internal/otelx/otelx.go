// Package otelx exports the gateway's finished spans as OpenTelemetry traces.
//
// The gateway already owns its trace and span ids (see tracectx), so spans are
// handed to the exporter as finished snapshots instead of being started through
// a Tracer. Export is asynchronous and never blocks or fails a call; without an
// OTLP endpoint Emit does nothing.
package otelx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// DefaultServiceName is the service.name used when OTEL_SERVICE_NAME is unset.
const DefaultServiceName = "agent-gateway"

const scopeName = "mcp-relay/api/gateway"

// Span kinds.
const (
	KindInternal = "internal"
	KindServer   = "server"
	KindClient   = "client"
)

// Span statuses. The empty string leaves the status unset.
const (
	StatusOK    = "ok"
	StatusError = "error"
)

// Span is one finished gateway span. Ids are lowercase hex (32 characters for a
// trace, 16 for a span); ParentSpanID is "" at the root. Attrs values may be
// string, bool, int, int64, float64 or []string; others are formatted.
type Span struct {
	TraceID, SpanID, ParentSpanID string
	Name, Kind                    string
	Start, End                    time.Time
	Status                        string
	Attrs                         map[string]any
	// Service, when set, replaces service.name: spans an agent sent to the
	// gateway are forwarded under the agent's own name.
	Service string
}

// Options configure Init. The exporter itself reads the standard
// OTEL_EXPORTER_OTLP_* variables (endpoint, headers, timeout, compression, TLS).
type Options struct {
	Enabled        bool // an OTLP endpoint is configured
	ServiceName    string
	ServiceVersion string
	Log            *slog.Logger
}

type pipeline struct {
	processor sdktrace.SpanProcessor
	resource  *resource.Resource
}

var current atomic.Pointer[pipeline]

// Init starts exporting over OTLP/HTTP when o.Enabled. The returned shutdown
// flushes the queued spans; it is never nil.
func Init(ctx context.Context, o Options) (shutdown func(context.Context) error, err error) {
	noop := func(context.Context) error { return nil }
	if !o.Enabled {
		return noop, nil
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return noop, fmt.Errorf("create OTLP exporter: %w", err)
	}
	if o.Log != nil {
		otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
			o.Log.Warn("OpenTelemetry export failed", "error", err)
		}))
	}
	return install(ctx, sdktrace.NewBatchSpanProcessor(exporter), o)
}

// SetExporter exports every span synchronously to exporter; it is meant for
// tests. The returned shutdown removes it.
func SetExporter(exporter sdktrace.SpanExporter, serviceName string) (shutdown func(context.Context) error) {
	shutdown, _ = install(context.Background(), sdktrace.NewSimpleSpanProcessor(exporter), Options{ServiceName: serviceName})
	return shutdown
}

func install(ctx context.Context, processor sdktrace.SpanProcessor, o Options) (func(context.Context) error, error) {
	name := o.ServiceName
	if name == "" {
		name = DefaultServiceName
	}
	attrs := []attribute.KeyValue{attribute.String("service.name", name)}
	if o.ServiceVersion != "" {
		attrs = append(attrs, attribute.String("service.version", o.ServiceVersion))
	}
	// OTEL_RESOURCE_ATTRIBUTES adds to these; the service name above wins.
	res, err := resource.New(ctx, resource.WithTelemetrySDK(), resource.WithFromEnv(), resource.WithAttributes(attrs...))
	if err != nil && !errors.Is(err, resource.ErrPartialResource) {
		res = resource.NewSchemaless(attrs...)
	}
	p := &pipeline{processor: processor, resource: res}
	current.Store(p)
	return func(ctx context.Context) error {
		current.CompareAndSwap(p, nil)
		return processor.Shutdown(ctx) // flushes
	}, nil
}

// resourceFor is the gateway resource, or a copy naming another service.
func (p *pipeline) resourceFor(service string) *resource.Resource {
	if service == "" {
		return p.resource
	}
	merged, err := resource.Merge(p.resource, resource.NewSchemaless(attribute.String("service.name", service)))
	if err != nil {
		return p.resource
	}
	return merged
}

// Enabled reports whether spans are exported.
func Enabled() bool { return current.Load() != nil }

// Emit records a finished gateway span: exported over OTLP when
// OTEL_EXPORTER_OTLP_ENDPOINT is set; a no-op otherwise. A span without a valid
// trace and span id is dropped.
func Emit(_ context.Context, s Span) {
	p := current.Load()
	if p == nil {
		return
	}
	traceID, err := trace.TraceIDFromHex(s.TraceID)
	if err != nil {
		return
	}
	spanID, err := trace.SpanIDFromHex(s.SpanID)
	if err != nil {
		return
	}
	// Every gateway span is exported: it is the record of a governed action,
	// whatever the caller's sampling flag says.
	stub := tracetest.SpanStub{
		Name:                 s.Name,
		SpanContext:          trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled}),
		SpanKind:             spanKind(s.Kind),
		StartTime:            s.Start,
		EndTime:              s.End,
		Attributes:           attributes(s.Attrs),
		Resource:             p.resourceFor(s.Service),
		InstrumentationScope: instrumentation.Scope{Name: scopeName},
	}
	if parent, err := trace.SpanIDFromHex(s.ParentSpanID); err == nil {
		stub.Parent = trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: parent, TraceFlags: trace.FlagsSampled})
	}
	if stub.EndTime.Before(stub.StartTime) {
		stub.EndTime = stub.StartTime
	}
	switch s.Status {
	case StatusOK:
		stub.Status = sdktrace.Status{Code: codes.Ok}
	case StatusError:
		stub.Status = sdktrace.Status{Code: codes.Error}
	}
	p.processor.OnEnd(stub.Snapshot())
}

func spanKind(kind string) trace.SpanKind {
	switch kind {
	case KindServer:
		return trace.SpanKindServer
	case KindClient:
		return trace.SpanKindClient
	}
	return trace.SpanKindInternal
}

// attributes converts attrs in key order, leaving out empty strings and nils.
func attributes(attrs map[string]any) []attribute.KeyValue {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]attribute.KeyValue, 0, len(keys))
	for _, k := range keys {
		switch v := attrs[k].(type) {
		case nil:
		case string:
			if v != "" {
				out = append(out, attribute.String(k, v))
			}
		case bool:
			out = append(out, attribute.Bool(k, v))
		case int:
			out = append(out, attribute.Int(k, v))
		case int64:
			out = append(out, attribute.Int64(k, v))
		case float64:
			out = append(out, attribute.Float64(k, v))
		case []string:
			if len(v) > 0 {
				out = append(out, attribute.StringSlice(k, v))
			}
		default:
			out = append(out, attribute.String(k, fmt.Sprint(v)))
		}
	}
	return out
}
