// Package otlp receives the spans agents write about their own work
// (OTLP/HTTP, POST /v1/traces, protobuf or JSON). Only an active agent's agt_
// key authenticates. Spans are stored in agent_spans and shown next to the
// gateway's own spans of the same trace.
package otlp

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/otelx"
)

// Path is the OTLP/HTTP traces path.
const Path = "/v1/traces"

// Limits.
const (
	maxBodyBytes    = 1 << 20 // as sent
	maxDecodedBytes = 4 << 20 // after gzip
	maxSpans        = 1000    // per request
	// Per agent and minute.
	requestsPerMinute = 120
	spansPerMinute    = 6000
)

const (
	typeProtobuf = "application/x-protobuf"
	typeJSON     = "application/json"
)

// Handler serves the OTLP receiver.
type Handler struct {
	DB  *database.DB
	Log *slog.Logger

	limits limiter
}

// Register mounts the route.
func (h *Handler) Register(r chi.Router) {
	r.Post(Path, h.traces)
}

// fail answers with the {code, message} shape of an OTLP/HTTP error. code is the
// gRPC status code.
func fail(w http.ResponseWriter, status, code int, message string) {
	httpx.JSON(w, status, map[string]any{"code": code, "message": message})
}

func tooMany(w http.ResponseWriter, message string, wait int) {
	w.Header().Set("Retry-After", strconv.Itoa(wait))
	fail(w, http.StatusTooManyRequests, 8, message)
}

func (h *Handler) internal(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	// 503 makes exporters retry.
	fail(w, http.StatusServiceUnavailable, 14, message)
}

// authenticate returns the active agent of the request's agt_ key. The kill
// switch does not apply: it stops what agents do, not what they report.
func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request) (*agents.Agent, bool) {
	deny := func(message string) (*agents.Agent, bool) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		fail(w, http.StatusUnauthorized, 16, message)
		return nil, false
	}
	scheme, token, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(scheme, "Bearer") || !agents.IsKey(token) {
		return deny("an agent key is required: Authorization: Bearer agt_…")
	}
	key, err := agents.AuthenticateKey(r.Context(), h.DB, token)
	var denial *agents.Denial
	switch {
	case errors.As(err, &denial) && denial.Status == http.StatusForbidden:
		fail(w, http.StatusForbidden, 7, denial.Message)
		return nil, false
	case errors.As(err, &denial):
		return deny(denial.Message)
	case err != nil:
		h.internal(w, "failed to authenticate the agent", err)
		return nil, false
	case key.Agent.Status != agents.StatusActive:
		fail(w, http.StatusForbidden, 7, "agent is "+key.Agent.Status)
		return nil, false
	}
	return key.Agent, true
}

var errTooLarge = errors.New("the request body is too large")

func readBody(r *http.Request) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBodyBytes {
		return nil, errTooLarge
	}
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))) {
	case "", "identity":
		return raw, nil
	case "gzip":
		z, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		out, err := io.ReadAll(io.LimitReader(z, maxDecodedBytes+1))
		if err != nil {
			return nil, err
		}
		if len(out) > maxDecodedBytes {
			return nil, errTooLarge
		}
		return out, nil
	}
	return nil, errors.New("unsupported Content-Encoding")
}

