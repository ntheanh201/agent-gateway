// Package tracectx carries W3C Trace Context (traceparent, version 00) across
// the gateway, so that the A2A calls, tool calls, proposals and LLM calls of
// one piece of work share a trace id.
package tracectx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
)

// Header is the W3C trace context header.
const Header = "traceparent"

// Span is the gateway's own span for one request or step. IDs are lowercase
// hex: 32 characters for a trace, 16 for a span. ParentSpanID is "" at the root.
type Span struct {
	TraceID, SpanID, ParentSpanID string
	Sampled                       bool
}

// Parse reads a version 00 traceparent header. Other versions, malformed values
// and all-zero ids are refused.
func Parse(header string) (traceID, parentSpanID string, sampled, ok bool) {
	parts := strings.Split(strings.TrimSpace(header), "-")
	if len(parts) != 4 || parts[0] != "00" ||
		!validID(parts[1], 32) || !validID(parts[2], 16) || !isHex(parts[3], 2) {
		return "", "", false, false
	}
	flags, _ := hex.DecodeString(parts[3])
	return parts[1], parts[2], flags[0]&1 == 1, true
}

// ValidTraceID reports whether s is a usable trace id.
func ValidTraceID(s string) bool { return validID(s, 32) }

// ValidSpanID reports whether s is a usable span id.
func ValidSpanID(s string) bool { return validID(s, 16) }

func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validID(s string, n int) bool { return isHex(s, n) && strings.Trim(s, "0") != "" }

// New starts a sampled trace.
func New() Span { return Span{TraceID: randomID(16), SpanID: randomID(8), Sampled: true} }

// Child is a new span below s, in the same trace.
func (s Span) Child() Span {
	return Span{TraceID: s.TraceID, SpanID: randomID(8), ParentSpanID: s.SpanID, Sampled: s.Sampled}
}

func randomID(n int) string {
	b := make([]byte, n)
	for {
		_, _ = rand.Read(b) // never fails (Go 1.24+)
		if id := hex.EncodeToString(b); strings.Trim(id, "0") != "" {
			return id
		}
	}
}

// FromRequest continues the incoming trace (its span becomes the parent), or
// starts a new one. The SpanID is always new.
func FromRequest(r *http.Request) Span {
	// Several traceparent headers are invalid.
	if values := r.Header.Values(Header); len(values) == 1 {
		if traceID, parent, sampled, ok := Parse(values[0]); ok {
			return Span{TraceID: traceID, SpanID: randomID(8), ParentSpanID: parent, Sampled: sampled}
		}
	}
	return New()
}

// Traceparent is the header for outbound calls made within this span, or ""
// for the zero Span.
func (s Span) Traceparent() string {
	if s.TraceID == "" || s.SpanID == "" {
		return ""
	}
	flags := "00"
	if s.Sampled {
		flags = "01"
	}
	return "00-" + s.TraceID + "-" + s.SpanID + "-" + flags
}

type ctxKey struct{}

// With stores the span in ctx.
func With(ctx context.Context, s Span) context.Context { return context.WithValue(ctx, ctxKey{}, s) }

// From returns the span of ctx.
func From(ctx context.Context) (Span, bool) {
	s, ok := ctx.Value(ctxKey{}).(Span)
	return s, ok
}

// Middleware gives each request a span, and returns it in the traceparent
// response header.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := FromRequest(r)
		w.Header().Set(Header, s.Traceparent())
		next.ServeHTTP(w, r.WithContext(With(r.Context(), s)))
	})
}
