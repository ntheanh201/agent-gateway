// Package aigwsync keeps the agents' LLM keys in the AI Gateway (AIGW) equal
// to what this database says they should be, and pulls their usage back. The
// reconciler is idempotent: it runs right after each change and periodically,
// so drift on the AIGW side is repaired.
package aigwsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/aigw"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/database"
)

// Key states stored in agent_llm_keys.
const (
	StateActive  = "active"
	StateBlocked = "blocked"
	StateDeleted = "deleted"
	StateError   = "error"
)

const (
	msgKeyMissing = "key missing in AIGW, issue a new key"
	msgDisabled   = "connection disabled"

	// DefaultWait bounds how long an HTTP response waits for AIGW.
	DefaultWait      = 3 * time.Second
	reconcileTimeout = 10 * time.Second
	parallelism      = 8
	// Spend logs are written late; keep re-reading this much of the past, and
	// keep polling a deleted key this long.
	callOverlap = 5 * time.Minute
	lateWindow  = 15 * time.Minute
)

// Syncer reconciles LLM keys, each against the AIGW connection that holds it.
// Without any declared connection there is nothing to do.
type Syncer struct {
	DB       *database.DB
	Audit    *audit.Service
	Log      *slog.Logger
	Secret   string // seals the connections' master keys
	Interval time.Duration
	Wait     time.Duration // 0 = DefaultWait
	// NewProvider builds the adapter of a connection; nil = aigw.New.
	NewProvider func(provider, baseURL, masterKey string) (aigw.Provider, error)

	mu        sync.Mutex
	locks     map[string]chan struct{}
	providers map[string]cachedProvider
	bg        sync.WaitGroup
	cancel    context.CancelFunc
	done      chan struct{}
}

func (s *Syncer) wait() time.Duration {
	if s.Wait > 0 {
		return s.Wait
	}
	return DefaultWait
}

func (s *Syncer) warn(message string, args ...any) {
	if s.Log != nil {
		s.Log.Warn(message, args...)
	}
}

// lock serializes all work on one agent's key within this process.
func (s *Syncer) lock(ctx context.Context, agentID string) (func(), error) {
	s.mu.Lock()
	if s.locks == nil {
		s.locks = map[string]chan struct{}{}
	}
	ch := s.locks[strings.ToLower(agentID)]
	if ch == nil {
		ch = make(chan struct{}, 1)
		s.locks[strings.ToLower(agentID)] = ch
	}
	s.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Syncer) audit(ctx context.Context, event, userID string, details map[string]any) {
	if s.Audit == nil || userID == "" {
		return
	}
	if err := s.Audit.Log(context.WithoutCancel(ctx), event, userID, details); err != nil {
		s.warn("failed to write audit event", "event", event, "error", err)
	}
}

// ---------------------------------------------------------------------------
// Triggers
// ---------------------------------------------------------------------------

// Sync reconciles one agent after a change, waiting a bounded time; the work
// carries on in the background when AIGW is slow.
func (s *Syncer) Sync(agentID string) {
	if s == nil {
		return
	}
	s.bounded(func(ctx context.Context) { s.reconcileLogged(ctx, agentID) })
}

// SyncAll reconciles every key (kill switch and connection changes), waiting a
// bounded time.
func (s *Syncer) SyncAll() {
	if s == nil {
		return
	}
	s.bounded(s.ReconcileAll)
}

func (s *Syncer) bounded(work func(context.Context)) {
	done := make(chan struct{})
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		work(ctx)
	}()
	select {
	case <-done:
	case <-time.After(s.wait()):
		s.warn("AIGW is slow; key sync continues in the background")
	}
}

