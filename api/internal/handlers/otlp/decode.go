package otlp

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"mcp-relay/api/internal/guard"
	"mcp-relay/api/internal/tracectx"
)

// What is kept of one span.
const (
	maxName       = 256
	maxText       = 2048
	maxAttributes = 64
	maxDepth      = 3
	maxItems      = 32
)

// Accepted start times, relative to now: what is older or in the future is a
// broken clock.
const (
	maxAge  = 7 * 24 * time.Hour
	maxSkew = time.Hour
)

func decode(contentType string, body []byte) (*collector.ExportTraceServiceRequest, error) {
	request := &collector.ExportTraceServiceRequest{}
	if contentType == typeProtobuf {
		return request, proto.Unmarshal(body, request)
	}
	body, err := base64IDs(body)
	if err != nil {
		return nil, err
	}
	return request, protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(body, request)
}

// base64IDs rewrites OTLP/JSON, where trace and span ids are hex, into the
// protobuf JSON mapping, where bytes are base64. Links are not kept.
func base64IDs(body []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var root map[string]any
	if err := d.Decode(&root); err != nil {
		return nil, err
	}
	each := func(object map[string]any, names []string, visit func(map[string]any)) {
		for _, name := range names {
			list, _ := object[name].([]any)
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					visit(m)
				}
			}
		}
	}
	each(root, []string{"resourceSpans", "resource_spans"}, func(rs map[string]any) {
		each(rs, []string{"scopeSpans", "scope_spans"}, func(ss map[string]any) {
			each(ss, []string{"spans"}, func(span map[string]any) {
				delete(span, "links")
				for _, name := range []string{"traceId", "trace_id", "spanId", "span_id", "parentSpanId", "parent_span_id"} {
					v, ok := span[name]
					if !ok {
						continue
					}
					s, _ := v.(string)
					id, err := hex.DecodeString(s)
					if err != nil {
						// Rejects the span, not the batch. A bad parent id must not
						// turn the span into a root silently, so it becomes invalid too.
						id = []byte{0xff}
					}
					span[name] = base64.StdEncoding.EncodeToString(id)
				}
			})
		})
	})
	return json.Marshal(root)
}

func marshalJSON(m proto.Message) ([]byte, error) { return protojson.Marshal(m) }

func encodeJSON(v any) ([]byte, error) { return json.Marshal(v) }

// storedSpan is a row of agent_spans.
type storedSpan struct {
	TraceID       string          `json:"trace_id"`
	SpanID        string          `json:"span_id"`
	ParentSpanID  string          `json:"parent_span_id"`
	Name          string          `json:"name"`
	Kind          string          `json:"kind"`
	ServiceName   string          `json:"service_name"`
	ScopeName     string          `json:"scope_name"`
	Status        string          `json:"status"`
	StatusMessage string          `json:"status_message"`
	StartedAt     string          `json:"started_at"`
	EndedAt       string          `json:"ended_at"`
	Attributes    json.RawMessage `json:"attributes"`
	Findings      json.RawMessage `json:"findings"`
}

var kinds = map[trace.Span_SpanKind]string{
	trace.Span_SPAN_KIND_SERVER:   "server",
	trace.Span_SPAN_KIND_CLIENT:   "client",
	trace.Span_SPAN_KIND_PRODUCER: "producer",
	trace.Span_SPAN_KIND_CONSUMER: "consumer",
}

