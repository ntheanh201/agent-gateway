package aigw

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testMaster = "sk-master-secret"
	testSecret = "sk-abcd1234efgh5678"
	testHash   = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
)

type seen struct {
	method, path, query string
	body                map[string]any
}

// stub serves fixed answers per "METHOD /path" and records requests.
type stub struct {
	mu       sync.Mutex
	answers  map[string]answer
	requests []seen
}

type answer struct {
	status int
	body   string
}

func newStub(t *testing.T, answers map[string]answer) (*stub, Provider) {
	t.Helper()
	s := &stub{answers: answers}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testMaster {
			t.Errorf("%s %s: missing master key", r.Method, r.URL.Path)
		}
		req := seen{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			if err := json.Unmarshal(b, &req.body); err != nil {
				t.Errorf("bad request body: %v", err)
			}
		}
		s.mu.Lock()
		s.requests = append(s.requests, req)
		a, ok := s.answers[r.Method+" "+r.URL.Path]
		s.mu.Unlock()
		if !ok {
			a = answer{404, `{"detail":"Not Found"}`}
		}
		w.WriteHeader(a.status)
		_, _ = io.WriteString(w, a.body)
	}))
	t.Cleanup(srv.Close)
	p, err := New("litellm", srv.URL+"/", testMaster, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

func (s *stub) last(t *testing.T) seen {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		t.Fatal("no request")
	}
	return s.requests[len(s.requests)-1]
}

func TestNew(t *testing.T) {
	for _, c := range []struct {
		provider, url, key string
		ok                 bool
	}{
		{"", "http://x", "k", true},
		{"litellm", "https://x/base/", "k", true},
		{"envoy", "http://x", "k", false},
		{"litellm", "x:80", "k", false},
		{"litellm", "http://u:p@x", "k", false},
		{"litellm", "http://x", "", false},
	} {
		_, err := New(c.provider, c.url, c.key, nil)
		if (err == nil) != c.ok {
			t.Errorf("New(%q,%q,%q) error = %v", c.provider, c.url, c.key, err)
		}
	}
}