// Start runs the periodic reconciliation until ctx ends or Stop is called.
func (s *Syncer) Start(ctx context.Context) {
	if s.done != nil {
		return
	}
	interval := s.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.done = make(chan struct{})
	go func(done chan struct{}) {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			s.ReconcileAll(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}(s.done)
}

// Stop ends the periodic loop and waits for work in flight.
func (s *Syncer) Stop() {
	if s.cancel != nil {
		s.cancel()
		<-s.done
		s.cancel, s.done = nil, nil
	}
	s.bg.Wait()
}

// ReconcileAll reconciles every key that may need work.
func (s *Syncer) ReconcileAll(ctx context.Context) {
	ids, err := s.ids(ctx, `
		SELECT agent_id::text FROM agent_llm_keys
		 WHERE state <> 'deleted' OR updated_at > now() - make_interval(secs => $1)`, lateWindow.Seconds())
	if err != nil {
		s.warn("failed to list agent LLM keys", "error", err)
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallelism)
	for _, id := range ids {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			s.reconcileLogged(ctx, id)
		}()
	}
	wg.Wait()
	s.retired(ctx, "")
}

func (s *Syncer) ids(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.DB.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *Syncer) reconcileLogged(ctx context.Context, agentID string) {
	ctx, cancel := context.WithTimeout(ctx, reconcileTimeout)
	defer cancel()
	if err := s.Reconcile(ctx, agentID); err != nil {
		s.warn("AIGW key reconciliation failed", "agent_id", agentID, "error", err)
	}
}

// ---------------------------------------------------------------------------
// Desired state
// ---------------------------------------------------------------------------

type desired struct {
	id, name, ownerID, status string
	enabled, killSwitch       bool
	connectionID              string
	spec                      aigw.KeySpec // TeamID comes from the key's connection
}

func (d *desired) blocked() bool {
	return d.killSwitch || d.status != agents.StatusActive || !d.enabled || len(d.spec.Models) == 0
}

