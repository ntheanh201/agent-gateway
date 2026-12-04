package agentevents

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/agentapp"
	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/database"
)

const (
	dbTimeout     = 10 * time.Second
	sweepInterval = 5 * time.Second
	pruneInterval = time.Hour
)

// Params are the §18 values the stream works with.
type Params struct {
	PingInterval    time.Duration
	AckDeadline     time.Duration
	MissedAcksLimit int
	Retention       time.Duration
}

// DefaultParams are the values published in the discovery document.
func DefaultParams() Params {
	return Params{
		PingInterval:    agentapp.PingInterval,
		AckDeadline:     agentapp.AckDeadline,
		MissedAcksLimit: agentapp.MissedAcksLimit,
		Retention:       agentapp.EventRetention,
	}
}

// Service runs delivery, ack deadlines, retention and proposal expiry.
type Service struct {
	DB     *database.DB
	Log    *slog.Logger
	Params Params // set before the first stream opens
	// Interval between background sweeps; 0 = 5s.
	Interval time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewService builds a service with the published parameters.
func NewService(db *database.DB, log *slog.Logger) *Service {
	return &Service{DB: db, Log: log, Params: DefaultParams()}
}

func (s *Service) warn(msg string, args ...any) {
	if s.Log != nil {
		s.Log.Warn(msg, args...)
	}
}

func (s *Service) now() time.Time { return time.Now() }

// tick is how often an open agent's dispatcher looks for overdue acks.
func (s *Service) tick() time.Duration {
	return min(max(s.Params.AckDeadline/10, 10*time.Millisecond), time.Second)
}

// Start runs the sweeps until ctx ends or Stop is called; both also end every
// open stream, so a shutting down server is not held up by them.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	s.cancel, s.done = cancel, make(chan struct{})
	interval := s.Interval
	if interval <= 0 {
		interval = sweepInterval
	}
	go func(done chan struct{}) {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		var pruned time.Time
		for {
			prune := time.Since(pruned) >= pruneInterval
			if prune {
				pruned = time.Now()
			}
			if err := s.Sweep(ctx, prune); err != nil && ctx.Err() == nil {
				s.warn("agent event sweep failed", "error", err)
			}
			select {
			case <-ctx.Done():
				CloseAll()
				return
			case <-t.C:
			}
		}
	}(s.done)
}

// Stop ends the sweeps.
func (s *Service) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel == nil {
		return
	}
	s.cancel()
	<-s.done
	s.cancel = nil
}

// CloseAll ends every open stream.
func CloseAll() {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for _, streams := range hub.agents {
		for _, c := range streams.conns {
			c.end()
		}
	}
}

// Sweep runs one round: proposal expiry, overdue acks and, with prune,
// retention.
func (s *Service) Sweep(ctx context.Context, prune bool) error {
	if err := s.ExpireProposals(ctx); err != nil {
		return fmt.Errorf("expire proposals: %w", err)
	}
	if err := s.expireAcks(ctx, ""); err != nil {
		return fmt.Errorf("expire acks: %w", err)
	}
	if prune {
		if err := s.Prune(ctx); err != nil {
			return fmt.Errorf("prune events: %w", err)
		}
	}
	return nil
}

// expireAcks counts deliveries whose ack_deadline passed (§11.5.2-3) and makes
// them due again. agentID "" means every agent. Each delivery is counted once.
func (s *Service) expireAcks(ctx context.Context, agentID string) error {
	rows, err := s.DB.Query(ctx, `
		WITH missed AS (
			UPDATE agent_events SET awaiting = false
			 WHERE awaiting AND acked_at IS NULL
			   AND sent_at <= now() - make_interval(secs => $1)
			   AND ($2 = '' OR agent_id::text = $2)
			 RETURNING agent_id)
		INSERT INTO agent_event_state AS st (agent_id, missed_acks, offline)
		SELECT agent_id, count(*), count(*) >= $3 FROM missed GROUP BY agent_id
		ON CONFLICT (agent_id) DO UPDATE
		   SET missed_acks = st.missed_acks + EXCLUDED.missed_acks,
		       offline = st.offline OR st.missed_acks + EXCLUDED.missed_acks >= $3
		RETURNING agent_id::text`,
		s.Params.AckDeadline.Seconds(), agentID, s.Params.MissedAcksLimit)
	if err != nil {
		return err
	}
	var woken []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		woken = append(woken, id)
	}
	rows.Close()
	for _, id := range woken {
		hub.wake(id)
	}
	return rows.Err()
}

