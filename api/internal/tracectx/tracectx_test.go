package tracectx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	tid = "4bf92f3577b34da6a3ce929d0e0e4736"
	sid = "00f067aa0ba902b7"
)

func TestParse(t *testing.T) {
	trace, parent, sampled, ok := Parse("00-" + tid + "-" + sid + "-01")
	if !ok || trace != tid || parent != sid || !sampled {
		t.Fatalf("valid header: %q %q %v %v", trace, parent, sampled, ok)
	}
	if _, _, sampled, ok := Parse("00-" + tid + "-" + sid + "-00"); !ok || sampled {
		t.Fatal("unsampled header")
	}
	for name, h := range map[string]string{
		"empty":       "",
		"version ff":  "ff-" + tid + "-" + sid + "-01",
		"version 01":  "01-" + tid + "-" + sid + "-01",
		"zero trace":  "00-" + strings.Repeat("0", 32) + "-" + sid + "-01",
		"zero span":   "00-" + tid + "-" + strings.Repeat("0", 16) + "-01",
		"uppercase":   "00-" + strings.ToUpper(tid) + "-" + sid + "-01",
		"short trace": "00-" + tid[1:] + "-" + sid + "-01",
		"not hex":     "00-" + tid[1:] + "g-" + sid + "-01",
		"bad flags":   "00-" + tid + "-" + sid + "-zz",
		"extra field": "00-" + tid + "-" + sid + "-01-x",
		"no flags":    "00-" + tid + "-" + sid,
	} {
		if _, _, _, ok := Parse(h); ok {
			t.Errorf("%s: accepted %q", name, h)
		}
	}
}

func TestFromRequest(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set("traceparent", "00-"+tid+"-"+sid+"-00")
	s := FromRequest(r)
	if s.TraceID != tid || s.ParentSpanID != sid || s.SpanID == sid || len(s.SpanID) != 16 || s.Sampled {
		t.Fatalf("continued trace: %+v", s)
	}
	if want := "00-" + tid + "-" + s.SpanID + "-00"; s.Traceparent() != want {
		t.Fatalf("traceparent = %q, want %q", s.Traceparent(), want)
	}
	c := s.Child()
	if c.TraceID != tid || c.ParentSpanID != s.SpanID || c.SpanID == s.SpanID {
		t.Fatalf("child: %+v", c)
	}

	for _, h := range []string{"", "garbage", "ff-" + tid + "-" + sid + "-01", "00-" + strings.Repeat("0", 32) + "-" + sid + "-01"} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set("traceparent", h)
		s := FromRequest(r)
		if !ValidTraceID(s.TraceID) || s.TraceID == tid || s.ParentSpanID != "" || !s.Sampled {
			t.Fatalf("%q: expected a new trace, got %+v", h, s)
		}
		if _, _, _, ok := Parse(s.Traceparent()); !ok {
			t.Fatalf("%q: own traceparent does not parse: %q", h, s.Traceparent())
		}
	}
	if (Span{}).Traceparent() != "" {
		t.Fatal("zero span has a traceparent")
	}
}

func TestMiddleware(t *testing.T) {
	var got Span
	h := Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got, _ = From(r.Context()) }))
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set("traceparent", "00-"+tid+"-"+sid+"-01")
	h.ServeHTTP(w, r)
	if got.TraceID != tid || w.Header().Get("traceparent") != got.Traceparent() {
		t.Fatalf("span %+v, header %q", got, w.Header().Get("traceparent"))
	}
}
