package aigwsync

import (
	"context"
	"time"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
)

// Summary is the LLM block of an agent's JSON.
type Summary struct {
	Enabled       bool    `json:"enabled"`
	KeyState      *string `json:"key_state"`
	SpendTodayUSD float64 `json:"spend_today_usd"`
	RequestsToday int     `json:"requests_today"`
}

// today is the start of the current UTC day.
const today = `(date_trunc('day', now() AT TIME ZONE 'utc') AT TIME ZONE 'utc')`

// LoadSummary reads one agent's LLM summary.
func LoadSummary(ctx context.Context, db *database.DB, agentID string) (Summary, error) {
	var s Summary
	err := db.QueryRow(ctx, `
		SELECT a.llm_enabled, k.state, COALESCE(c.spend, 0)::float8, COALESCE(c.n, 0)::int
		  FROM agents a
		  LEFT JOIN agent_llm_keys k ON k.agent_id = a.id
		  LEFT JOIN LATERAL (
			SELECT count(*) AS n, sum(spend_usd) AS spend FROM llm_calls
			 WHERE agent_id = a.id AND started_at >= `+today+`) c ON true
		 WHERE a.id = $1`, agentID).Scan(&s.Enabled, &s.KeyState, &s.SpendTodayUSD, &s.RequestsToday)
	return s, err
}

// Key is the stored view of an agent's LLM key.
type Key struct {
	Prefix        string  `json:"prefix"`
	State         string  `json:"state"`
	LastError     *string `json:"last_error"`
	SpendUSD      float64 `json:"spend_usd"`
	BudgetResetAt *string `json:"budget_reset_at"`
	SyncedAt      *string `json:"synced_at"`
	CreatedAt     string  `json:"created_at"`
}

// Usage sums an agent's LLM calls. SpendPeriodUSD is AIGW's own counter for
// the current key's budget period.
type Usage struct {
	RequestsToday  int     `json:"requests_today"`
	TokensToday    int64   `json:"tokens_today"`
	SpendTodayUSD  float64 `json:"spend_today_usd"`
	SpendPeriodUSD float64 `json:"spend_period_usd"`
}

// CallView is the JSON of one LLM call.
type CallView struct {
	RequestID        string  `json:"request_id"`
	Model            string  `json:"model"`
	Status           string  `json:"status"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	SpendUSD         float64 `json:"spend_usd"`
	StartedAt        string  `json:"started_at"`
	DurationMS       int     `json:"duration_ms"`
}

func isoOrNil(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return new(httpx.ISOString(*t))
}

// LoadKey returns the agent's key, or nil.
func LoadKey(ctx context.Context, db *database.DB, agentID string) (*Key, error) {
	var (
		k             Key
		reset, synced *time.Time
		created       time.Time
	)
	err := db.QueryRow(ctx, `
		SELECT key_prefix, state, last_error, spend_usd::float8, budget_reset_at, synced_at, created_at
		  FROM agent_llm_keys WHERE agent_id = $1`, agentID).
		Scan(&k.Prefix, &k.State, &k.LastError, &k.SpendUSD, &reset, &synced, &created)
	if database.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	k.BudgetResetAt, k.SyncedAt, k.CreatedAt = isoOrNil(reset), isoOrNil(synced), httpx.ISOString(created)
	return &k, nil
}

// LoadUsage returns today's totals and the newest calls (at most 20).
func LoadUsage(ctx context.Context, db *database.DB, agentID string) (Usage, []CallView, error) {
	var u Usage
	calls := []CallView{}
	if err := db.QueryRow(ctx, `
		SELECT count(*)::int, COALESCE(sum(prompt_tokens + completion_tokens), 0)::bigint, COALESCE(sum(spend_usd), 0)::float8,
		       COALESCE((SELECT spend_usd FROM agent_llm_keys WHERE agent_id = $1), 0)::float8
		  FROM llm_calls WHERE agent_id = $1 AND started_at >= `+today, agentID).
		Scan(&u.RequestsToday, &u.TokensToday, &u.SpendTodayUSD, &u.SpendPeriodUSD); err != nil {
		return u, calls, err
	}
	rows, err := db.Query(ctx, `
		SELECT request_id, COALESCE(model, ''), COALESCE(status, ''), prompt_tokens, completion_tokens,
		       spend_usd::float8, started_at, COALESCE(duration_ms, 0)
		  FROM llm_calls WHERE agent_id = $1 ORDER BY started_at DESC, request_id LIMIT 20`, agentID)
	if err != nil {
		return u, calls, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			c       CallView
			started time.Time
		)
		if err := rows.Scan(&c.RequestID, &c.Model, &c.Status, &c.PromptTokens, &c.CompletionTokens,
			&c.SpendUSD, &started, &c.DurationMS); err != nil {
			return u, calls, err
		}
		c.StartedAt = httpx.ISOString(started)
		calls = append(calls, c)
	}
	return u, calls, rows.Err()
}
