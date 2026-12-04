package aigw

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestFakeLifecycle(t *testing.T) {
	ctx := context.Background()
	f := &Fake{}
	spec := KeySpec{Alias: "agent:a", Models: []string{"mock-small"}, Metadata: map[string]string{"agent_id": "1"}}
	k, err := f.CreateKey(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateKey(ctx, spec); err == nil {
		t.Fatal("duplicate alias must fail")
	}
	spec.Models[0] = "changed"
	if st, _ := f.KeyState(ctx, k.ExternalID); !st.Exists || st.Models[0] != "mock-small" {
		t.Fatalf("state = %+v", st)
	}
	if err := f.SetBlocked(ctx, k.ExternalID, true); err != nil {
		t.Fatal(err)
	}
	if st, _ := f.KeyState(ctx, k.ExternalID); !st.Blocked {
		t.Fatal("not blocked")
	}
	now := time.Now()
	f.AddCall(k.ExternalID, Call{RequestID: "r1", SpendUSD: 0.5, StartedAt: now})
	if calls, _ := f.Calls(ctx, k.ExternalID, now); len(calls) != 1 {
		t.Fatalf("calls = %v", calls)
	}
	if err := f.DeleteKey(ctx, k.ExternalID); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteKey(ctx, k.ExternalID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete again = %v", err)
	}
	if st, err := f.KeyState(ctx, k.ExternalID); err != nil || st.Exists {
		t.Fatalf("state = %+v %v", st, err)
	}
	if ops := f.Ops(); len(ops) != 3 {
		t.Fatalf("ops = %v", ops)
	}
	boom := errors.New("down")
	f.SetErr(boom)
	if _, err := f.Models(ctx); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if st := f.Status(ctx); st.Reachable {
		t.Fatal("reachable while down")
	}
}