// convert validates the spans of a request and redacts their text. rejected
// counts the spans left out, for reason.
func convert(request *collector.ExportTraceServiceRequest, now time.Time) (out []storedSpan, rejected int, reason string) {
	reject := func(why string) {
		rejected++
		reason = why
	}
	for _, rs := range request.GetResourceSpans() {
		service := ""
		for _, kv := range rs.GetResource().GetAttributes() {
			if kv.GetKey() == "service.name" {
				service = clip(kv.GetValue().GetStringValue(), maxName)
			}
		}
		for _, ss := range rs.GetScopeSpans() {
			for _, s := range ss.GetSpans() {
				traceID, spanID := hex.EncodeToString(s.GetTraceId()), hex.EncodeToString(s.GetSpanId())
				parent := hex.EncodeToString(s.GetParentSpanId())
				start, end := time.Unix(0, int64(s.GetStartTimeUnixNano())), time.Unix(0, int64(s.GetEndTimeUnixNano()))
				switch {
				case len(out) >= maxSpans:
					reject("more than 1000 spans in one request")
					continue
				case !tracectx.ValidTraceID(traceID) || !tracectx.ValidSpanID(spanID) ||
					(len(s.GetParentSpanId()) > 0 && strings.Trim(parent, "0") != "" && !tracectx.ValidSpanID(parent)):
					reject("invalid trace id or span id")
					continue
				case s.GetName() == "":
					reject("a span has no name")
					continue
				case s.GetStartTimeUnixNano() == 0 || start.Before(now.Add(-maxAge)) || start.After(now.Add(maxSkew)):
					reject("a span starts more than 7 days ago or in the future")
					continue
				}
				if !tracectx.ValidSpanID(parent) {
					parent = ""
				}
				if end.Before(start) || end.After(start.Add(maxAge)) {
					end = start
				}
				status := "unset"
				switch s.GetStatus().GetCode() {
				case trace.Status_STATUS_CODE_OK:
					status = "ok"
				case trace.Status_STATUS_CODE_ERROR:
					status = "error"
				}
				kind := kinds[s.GetKind()]
				if kind == "" {
					kind = "internal"
				}
				text, findings := redact(map[string]any{
					"name":           clip(s.GetName(), maxName),
					"status_message": clip(s.GetStatus().GetMessage(), maxText),
					"attributes":     attributes(s.GetAttributes(), 0),
				})
				attrs, err := json.Marshal(text["attributes"])
				if err != nil {
					reject("a span has attributes that cannot be stored")
					continue
				}
				name, _ := text["name"].(string)
				message, _ := text["status_message"].(string)
				out = append(out, storedSpan{
					TraceID: traceID, SpanID: spanID, ParentSpanID: parent, Name: name, Kind: kind,
					ServiceName: service, ScopeName: clip(ss.GetScope().GetName(), maxName),
					Status: status, StatusMessage: message,
					StartedAt: start.UTC().Format(time.RFC3339Nano), EndedAt: end.UTC().Format(time.RFC3339Nano),
					Attributes: attrs, Findings: findings,
				})
			}
		}
	}
	return out, rejected, reason
}

// redact runs the text of a span through the result guardrails. When that
// fails, nothing of the text is kept.
func redact(text map[string]any) (map[string]any, json.RawMessage) {
	withheld := map[string]any{"name": "[unavailable]", "attributes": map[string]any{}}
	raw, err := json.Marshal(map[string]any{"structuredContent": text})
	if err != nil {
		return withheld, json.RawMessage(`[]`)
	}
	redacted, found := guard.InspectResult(raw)
	if found == nil {
		found = []guard.Finding{}
	}
	findings, err := json.Marshal(found)
	if err != nil {
		findings = []byte(`[]`)
	}
	var result struct {
		StructuredContent map[string]any `json:"structuredContent"`
	}
	d := json.NewDecoder(bytes.NewReader(redacted))
	d.UseNumber()
	if d.Decode(&result) != nil || result.StructuredContent == nil {
		return withheld, findings
	}
	return result.StructuredContent, findings
}

func attributes(list []*common.KeyValue, depth int) map[string]any {
	out := map[string]any{}
	for _, kv := range list {
		if len(out) >= maxAttributes {
			break
		}
		if key := clip(kv.GetKey(), maxName); key != "" {
			out[key] = value(kv.GetValue(), depth)
		}
	}
	return out
}

func value(v *common.AnyValue, depth int) any {
	switch x := v.GetValue().(type) {
	case *common.AnyValue_StringValue:
		return clip(x.StringValue, maxText)
	case *common.AnyValue_BoolValue:
		return x.BoolValue
	case *common.AnyValue_IntValue:
		return x.IntValue
	case *common.AnyValue_DoubleValue:
		// JSON has no NaN or infinity.
		if x.DoubleValue != x.DoubleValue || x.DoubleValue > 1e308 || x.DoubleValue < -1e308 {
			return nil
		}
		return x.DoubleValue
	case *common.AnyValue_ArrayValue:
		if depth >= maxDepth {
			return nil
		}
		items := []any{}
		for _, item := range x.ArrayValue.GetValues() {
			if len(items) >= maxItems {
				break
			}
			items = append(items, value(item, depth+1))
		}
		return items
	case *common.AnyValue_KvlistValue:
		if depth >= maxDepth {
			return nil
		}
		return attributes(x.KvlistValue.GetValues(), depth+1)
	}
	return nil // bytes are not kept
}

// clip bounds a string to n bytes of valid UTF-8 without NUL, which jsonb refuses.
func clip(s string, n int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