func (s *Syncer) load(ctx context.Context, agentID string) (*desired, error) {
	var (
		d          desired
		email      string
		models     []byte
		rpm, tpm   *int
		budget     *float64
		budgetSpan string
	)
	err := s.DB.QueryRow(ctx, `
		SELECT a.id::text, a.name, a.owner_id::text, u.email, a.status, a.llm_enabled, a.llm_models,
		       a.llm_budget_usd::float8, a.llm_budget_duration, a.llm_rpm, a.llm_tpm,
		       COALESCE(a.llm_connection_id::text, '')
		  FROM agents a JOIN users u ON u.id = a.owner_id
		 WHERE a.id = $1`, agentID).
		Scan(&d.id, &d.name, &d.ownerID, &email, &d.status, &d.enabled, &models, &budget, &budgetSpan, &rpm, &tpm,
			&d.connectionID)
	if database.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.spec = aigw.KeySpec{
		Alias: "agent:" + d.name, Models: []string{}, MaxBudgetUSD: budget, BudgetDuration: budgetSpan,
		RPM: rpm, TPM: tpm,
		Metadata: map[string]string{"agent_id": d.id, "agent_name": d.name, "owner_email": email, "managed_by": "agent-gateway"},
	}
	if err := json.Unmarshal(models, &d.spec.Models); err != nil {
		return nil, err // never widen on bad data
	}
	slices.Sort(d.spec.Models)
	settings, err := agents.LoadSettings(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	d.killSwitch = settings.KillSwitch
	return &d, nil
}

func specHash(spec aigw.KeySpec) string {
	raw, _ := json.Marshal(spec)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sameInt(a, b *int) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func sameBudget(a, b *float64) bool {
	return (a == nil) == (b == nil) && (a == nil || math.Abs(*a-*b) < 1e-6)
}

// matches compares what AIGW reports with the spec.
func matches(state aigw.KeyState, spec aigw.KeySpec) bool {
	models := slices.Clone(state.Models)
	slices.Sort(models)
	return slices.Equal(models, spec.Models) && sameBudget(state.MaxBudgetUSD, spec.MaxBudgetUSD) &&
		sameInt(state.RPM, spec.RPM) && sameInt(state.TPM, spec.TPM)
}

// ---------------------------------------------------------------------------
// Reconcile one agent
// ---------------------------------------------------------------------------

type keyRow struct {
	connectionID                           string
	externalID, prefix, state, appliedSpec string
	lastError                              *string
	appliedBlocked                         bool
	createdAt, updatedAt                   time.Time
}

func (s *Syncer) key(ctx context.Context, agentID string) (*keyRow, error) {
	var k keyRow
	err := s.DB.QueryRow(ctx, `
		SELECT connection_id::text, external_id, key_prefix, state, applied_spec, last_error, applied_blocked, created_at, updated_at
		  FROM agent_llm_keys WHERE agent_id = $1`, agentID).
		Scan(&k.connectionID, &k.externalID, &k.prefix, &k.state, &k.appliedSpec, &k.lastError, &k.appliedBlocked, &k.createdAt, &k.updatedAt)
	if database.IsNoRows(err) {
		return nil, nil
	}
	return &k, err
}

func errorText(err error) string {
	text := []rune(err.Error())
	if len(text) > 500 {
		text = text[:500]
	}
	return strings.ToValidUTF8(string(text), "?")
}

// record stores the outcome of a reconciliation. It still writes when ctx has
// expired, which is exactly when AIGW hangs.
func (s *Syncer) record(ctx context.Context, agentID, state string, lastError *string, k *keyRow) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := s.DB.Exec(ctx, `
		UPDATE agent_llm_keys SET state = $2, last_error = $3, applied_blocked = $4, applied_spec = $5,
		       synced_at = CASE WHEN $2 = 'error' THEN synced_at ELSE now() END,
		       updated_at = CASE WHEN state IS DISTINCT FROM $2 THEN now() ELSE updated_at END
		 WHERE agent_id = $1 AND external_id = $6`, agentID, state, lastError, k.appliedBlocked, k.appliedSpec, k.externalID)
	return err
}

// Reconcile brings one agent's key to its desired state and pulls its usage.
func (s *Syncer) Reconcile(ctx context.Context, agentID string) error {
	unlock, err := s.lock(ctx, agentID)
	if err != nil {
		return err
	}
	defer unlock()
	// Read after taking the lock, so the latest change wins.
	d, err := s.load(ctx, agentID)
	if err != nil {
		return err
	}
	// Keys retired by a deleted agent or a change of connection.
	s.retired(ctx, agentID)
	if d == nil {
		return nil
	}
	k, err := s.key(ctx, d.id)
	if err != nil || k == nil {
		return err
	}
	provider, conn, err := s.Provider(ctx, k.connectionID)
	if conn != nil && !conn.Enabled {
		// No call to a disabled connection; the key keeps its state.
		if k.state == StateDeleted {
			return nil
		}
		_, err := s.DB.Exec(ctx, `UPDATE agent_llm_keys SET last_error = $2 WHERE agent_id = $1`, d.id, msgDisabled)
		return err
	}
	if err != nil {
		if k.state == StateDeleted {
			return err
		}
		return errors.Join(err, s.record(ctx, d.id, StateError, new(errorText(err)), k))
	}
	d.spec.TeamID = conn.team()
	if k.state == StateDeleted {
		if time.Since(k.updatedAt) < lateWindow {
			return s.pullCalls(ctx, provider, d.id, k.externalID, k.createdAt)
		}
		return nil
	}

	if d.status == agents.StatusRevoked {
		// Collect usage first: some gateways forget it with the key.
		pullCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if err := s.pullCalls(pullCtx, provider, d.id, k.externalID, k.createdAt); err != nil {
			s.warn("failed to pull LLM calls", "agent_id", d.id, "error", err)
		}
		cancel()
		if err := provider.DeleteKey(ctx, k.externalID); err != nil && !errors.Is(err, aigw.ErrNotFound) {
			return errors.Join(err, s.record(ctx, d.id, StateError, new(errorText(err)), k))
		}
		if err := s.record(ctx, d.id, StateDeleted, nil, k); err != nil {
			return err
		}
		s.audit(ctx, audit.EventAgentLLMKeyDeleted, d.ownerID, details(d, k, "agent revoked"))
		return nil
	}

	state, missing, err := s.apply(ctx, provider, d, k)
	switch {
	case err != nil:
		return errors.Join(err, s.record(ctx, d.id, StateError, new(errorText(err)), k))
	case missing:
		return s.record(ctx, d.id, StateError, new(msgKeyMissing), k)
	}
	status := StateActive
	if d.blocked() {
		status = StateBlocked
	}
	if err := s.record(ctx, d.id, status, nil, k); err != nil {
		return err
	}
	if _, err := s.DB.Exec(ctx, `UPDATE agent_llm_keys SET spend_usd = $2, budget_reset_at = $3 WHERE agent_id = $1`,
		d.id, state.SpendUSD, state.BudgetResetAt); err != nil {
		return err
	}
	return s.pullCalls(ctx, provider, d.id, k.externalID, k.createdAt)
}

func details(d *desired, k *keyRow, reason string) map[string]any {
	return map[string]any{"agent_id": d.id, "agent_name": d.name, "key_prefix": k.prefix, "reason": reason}
}

// apply changes only what differs, and notes in k what it applied. Blocking
// comes before, and unblocking after, a spec update.
func (s *Syncer) apply(ctx context.Context, provider aigw.Provider, d *desired, k *keyRow) (aigw.KeyState, bool, error) {
	state, err := provider.KeyState(ctx, k.externalID)
	if errors.Is(err, aigw.ErrNotFound) {
		return state, true, nil
	}
	if err != nil || !state.Exists {
		return state, err == nil, err
	}
	block := d.blocked()
	setBlocked := func() error {
		changed := state.Blocked != block
		if changed {
			if err := provider.SetBlocked(ctx, k.externalID, block); err != nil {
				return err
			}
		}
		switch {
		case k.appliedBlocked != block:
			event := audit.EventAgentLLMKeyUnblocked
			if block {
				event = audit.EventAgentLLMKeyBlocked
			}
			k.appliedBlocked = block
			s.audit(ctx, event, d.ownerID, details(d, k, blockReason(d)))
		case changed:
			s.audit(ctx, audit.EventAgentLLMKeyDriftRepaired, d.ownerID, details(d, k, "blocked flag differed in AIGW"))
		}
		return nil
	}
	if block {
		if err := setBlocked(); err != nil {
			return state, false, err
		}
	}
	// An empty model list is never sent: gateways may read it as "every model".
	// Such a key is blocked above.
	if len(d.spec.Models) > 0 {
		hash := specHash(d.spec)
		edited, differs := hash != k.appliedSpec, !matches(state, d.spec)
		if edited || differs {
			if err := provider.UpdateKey(ctx, k.externalID, d.spec); err != nil {
				return state, false, err
			}
			k.appliedSpec = hash
			if edited {
				s.audit(ctx, audit.EventAgentLLMKeyUpdated, d.ownerID, details(d, k, "configuration changed"))
			} else {
				s.audit(ctx, audit.EventAgentLLMKeyDriftRepaired, d.ownerID, details(d, k, "limits differed in AIGW"))
			}
		}
	}
	if !block {
		if err := setBlocked(); err != nil {
			return state, false, err
		}
	}
	return state, false, nil
}

func blockReason(d *desired) string {
	switch {
	case d.killSwitch:
		return "gateway kill switch"
	case d.status != agents.StatusActive:
		return "agent is " + d.status
	case !d.enabled:
		return "LLM access disabled"
	case len(d.spec.Models) == 0:
		return "no model allowed"
	}
	return "agent is active"
}

// ---------------------------------------------------------------------------
// Usage
// ---------------------------------------------------------------------------

func (s *Syncer) pullCalls(ctx context.Context, provider aigw.Provider, agentID, externalID string, keyCreated time.Time) error {
	var last *time.Time
	if err := s.DB.QueryRow(ctx, `SELECT max(started_at) FROM llm_calls WHERE agent_id = $1`, agentID).Scan(&last); err != nil {
		return err
	}
	since := keyCreated.Add(-callOverlap)
	if last != nil && last.Add(-callOverlap).After(since) {
		since = last.Add(-callOverlap)
	}
	return s.pullSince(ctx, provider, agentID, externalID, since)
}

func (s *Syncer) pullSince(ctx context.Context, provider aigw.Provider, agentID, externalID string, since time.Time) error {
	calls, err := provider.Calls(ctx, externalID, since)
	if err != nil {
		if errors.Is(err, aigw.ErrNotFound) {
			return nil
		}
		return err
	}
	if len(calls) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, c := range calls {
		if c.RequestID == "" {
			continue
		}
		status := c.Status
		if status != "success" {
			status = "failure"
		}
		batch.Queue(`
			INSERT INTO llm_calls (request_id, agent_id, model, status, prompt_tokens, completion_tokens, spend_usd, started_at, duration_ms,
			                       trace_id, span_id, parent_span_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9,
			        NULLIF($10, ''), CASE WHEN $10 <> '' THEN substr(md5($1), 1, 16) END, NULLIF($11, ''))
			ON CONFLICT (request_id) DO NOTHING`,
			c.RequestID, agentID, c.Model, status, c.PromptTokens, c.CompletionTokens, c.SpendUSD, c.StartedAt, c.DurationMS,
			c.TraceID, c.ParentSpanID)
	}
	return s.DB.Pool.SendBatch(ctx, batch).Close()
}

// retired deletes keys left behind (deleted agent, changed connection) and
// collects late usage of retired keys; agentID "" means every agent.
func (s *Syncer) retired(ctx context.Context, agentID string) {
	ctx, cancel := context.WithTimeout(ctx, reconcileTimeout)
	defer cancel()
	type row struct {
		ExternalID, ConnectionID, AgentID string
		OwnerID                           *string
		DeletedAt                         *time.Time
		RetiredAt                         time.Time
	}
	rows, err := s.DB.Query(ctx, `
		SELECT external_id, connection_id::text, agent_id::text, owner_id::text, deleted_at, retired_at
		  FROM llm_retired_keys WHERE $1 = '' OR agent_id::text = lower($1) ORDER BY retired_at`, agentID)
	if err != nil {
		s.warn("failed to list retired LLM keys", "error", err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		s.warn("failed to list retired LLM keys", "error", err)
		return
	}
	for _, r := range list {
		provider, conn, err := s.Provider(ctx, r.ConnectionID)
		if conn != nil && !conn.Enabled {
			continue
		}
		if err != nil {
			s.warn("failed to reach the AIGW of a retired key", "agent_id", r.AgentID, "error", err)
			continue
		}
		if err := s.pullSince(ctx, provider, r.AgentID, r.ExternalID, r.RetiredAt.Add(-lateWindow)); err != nil {
			s.warn("failed to pull LLM calls of a retired key", "agent_id", r.AgentID, "error", err)
		}
		if r.DeletedAt == nil {
			if err := provider.DeleteKey(ctx, r.ExternalID); err != nil && !errors.Is(err, aigw.ErrNotFound) {
				s.warn("failed to delete a retired LLM key", "agent_id", r.AgentID, "error", err)
				continue
			}
			tag, err := s.DB.Exec(ctx,
				`UPDATE llm_retired_keys SET deleted_at = now(), retired_at = now() WHERE external_id = $1 AND deleted_at IS NULL`, r.ExternalID)
			if err == nil && tag.RowsAffected() == 1 && r.OwnerID != nil {
				s.audit(ctx, audit.EventAgentLLMKeyDeleted, *r.OwnerID, map[string]any{"agent_id": r.AgentID, "reason": "retired key: agent deleted or connection changed"})
			}
			continue
		}
		if time.Since(r.RetiredAt) > lateWindow {
			if _, err := s.DB.Exec(ctx, `DELETE FROM llm_retired_keys WHERE external_id = $1`, r.ExternalID); err != nil {
				s.warn("failed to forget a retired LLM key", "error", err)
			}
		}
	}
}