func (h *Handler) traces(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	agent, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	if ok, wait := h.limits.admit(agent.ID, 1, 0); !ok {
		tooMany(w, "too many trace export requests", wait)
		return
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != typeProtobuf && contentType != typeJSON {
		fail(w, http.StatusUnsupportedMediaType, 3, "Content-Type must be "+typeProtobuf+" or "+typeJSON)
		return
	}
	body, err := readBody(r)
	switch {
	case errors.Is(err, errTooLarge):
		fail(w, http.StatusRequestEntityTooLarge, 8, err.Error()+": at most 1 MiB, 4 MiB uncompressed")
		return
	case err != nil:
		fail(w, http.StatusBadRequest, 3, "the request body could not be read")
		return
	}
	request, err := decode(contentType, body)
	if err != nil {
		fail(w, http.StatusBadRequest, 3, "the body is not an OTLP ExportTraceServiceRequest")
		return
	}
	spans, rejected, reason := convert(request, time.Now())
	if len(spans) > 0 {
		if ok, wait := h.limits.admit(agent.ID, 0, len(spans)); !ok {
			tooMany(w, "too many spans", wait)
			return
		}
		if err := h.store(r.Context(), agent.ID, spans); err != nil {
			h.internal(w, "failed to store the spans", err)
			return
		}
		forward(r.Context(), agent.Name, spans)
	}
	response := &collector.ExportTraceServiceResponse{}
	if rejected > 0 {
		response.PartialSuccess = &collector.ExportTracePartialSuccess{RejectedSpans: int64(rejected), ErrorMessage: reason}
	}
	var out []byte
	if contentType == typeProtobuf {
		out, err = proto.Marshal(response)
	} else {
		out, err = marshalJSON(response)
	}
	if err != nil {
		h.internal(w, "failed to encode the response", err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func (h *Handler) store(ctx context.Context, agentID string, spans []storedSpan) error {
	raw, err := encodeJSON(spans)
	if err != nil {
		return err
	}
	_, err = h.DB.Exec(ctx, `
		INSERT INTO agent_spans (agent_id, trace_id, span_id, parent_span_id, name, kind, service_name, scope_name,
		                         status, status_message, started_at, ended_at, attributes, findings)
		SELECT $1, s.trace_id, s.span_id, NULLIF(s.parent_span_id, ''), s.name, s.kind, NULLIF(s.service_name, ''),
		       NULLIF(s.scope_name, ''), s.status, NULLIF(s.status_message, ''), s.started_at, s.ended_at,
		       s.attributes, s.findings
		  FROM jsonb_to_recordset($2::jsonb) AS s(trace_id text, span_id text, parent_span_id text, name text, kind text,
		       service_name text, scope_name text, status text, status_message text, started_at timestamptz,
		       ended_at timestamptz, attributes jsonb, findings jsonb)
		ON CONFLICT (agent_id, trace_id, span_id) DO NOTHING`, agentID, string(raw))
	return err
}

// limiter is an in-memory fixed minute of requests and spans per agent.
type limiter struct {
	mu   sync.Mutex
	used map[string]*usage
}

type usage struct {
	since           time.Time
	requests, spans int
}

// admit charges the agent, or returns the seconds to wait.
func (l *limiter) admit(agentID string, requests, spans int) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.used == nil {
		l.used = map[string]*usage{}
	}
	now := time.Now()
	u := l.used[agentID]
	if u == nil || now.Sub(u.since) >= time.Minute {
		u = &usage{since: now}
		l.used[agentID] = u
	}
	if u.requests+requests > requestsPerMinute || u.spans+spans > spansPerMinute {
		return false, max(1, int((time.Minute-now.Sub(u.since)+time.Second-1)/time.Second))
	}
	u.requests += requests
	u.spans += spans
	return true, 0
}

// forward re-exports the stored (validated, redacted) spans to the gateway's
// OTLP collector under the agent's registered name, so a collector such as
// Jaeger shows the agent's own spans between the gateway's. The name comes from
// the registry, never from the reported service.name.
func forward(ctx context.Context, agentName string, spans []storedSpan) {
	if !otelx.Enabled() {
		return
	}
	for _, s := range spans {
		start, err1 := time.Parse(time.RFC3339Nano, s.StartedAt)
		end, err2 := time.Parse(time.RFC3339Nano, s.EndedAt)
		if err1 != nil || err2 != nil {
			continue
		}
		attrs := map[string]any{}
		if len(s.Attributes) > 0 {
			_ = json.Unmarshal(s.Attributes, &attrs)
		}
		attrs["agent_gateway.forwarded"] = true
		if s.ServiceName != "" {
			attrs["agent_gateway.reported_service"] = s.ServiceName
		}
		otelx.Emit(ctx, otelx.Span{
			TraceID: s.TraceID, SpanID: s.SpanID, ParentSpanID: s.ParentSpanID,
			Name: s.Name, Kind: s.Kind, Start: start, End: end, Status: s.Status,
			Attrs: attrs, Service: agentName,
		})
	}
}
