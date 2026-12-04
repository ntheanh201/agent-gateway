package aigw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

const itTrace, itSpan = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"

// TestLiteLLMIntegration runs against a real LiteLLM with a mock model.
//
//	AIGW_IT_BASE_URL=http://127.0.0.1:8823 AIGW_IT_MASTER_KEY=… go test -run Integration -v ./internal/aigw/
func TestLiteLLMIntegration(t *testing.T) {
	base, master := os.Getenv("AIGW_IT_BASE_URL"), os.Getenv("AIGW_IT_MASTER_KEY")
	if base == "" || master == "" {
		t.Skip("AIGW_IT_BASE_URL / AIGW_IT_MASTER_KEY not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	p, err := New("litellm", base, master, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := p.Status(ctx)
	t.Logf("status: reachable=%v version=%q models=%v error=%q", st.Reachable, st.Version, st.Models, st.Error)
	if !st.Reachable || len(st.Models) == 0 {
		t.Fatal("LiteLLM not usable")
	}
	model := st.Models[0]

	budget, rpm, tpm := 5.0, 100, 100000
	spec := KeySpec{
		Alias:  fmt.Sprintf("agent:aigw-it-%d", time.Now().UnixNano()),
		Models: []string{model}, MaxBudgetUSD: &budget, BudgetDuration: "30d", RPM: &rpm, TPM: &tpm,
		Metadata: map[string]string{"agent_id": "it", "managed_by": "agent-gateway"},
	}
	since := time.Now().Add(-time.Minute)
	key, err := p.CreateKey(ctx, spec)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	deleted := false
	defer func() {
		if !deleted {
			_ = p.DeleteKey(context.Background(), key.ExternalID)
		}
	}()
	t.Logf("created: prefix=%s external_id=%s", key.Prefix, key.ExternalID)

	state := func(label string) KeyState {
		s, err := p.KeyState(ctx, key.ExternalID)
		if err != nil {
			t.Fatalf("%s: key state: %v", label, err)
		}
		b, _ := json.Marshal(s)
		t.Logf("%s: %s", label, b)
		return s
	}
	complete := func() int {
		body, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": "ping"}}})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key.Secret)
		req.Header.Set("Content-Type", "application/json")
		// The recipe agents follow to have their LLM calls join a trace.
		req.Header.Set("traceparent", "00-"+itTrace+"-"+itSpan+"-01")
		req.Header.Set("x-litellm-spend-logs-metadata", `{"parent_span_id":"`+itSpan+`"}`)
		resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
		if err != nil {
			t.Fatalf("completion: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		if resp.StatusCode != http.StatusOK {
			t.Logf("completion: HTTP %d %s", resp.StatusCode, b)
		}
		return resp.StatusCode
	}

	if s := state("new"); !s.Exists || s.Blocked || len(s.Models) != 1 || s.MaxBudgetUSD == nil || s.RPM == nil || s.TPM == nil || s.BudgetResetAt == nil {
		t.Fatalf("unexpected new state: %+v", s)
	}
	if code := complete(); code != http.StatusOK {
		t.Fatalf("completion = %d", code)
	}

	if err := p.SetBlocked(ctx, key.ExternalID, true); err != nil {
		t.Fatalf("block: %v", err)
	}
	if !state("blocked").Blocked {
		t.Fatal("not blocked")
	}
	if code := complete(); code == http.StatusOK {
		t.Fatal("completion succeeded on a blocked key")
	}
	if err := p.SetBlocked(ctx, key.ExternalID, true); err != nil {
		t.Fatalf("block twice: %v", err)
	}
	if err := p.UpdateKey(ctx, key.ExternalID, spec); err != nil {
		t.Fatalf("update while blocked: %v", err)
	}
	if !state("updated while blocked").Blocked {
		t.Fatal("update unblocked the key")
	}
	if _, err := p.CreateKey(ctx, spec); err == nil {
		t.Fatal("a second key with the same alias was accepted")
	} else {
		t.Logf("duplicate alias: %v", err)
	}
	if err := p.SetBlocked(ctx, key.ExternalID, false); err != nil {
		t.Fatalf("unblock: %v", err)
	}
	if code := complete(); code != http.StatusOK {
		t.Fatalf("completion after unblock = %d", code)
	}

	// Same alias on update; null removes limits; no models means none.
	spec.MaxBudgetUSD, spec.RPM, spec.TPM = nil, nil, nil
	if err := p.UpdateKey(ctx, key.ExternalID, spec); err != nil {
		t.Fatalf("update: %v", err)
	}
	if s := state("limits removed"); s.MaxBudgetUSD != nil || s.RPM != nil || s.TPM != nil || s.Blocked {
		t.Fatalf("limits not removed: %+v", s)
	}
	spec.Models = nil
	if err := p.UpdateKey(ctx, key.ExternalID, spec); err != nil {
		t.Fatalf("update without models: %v", err)
	}
	if s := state("no models"); len(s.Models) != 0 {
		t.Fatalf("models = %v", s.Models)
	}
	if code := complete(); code == http.StatusOK {
		t.Fatal("completion succeeded on a key without models")
	}

	var calls []Call
	for deadline := time.Now().Add(150 * time.Second); ; time.Sleep(5 * time.Second) {
		if calls, err = p.Calls(ctx, key.ExternalID, since); err != nil {
			t.Fatalf("calls: %v", err)
		}
		ok := 0
		for _, c := range calls {
			if c.Status == "success" {
				ok++
			}
		}
		if ok >= 2 || time.Now().After(deadline) {
			break
		}
	}
	for _, c := range calls {
		b, _ := json.Marshal(c)
		t.Logf("call: %s", b)
	}
	if len(calls) < 2 {
		t.Fatalf("calls = %d, want at least the 2 successful ones", len(calls))
	}
	for _, c := range calls {
		if c.Status == "success" && (c.TraceID != itTrace || c.ParentSpanID != itSpan) {
			t.Errorf("call %s: trace %q parent %q", c.RequestID, c.TraceID, c.ParentSpanID)
		}
	}
	state("after calls")

	if err := p.DeleteKey(ctx, key.ExternalID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	deleted = true
	if s := state("deleted"); s.Exists {
		t.Fatal("still exists")
	}
	for name, err := range map[string]error{
		"delete":  p.DeleteKey(ctx, key.ExternalID),
		"block":   p.SetBlocked(ctx, key.ExternalID, true),
		"unblock": p.SetBlocked(ctx, key.ExternalID, false),
		"update":  p.UpdateKey(ctx, key.ExternalID, spec),
	} {
		t.Logf("%s on deleted key: %v", name, err)
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: want ErrNotFound", name)
		}
	}
	after, err := p.Calls(ctx, key.ExternalID, since)
	t.Logf("calls after delete: %d, error: %v", len(after), err)
	spec.Models = []string{model}
	again, err := p.CreateKey(ctx, spec)
	if err != nil {
		t.Fatalf("reuse alias after delete: %v", err)
	}
	if err := p.DeleteKey(ctx, again.ExternalID); err != nil {
		t.Fatalf("delete second key: %v", err)
	}
}
