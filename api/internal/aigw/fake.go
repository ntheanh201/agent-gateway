package aigw

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"
)

// Fake is an in-memory Provider for tests of other packages. The zero value is
// ready to use and safe for concurrent use. Like LiteLLM it refuses a second
// key with the same alias.
type Fake struct {
	mu sync.Mutex

	// ModelList is what Models returns; nil means {"mock-small", "mock-large"}.
	ModelList []string
	// Err, when set, fails every operation (AIGW down). Set it with SetErr
	// when other goroutines are using the Fake.
	Err error

	keys  map[string]*FakeKey
	calls map[string][]Call
	ops   []string
}

// FakeKey is the stored state of one key.
type FakeKey struct {
	Spec          KeySpec
	Secret        string
	Blocked       bool
	SpendUSD      float64
	BudgetResetAt *time.Time
}

var _ Provider = (*Fake)(nil)

// SetErr makes every following operation fail with err; nil heals the Fake.
func (f *Fake) SetErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Err = err
}

// Key returns a copy of a stored key.
func (f *Fake) Key(externalID string) (FakeKey, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k, ok := f.keys[externalID]
	if !ok {
		return FakeKey{}, false
	}
	c := *k
	c.Spec = cloneSpec(k.Spec)
	return c, true
}

// KeyIDs lists the existing keys, sorted.
func (f *Fake) KeyIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.keys))
	for id := range f.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Ops lists the successful mutations in order: "create <id>", "update <id>",
// "block <id>", "unblock <id>", "delete <id>".
func (f *Fake) Ops() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ops)
}

// AddCall records a call for a key and adds its spend to the key.
func (f *Fake) AddCall(externalID string, c Call) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string][]Call{}
	}
	f.calls[externalID] = append(f.calls[externalID], c)
	if k, ok := f.keys[externalID]; ok {
		k.SpendUSD += c.SpendUSD
	}
}

// Drop removes a key behind the caller's back (drift: deleted in AIGW by hand).
func (f *Fake) Drop(externalID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.keys, externalID)
}

// ForceBlocked changes a key behind the caller's back, without recording an op.
func (f *Fake) ForceBlocked(externalID string, blocked bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if k, ok := f.keys[externalID]; ok {
		k.Blocked = blocked
	}
}

func (f *Fake) Name() string { return "fake" }

func (f *Fake) Status(ctx context.Context) Status {
	st := Status{Provider: f.Name(), BaseURL: "http://aigw.fake", Models: []string{}}
	models, err := f.Models(ctx)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Reachable, st.Version, st.Models = true, "fake", models
	return st
}

// check must be called with the lock held.
func (f *Fake) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return f.Err
}

func (f *Fake) Models(ctx context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return nil, err
	}
	if f.ModelList == nil {
		return []string{"mock-large", "mock-small"}, nil
	}
	return slices.Clone(f.ModelList), nil
}

func (f *Fake) CreateKey(ctx context.Context, spec KeySpec) (IssuedKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return IssuedKey{}, err
	}
	if len(spec.Models) == 0 {
		return IssuedKey{}, errNoModels
	}
	if f.aliasTaken(spec.Alias, "") {
		return IssuedKey{}, errors.New("aigw: key alias already exists")
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return IssuedKey{}, err
	}
	secret := "sk-" + hex.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(secret))
	id := hex.EncodeToString(sum[:])
	if f.keys == nil {
		f.keys = map[string]*FakeKey{}
	}
	f.keys[id] = &FakeKey{Spec: cloneSpec(spec), Secret: secret}
	f.ops = append(f.ops, "create "+id)
	return IssuedKey{Secret: secret, ExternalID: id, Prefix: keyPrefix(secret)}, nil
}

func (f *Fake) aliasTaken(alias, except string) bool {
	if alias == "" {
		return false
	}
	for id, k := range f.keys {
		if id != except && k.Spec.Alias == alias {
			return true
		}
	}
	return false
}

// change applies fn to an existing key and records op.
func (f *Fake) change(ctx context.Context, op, externalID string, fn func(*FakeKey) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return err
	}
	k, ok := f.keys[externalID]
	if !ok {
		return ErrNotFound
	}
	if err := fn(k); err != nil {
		return err
	}
	f.ops = append(f.ops, op+" "+externalID)
	return nil
}

func (f *Fake) UpdateKey(ctx context.Context, externalID string, spec KeySpec) error {
	return f.change(ctx, "update", externalID, func(k *FakeKey) error {
		if f.aliasTaken(spec.Alias, externalID) {
			return errors.New("aigw: key alias already exists")
		}
		k.Spec = cloneSpec(spec)
		return nil
	})
}

func (f *Fake) SetBlocked(ctx context.Context, externalID string, blocked bool) error {
	op := "unblock"
	if blocked {
		op = "block"
	}
	return f.change(ctx, op, externalID, func(k *FakeKey) error {
		k.Blocked = blocked
		return nil
	})
}

func (f *Fake) DeleteKey(ctx context.Context, externalID string) error {
	return f.change(ctx, "delete", externalID, func(*FakeKey) error {
		delete(f.keys, externalID)
		return nil
	})
}

func (f *Fake) KeyState(ctx context.Context, externalID string) (KeyState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return KeyState{}, err
	}
	k, ok := f.keys[externalID]
	if !ok {
		return KeyState{ExternalID: externalID}, nil
	}
	s := cloneSpec(k.Spec)
	return KeyState{
		ExternalID: externalID, Exists: true, Blocked: k.Blocked,
		SpendUSD: k.SpendUSD, MaxBudgetUSD: s.MaxBudgetUSD, BudgetResetAt: k.BudgetResetAt,
		Models: append([]string{}, s.Models...), RPM: s.RPM, TPM: s.TPM,
	}, nil
}

// Calls keeps returning the history of a deleted key, as LiteLLM's logs do.
func (f *Fake) Calls(ctx context.Context, externalID string, since time.Time) ([]Call, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return nil, err
	}
	out := []Call{}
	for _, c := range f.calls[externalID] {
		if !c.StartedAt.Before(since) {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].StartedAt.Before(out[b].StartedAt) })
	return out, nil
}

func cloneSpec(s KeySpec) KeySpec {
	s.Models = slices.Clone(s.Models)
	s.MaxBudgetUSD = clonePtr(s.MaxBudgetUSD)
	s.RPM = clonePtr(s.RPM)
	s.TPM = clonePtr(s.TPM)
	if s.Metadata != nil {
		m := make(map[string]string, len(s.Metadata))
		for k, v := range s.Metadata {
			m[k] = v
		}
		s.Metadata = m
	}
	return s
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