func TestCreateKey(t *testing.T) {
	s, p := newStub(t, map[string]answer{
		"POST /key/generate": {200, `{"key":"` + testSecret + `","token_id":"` + testHash + `","token":"` + testHash + `"}`},
	})
	budget, rpm := 5.5, 10
	got, err := p.CreateKey(context.Background(), KeySpec{
		Alias: "agent:a", Models: []string{"m1"}, MaxBudgetUSD: &budget, BudgetDuration: "30d", RPM: &rpm,
		Metadata: map[string]string{"agent_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Secret != testSecret || got.ExternalID != testHash || got.Prefix != "sk-abcd…" {
		t.Fatalf("issued = %+v", got)
	}
	b := s.last(t).body
	if b["key_alias"] != "agent:a" || b["max_budget"] != 5.5 || b["rpm_limit"] != float64(10) || b["budget_duration"] != "30d" {
		t.Fatalf("body = %v", b)
	}
	if v, ok := b["tpm_limit"]; !ok || v != nil {
		t.Fatalf("tpm_limit must be sent as null: %v", b)
	}
	if _, ok := b["team_id"]; ok {
		t.Fatalf("empty team must be omitted: %v", b)
	}
	if _, err := p.CreateKey(context.Background(), KeySpec{Alias: "x"}); err == nil {
		t.Fatal("a key without models must be refused")
	}
}

func TestCreateKeyDerivesID(t *testing.T) {
	_, p := newStub(t, map[string]answer{"POST /key/generate": {200, `{"key":"` + testSecret + `"}`}})
	got, err := p.CreateKey(context.Background(), KeySpec{Models: []string{"m"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ExternalID) != 64 || strings.Contains(got.ExternalID, "sk-") {
		t.Fatalf("external id = %q", got.ExternalID)
	}
}

func TestUpdateWithoutModelsFailsClosed(t *testing.T) {
	s, p := newStub(t, map[string]answer{"POST /key/update": {200, `{}`}})
	if err := p.UpdateKey(context.Background(), testHash, KeySpec{}); err != nil {
		t.Fatal(err)
	}
	b := s.last(t).body
	if m, _ := b["models"].([]any); len(m) != 1 || m[0] != noModels || b["key"] != testHash {
		t.Fatalf("body = %v", b)
	}
}

func TestBlockUnblockDelete(t *testing.T) {
	s, p := newStub(t, map[string]answer{
		"POST /key/block":   {200, `{}`},
		"POST /key/unblock": {200, `{}`},
		"POST /key/delete":  {200, `{"deleted_keys":["x"]}`},
	})
	ctx := context.Background()
	if err := p.SetBlocked(ctx, testHash, true); err != nil || s.last(t).path != "/key/block" || s.last(t).body["key"] != testHash {
		t.Fatalf("block: %v %+v", err, s.last(t))
	}
	if err := p.SetBlocked(ctx, testHash, false); err != nil || s.last(t).path != "/key/unblock" {
		t.Fatalf("unblock: %v", err)
	}
	if err := p.DeleteKey(ctx, testHash); err != nil {
		t.Fatal(err)
	}
	if keys, _ := s.last(t).body["keys"].([]any); len(keys) != 1 || keys[0] != testHash {
		t.Fatalf("delete body = %v", s.last(t).body)
	}
}

func TestMissingKey(t *testing.T) {
	notFound := answer{404, `{"error":{"message":"Key not found in database","code":"404"}}`}
	_, p := newStub(t, map[string]answer{
		"GET /key/info":    notFound,
		"POST /key/delete": {404, `{"error":{"message":"{'error': 'No keys found'}"}}`},
		"POST /key/update": notFound,
		// An unrecognised failure is settled by /key/info.
		"POST /key/block": {500, `{"error":"boom"}`},
	})
	ctx := context.Background()
	st, err := p.KeyState(ctx, testHash)
	if err != nil || st.Exists || st.ExternalID != testHash {
		t.Fatalf("state = %+v, %v", st, err)
	}
	for name, err := range map[string]error{
		"delete": p.DeleteKey(ctx, testHash),
		"update": p.UpdateKey(ctx, testHash, KeySpec{Models: []string{"m"}}),
		"block":  p.SetBlocked(ctx, testHash, true),
		"empty":  p.DeleteKey(ctx, ""),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", name, err)
		}
	}
}

func TestPlain404IsNotAMissingKey(t *testing.T) {
	_, p := newStub(t, nil)
	if _, err := p.KeyState(context.Background(), testHash); err == nil {
		t.Fatal("a wrong base URL must not look like a deleted key")
	}
	if err := p.DeleteKey(context.Background(), testHash); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("delete = %v", err)
	}
}

func TestErrorsAreRedactedAndBounded(t *testing.T) {
	_, p := newStub(t, map[string]answer{
		"GET /v1/models": {401, `bad key ` + testMaster + ` and ` + testSecret + strings.Repeat(" x", 2000)},
	})
	_, err := p.Models(context.Background())
	if err == nil {
		t.Fatal("want error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "HTTP 401") || strings.Contains(msg, testMaster) || strings.Contains(msg, testSecret) || len(msg) > 450 {
		t.Fatalf("error = %q", msg)
	}
	if err := p.SetBlocked(context.Background(), testSecret, true); err == nil || strings.Contains(err.Error(), testSecret) {
		t.Fatalf("a secret as id must be refused without echo: %v", err)
	}
}

func TestOversizedResponse(t *testing.T) {
	_, p := newStub(t, map[string]answer{"GET /v1/models": {200, `{"data":[]}` + strings.Repeat(" ", maxBody)}})
	if _, err := p.Models(context.Background()); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("error = %v", err)
	}
}

func TestKeyState(t *testing.T) {
	s, p := newStub(t, map[string]answer{
		"GET /key/info": {200, `{"key":"` + testHash + `","info":{"spend":0.25,"max_budget":2,"budget_reset_at":"2026-01-31T00:00:00+00:00",
			"models":["m1"],"rpm_limit":5,"tpm_limit":null,"blocked":null}}`},
	})
	st, err := p.KeyState(context.Background(), testHash)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Exists || st.Blocked || st.SpendUSD != 0.25 || *st.MaxBudgetUSD != 2 || *st.RPM != 5 || st.TPM != nil ||
		len(st.Models) != 1 || st.BudgetResetAt == nil || st.BudgetResetAt.Day() != 31 {
		t.Fatalf("state = %+v", st)
	}
	if q := s.last(t).query; q != "key="+testHash {
		t.Fatalf("query = %q", q)
	}
}

func TestCalls(t *testing.T) {
	since := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	row := func(id string, at time.Time, status string) map[string]any {
		return map[string]any{
			"request_id": id, "model": "openai/mock", "model_group": "mock-small", "status": status, "spend": 0.001,
			"prompt_tokens": 10, "completion_tokens": 20, "metadata": map[string]any{},
			"startTime": at.Format(time.RFC3339Nano), "endTime": at.Add(1500 * time.Millisecond).Format(time.RFC3339Nano),
		}
	}
	rows, _ := json.Marshal([]any{
		row("b", since.Add(time.Minute), "failure"),
		row("a", since, "success"),
		row("late", since.Add(-time.Minute), ""),
		row("old", since.Add(-time.Hour), "success"),
	})
	s, p := newStub(t, map[string]answer{"GET /spend/logs/v2": {200, `{"total":4,"total_pages":1,"data":` + string(rows) + `}`}})
	calls, err := p.Calls(context.Background(), testHash, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || calls[0].RequestID != "late" || calls[1].RequestID != "a" || calls[2].RequestID != "b" {
		t.Fatalf("calls = %+v", calls)
	}
	c := calls[2]
	if c.Model != "mock-small" || c.Status != "failure" || c.PromptTokens != 10 || c.CompletionTokens != 20 || c.DurationMS != 1500 || c.SpendUSD != 0.001 {
		t.Fatalf("call = %+v", c)
	}
	q := s.last(t).query
	start := url.Values{"start_date": {since.Add(-logOverlap).Format(time.DateTime)}}.Encode()
	for _, want := range []string{"api_key=" + testHash, "page=1", "sort_order=asc", start, "end_date="} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q lacks %q", q, want)
		}
	}
}

func TestCallsPaginates(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	s, p := newStub(t, map[string]answer{
		"GET /spend/logs/v2": {200, `{"total_pages":3,"data":[{"request_id":"r","startTime":"` + now + `"}]}`},
	})
	calls, err := p.Calls(context.Background(), testHash, time.Time{})
	if err != nil || len(calls) != 3 || !strings.Contains(s.last(t).query, "page=3") {
		t.Fatalf("calls = %d, %v, last = %s", len(calls), err, s.last(t).query)
	}
}

func TestCallsFallsBackWithoutV2(t *testing.T) {
	now := time.Now().UTC().Format("2006-01-02 15:04:05.999999")
	s, p := newStub(t, map[string]answer{
		"GET /spend/logs": {200, `[{"request_id":"r","model":"m","startTime":"` + now + `","metadata":{"status":"failure"}}]`},
	})
	calls, err := p.Calls(context.Background(), testHash, time.Time{})
	if err != nil || len(calls) != 1 || calls[0].Status != "failure" || calls[0].Model != "m" {
		t.Fatalf("calls = %+v, %v", calls, err)
	}
	if q := s.last(t).query; !strings.Contains(q, "summarize=false") {
		t.Fatalf("query = %s", q)
	}
}

func TestDeletedKeyStillAnswersInfo(t *testing.T) {
	_, p := newStub(t, map[string]answer{
		"GET /key/info": {200, `{"info":{"status":"deleted","deleted_at":"2026-01-01T00:00:00+00:00","models":["m"]}}`},
	})
	if st, err := p.KeyState(context.Background(), testHash); err != nil || st.Exists {
		t.Fatalf("state = %+v, %v", st, err)
	}
}

func TestStatus(t *testing.T) {
	_, p := newStub(t, map[string]answer{
		"GET /health/liveliness":        {200, `"I'm alive!"`},
		"GET /health/readiness":         {200, `{"status":"healthy","db":"connected"}`},
		"GET /health/readiness/details": {200, `{"litellm_version":"1.2.3"}`},
		"GET /v1/models":                {200, `{"data":[{"id":"b"},{"id":"a"},{"id":"a"}]}`},
	})
	st := p.Status(context.Background())
	if !st.Reachable || st.Version != "1.2.3" || strings.Join(st.Models, ",") != "a,b" || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}
	down, err := New("litellm", "http://127.0.0.1:1", testMaster, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st := down.Status(context.Background()); st.Reachable || st.Error == "" || st.Models == nil {
		t.Fatalf("down status = %+v", st)
	}
}

func TestSpendLogTrace(t *testing.T) {
	const trace, span = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	for name, c := range map[string]struct {
		log                 spendLog
		wantTrace, wantSpan string
	}{
		"traceparent":     {spendLog{SessionID: trace}, trace, ""},
		"with span":       {spendLog{SessionID: trace, Metadata: map[string]any{"spend_logs_metadata": map[string]any{"parent_span_id": span}}}, trace, span},
		"string metadata": {spendLog{SessionID: "x", Metadata: `{"spend_logs_metadata":{"trace_id":"` + trace + `","parent_span_id":"nope"}}`}, trace, ""},
		"litellm uuid":    {spendLog{SessionID: "748d2974-9d61-407b-98c6-67d6a2979913", Metadata: map[string]any{"spend_logs_metadata": map[string]any{"parent_span_id": span}}}, "", ""},
		"zero":            {spendLog{SessionID: "00000000000000000000000000000000"}, "", ""},
		"nothing":         {spendLog{}, "", ""},
	} {
		if gotTrace, gotSpan := c.log.trace(); gotTrace != c.wantTrace || gotSpan != c.wantSpan {
			t.Errorf("%s: got %q %q, want %q %q", name, gotTrace, gotSpan, c.wantTrace, c.wantSpan)
		}
	}
}