// Prune removes events older than the retention and remembers how far it went.
func (s *Service) Prune(ctx context.Context) error {
	_, err := s.DB.Exec(ctx, `
		WITH cut AS (
			-- up to the newest expired id of each agent, so the log stays contiguous
			SELECT agent_id, max(id) AS through FROM agent_events
			 WHERE created_at < now() - make_interval(secs => $1) GROUP BY agent_id),
		gone AS (
			DELETE FROM agent_events e USING cut
			 WHERE e.agent_id = cut.agent_id AND e.id <= cut.through
			 RETURNING e.agent_id, e.id)
		INSERT INTO agent_event_state AS st (agent_id, pruned_through)
		SELECT agent_id, max(id) FROM gone GROUP BY agent_id
		ON CONFLICT (agent_id) DO UPDATE SET pruned_through = GREATEST(st.pruned_through, EXCLUDED.pruned_through)`,
		s.Params.Retention.Seconds())
	return err
}

// ExpireProposals expires overdue agent proposals and announces every expired
// one exactly once. The gate also expires proposals lazily; whoever gets there
// first, the announcement is made here.
func (s *Service) ExpireProposals(ctx context.Context) error {
	if _, err := s.DB.Exec(ctx,
		`UPDATE proposals SET state = 'expired' WHERE state = 'pending' AND expires_at <= now()`); err != nil {
		return err
	}
	var woken []string
	err := s.DB.Transaction(ctx, func(tx pgx.Tx) error {
		// acting_user_id is read through jsonb: it is NULL for older proposals.
		rows, err := tx.Query(ctx, `
			WITH fresh AS (
				INSERT INTO agent_event_expired_proposals (proposal_id)
				SELECT p.id FROM proposals p JOIN agents a ON a.id = p.agent_id
				 WHERE p.state = 'expired'
				   AND NOT EXISTS (SELECT 1 FROM agent_event_expired_proposals x WHERE x.proposal_id = p.id)
				 ORDER BY p.expires_at LIMIT 500
				ON CONFLICT DO NOTHING
				RETURNING proposal_id)
			SELECT p.id::text, p.agent_id::text, COALESCE(to_jsonb(p)->>'acting_user_id', p.user_id::text),
			       p.tool_name, p.effect
			  FROM fresh JOIN proposals p ON p.id = fresh.proposal_id
			 ORDER BY p.agent_id, p.expires_at`)
		if err != nil {
			return err
		}
		type expired struct{ id, agent, user, tool, effect string }
		var list []expired
		for rows.Next() {
			var e expired
			if err := rows.Scan(&e.id, &e.agent, &e.user, &e.tool, &e.effect); err != nil {
				rows.Close()
				return err
			}
			list = append(list, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, e := range list {
			if err := insert(ctx, tx, e.agent, e.user, ProposalExpired, map[string]any{
				"id": e.id, "state": "expired", "tool_name": e.tool, "effect": e.effect, "result": nil,
			}); err != nil {
				return err
			}
			woken = append(woken, e.agent)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range woken {
		hub.wake(id)
	}
	return nil
}

// run delivers to one agent while it has open streams.
func (s *Service) run(agentID string, streams *agentStreams, stop <-chan struct{}) {
	t := time.NewTicker(s.tick())
	defer t.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
		err := s.revalidate(ctx, agentID, streams)
		if err == nil {
			err = s.expireAcks(ctx, agentID)
		}
		if err == nil {
			err = s.dispatch(ctx, agentID, streams)
		}
		cancel()
		if err != nil {
			select {
			case <-stop:
				return
			default:
				s.warn("agent event delivery failed", "agent_id", agentID, "error", err)
			}
		}
		select {
		case <-stop:
			return
		case <-streams.wake:
		case <-t.C:
		}
	}
}

// Allowed reports whether the agent may still hold a stream: it is active and
// the kill switch (disable all, §6.6) is off. The reason is "" when it may.
func Allowed(ctx context.Context, db *database.DB, agentID string) (string, error) {
	settings, err := agents.LoadSettings(ctx, db)
	if err != nil {
		return "", err
	}
	if settings.KillSwitch {
		return "gateway kill switch is on", nil
	}
	a, err := agents.Load(ctx, db, agentID)
	if err != nil {
		return "", err
	}
	switch {
	case a == nil:
		return "agent no longer exists", nil
	case a.Status == agents.StatusPending:
		return "agent is pending approval", nil
	case a.Status != agents.StatusActive:
		return "agent is " + a.Status, nil
	}
	return "", nil
}

// revalidate closes streams that lost their right to be open, in case nobody
// called CloseAgent or only one key was revoked.
func (s *Service) revalidate(ctx context.Context, agentID string, streams *agentStreams) error {
	reason, err := Allowed(ctx, s.DB, agentID)
	if err != nil {
		return err
	}
	if reason != "" {
		CloseAgent(agentID)
		return nil
	}
	var keys []string
	conns := hub.conns(streams)
	for _, c := range conns {
		if c.KeyID != "" {
			keys = append(keys, c.KeyID)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx, `
		SELECT id::text FROM agent_keys
		 WHERE id::text = ANY($1) AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())`, keys)
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		live[strings.ToLower(id)] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range conns {
		if c.KeyID != "" && !live[strings.ToLower(c.KeyID)] {
			c.end()
		}
	}
	return nil
}
