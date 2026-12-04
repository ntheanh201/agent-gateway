package agents

import (
	"context"
	"sync"
	"time"

	"mcp-relay/api/internal/database"
)

// callFilter selects the events that are agent calls: refused-for-rate calls and
// the execution of approved proposals are not calls of their own.
const callFilter = `decision NOT IN ('rate_limited', 'executed') AND NOT (decision = 'error' AND proposal_id IS NOT NULL)`

const dayStart = `(date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')`

// Usage is the current consumption of one agent.
type Usage struct {
	CallsLastMinute int
	CallsToday      int
	ProposalsToday  int
	BlockedToday    int
}

// LoadUsage reads an agent's consumption.
func LoadUsage(ctx context.Context, db *database.DB, agentID string) (Usage, error) {
	var u Usage
	err := db.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE ts > now() - interval '1 minute' AND `+callFilter+`),
		       count(*) FILTER (WHERE ts >= `+dayStart+` AND `+callFilter+`),
		       (SELECT count(*) FROM proposals WHERE agent_id = $1 AND created_at >= `+dayStart+`),
		       count(*) FILTER (WHERE ts >= `+dayStart+` AND decision = 'blocked')
		  FROM (SELECT ts, decision, proposal_id FROM gateway_events
		         WHERE agent_id = $1 AND ts > now() - interval '25 hours'
		        UNION ALL -- A2A calls the agent made count against the same limits
		        SELECT started_at, decision, NULL FROM a2a_calls
		         WHERE caller_agent_id = $1 AND started_at > now() - interval '25 hours') calls`, agentID).
		Scan(&u.CallsLastMinute, &u.CallsToday, &u.ProposalsToday, &u.BlockedToday)
	return u, err
}

// Limiter admits calls against an agent's limits. The event log is written
// after a call finishes, so admissions are also tracked in memory to hold under
// concurrency; the log covers restarts. Counters are per process.
type Limiter struct {
	mu     sync.Mutex
	agents map[string]*bucket
}

type bucket struct {
	mu     sync.Mutex
	recent []time.Time // admissions within the last minute
	day    string
	today  int
}

// SharedLimiter is the process-wide limiter.
var SharedLimiter = &Limiter{}

func (l *Limiter) bucket(id string) *bucket {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.agents == nil {
		l.agents = map[string]*bucket{}
	}
	b := l.agents[id]
	if b == nil {
		b = &bucket{}
		l.agents[id] = b
	}
	return b
}

// Exceeded says which limit refused a call and when to retry.
type Exceeded struct {
	Message    string
	RetryAfter time.Duration
}

func untilTomorrow(now time.Time) time.Duration {
	return now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour).Sub(now)
}

// AdmitCall checks rate_per_minute and calls_per_day and, when both allow it,
// counts the call.
func (l *Limiter) AdmitCall(ctx context.Context, db *database.DB, a *Agent) (*Exceeded, error) {
	b := l.bucket(a.ID)
	b.mu.Lock()
	defer b.mu.Unlock()
	usage, err := LoadUsage(ctx, db, a.ID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	kept := b.recent[:0]
	for _, t := range b.recent {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	b.recent = kept
	if day := now.UTC().Format(time.DateOnly); b.day != day {
		b.day, b.today = day, 0
	}
	b.today = max(b.today, usage.CallsToday)
	if b.today >= a.CallsPerDay {
		return &Exceeded{Message: "agent daily call limit reached", RetryAfter: untilTomorrow(now)}, nil
	}
	if max(len(b.recent), usage.CallsLastMinute) >= a.RatePerMinute {
		retry := time.Minute
		if len(b.recent) > 0 {
			retry = time.Minute - now.Sub(b.recent[0])
		}
		return &Exceeded{Message: "agent rate limit per minute reached", RetryAfter: retry}, nil
	}
	b.recent = append(b.recent, now)
	b.today++
	return nil, nil
}

// WithProposalSlot runs create while holding the agent's proposal budget, so
// concurrent calls cannot overshoot proposals_per_day. create is not run when
// the budget is spent.
func (l *Limiter) WithProposalSlot(ctx context.Context, db *database.DB, a *Agent, create func() error) (*Exceeded, error) {
	b := l.bucket("proposals:" + a.ID)
	b.mu.Lock()
	defer b.mu.Unlock()
	usage, err := LoadUsage(ctx, db, a.ID)
	if err != nil {
		return nil, err
	}
	if usage.ProposalsToday >= a.ProposalsPerDay {
		return &Exceeded{Message: "agent daily proposal limit reached", RetryAfter: untilTomorrow(time.Now())}, nil
	}
	return nil, create()
}
