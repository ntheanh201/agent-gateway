package gate

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/agentapp"
	"mcp-relay/api/internal/agentevents"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/tracectx"
)

// Proposal states.
const (
	StatePending  = "pending"
	StateApproved = "approved"
	StateRejected = "rejected"
	StateExpired  = "expired"
	StateExecuted = "executed"
	StateFailed   = "failed"
)

// ProposalTTL is how long a proposal waits for a decision.
const ProposalTTL = agentapp.ProposalExpiry

var (
	// ErrNotFound means no such proposal.
	ErrNotFound = errors.New("proposal not found")
	// ErrNotPending means the proposal was already decided or has expired.
	ErrNotPending = errors.New("proposal is not pending")
)

// UserRef names a user.
type UserRef struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

// Proposal is a write or destructive tool call waiting for, or past, a human
// decision. The JSON shape is the public contract.
type Proposal struct {
	ID            string          `json:"id"`
	ProfileID     string          `json:"profile_id"`
	ToolName      string          `json:"tool_name"`
	UpstreamTool  string          `json:"upstream_tool"`
	Arguments     json.RawMessage `json:"arguments"`
	Risk          string          `json:"risk"`
	Effect        string          `json:"effect"`
	EffectGeneric bool            `json:"effect_generic"`
	State         string          `json:"state"`
	Result        json.RawMessage `json:"result"`
	Error         *string         `json:"error"`
	CreatedAt     string          `json:"created_at"`
	ExpiresAt     string          `json:"expires_at"`
	DecidedAt     *string         `json:"decided_at"`
	ExecutedAt    *string         `json:"executed_at"`
	ApprovalURL   string          `json:"approval_url"`
	AgentID       *string         `json:"agent_id"` // nil for unregistered callers
	AgentName     *string         `json:"agent_name"`
	ActingUser    UserRef         `json:"acting_user"` // who it acts for, and who approves
	GrantID       *string         `json:"grant_id"`    // for agents acting under a grant
	Reason        *string         `json:"reason"`      // the agent's words; never part of the effect
	TraceID       *string         `json:"trace_id,omitempty"`

	UserID   string `json:"-"`
	ServerID string `json:"-"`
	SpanID   string `json:"-"` // the proposal's span in TraceID
}

const proposalColumns = `id::text, profile_id::text, user_id::text, COALESCE(server_id::text, ''), tool_name,
	upstream_tool, arguments, risk, effect, effect_generic, state, result, error,
	created_at, expires_at, decided_at, executed_at,
	agent_id::text, (SELECT ag.name FROM agents ag WHERE ag.id = proposals.agent_id),
	COALESCE(acting_user_id, user_id)::text,
	COALESCE((SELECT us.email FROM users us WHERE us.id = COALESCE(proposals.acting_user_id, proposals.user_id)), ''),
	grant_id::text, reason, trace_id, COALESCE(span_id, '')`

func (g *Gate) scanProposal(row pgx.Row) (*Proposal, error) {
	var (
		p                 Proposal
		args, result      []byte
		created, expires  time.Time
		decided, executed *time.Time
	)
	if err := row.Scan(&p.ID, &p.ProfileID, &p.UserID, &p.ServerID, &p.ToolName,
		&p.UpstreamTool, &args, &p.Risk, &p.Effect, &p.EffectGeneric, &p.State, &result, &p.Error,
		&created, &expires, &decided, &executed, &p.AgentID, &p.AgentName,
		&p.ActingUser.ID, &p.ActingUser.Email, &p.GrantID, &p.Reason,
		&p.TraceID, &p.SpanID); err != nil {
		if database.IsNoRows(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.Arguments = args
	if len(result) > 0 {
		p.Result = result
	}
	p.CreatedAt = httpx.ISOString(created)
	p.ExpiresAt = httpx.ISOString(expires)
	if decided != nil {
		p.DecidedAt = httpx.Ptr(httpx.ISOString(*decided))
	}
	if executed != nil {
		p.ExecutedAt = httpx.Ptr(httpx.ISOString(*executed))
	}
	p.ApprovalURL = g.ApprovalURL(p.ID)
	return &p, nil
}

// ApprovalURL is the console page where a human decides a proposal.
func (g *Gate) ApprovalURL(id string) string {
	origin := ""
	if g.Config != nil {
		origin = g.Config.CORSOrigin
	}
	return origin + "/approvals/" + id
}

func (g *Gate) expireStale(ctx context.Context) error {
	_, err := g.DB.Exec(ctx,
		`UPDATE proposals SET state = 'expired' WHERE state = 'pending' AND expires_at <= now()`)
	return err
}

// dedupeKey keeps two agents (or an agent and its owner) from sharing a
// proposal for the same call.
// A proposal made under an earlier grant is never reused under a new one.
func dedupeKey(c Call, agentID, grantID *string, args json.RawMessage) string {
	key := DedupeKey(c.UserID, c.ProfileID, c.ToolName, args)
	if agentID != nil {
		key += ":" + *agentID
	}
	if grantID != nil {
		key += ":" + *grantID
	}
	return key
}

func (g *Gate) pendingProposal(ctx context.Context, key string) (*Proposal, error) {
	if err := g.expireStale(ctx); err != nil {
		return nil, err
	}
	return g.scanProposal(g.DB.QueryRow(ctx,
		`SELECT `+proposalColumns+` FROM proposals
		  WHERE dedupe_key = $1 AND state = 'pending' AND expires_at > now()`, key))
}

// createProposal inserts a pending proposal, or returns the pending one with
// the same dedupe key. created is false in the latter case.
func (g *Gate) createProposal(ctx context.Context, c Call, agentID, grantID *string, args json.RawMessage, effect string, generic bool) (*Proposal, bool, error) {
	key := dedupeKey(c, agentID, grantID, args)
	var reason *string
	if c.Reason != "" {
		redacted, _ := redactText(strings.ReplaceAll(c.Reason, "\x00", ""))
		reason = &redacted
	}
	var span tracectx.Span // child of the call that proposes
	if s, ok := tracectx.From(ctx); ok {
		span = s.Child()
	}
	// A few rounds cover a concurrent insert or decision on the same key.
	for range 3 {
		p, err := g.pendingProposal(ctx, key)
		if err == nil {
			return p, false, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, false, err
		}
		start := time.Now()
		p, err = g.scanProposal(g.DB.QueryRow(ctx, `
			INSERT INTO proposals (profile_id, user_id, server_id, tool_name, upstream_tool, arguments,
			                       risk, effect, effect_generic, state, dedupe_key, expires_at, agent_id,
			                       acting_user_id, grant_id, reason, trace_id, span_id, parent_span_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending', $10, now() + make_interval(secs => $11), $12,
			        $2, $13, $14, NULLIF($15, ''), NULLIF($16, ''), NULLIF($17, ''))
			ON CONFLICT (dedupe_key) WHERE state = 'pending' DO NOTHING
			RETURNING `+proposalColumns,
			c.ProfileID, c.UserID, c.ServerID, c.ToolName, c.UpstreamTool, string(args),
			c.Rule.Risk, effect, generic, key, ProposalTTL.Seconds(), agentID, grantID, reason,
			span.TraceID, span.SpanID, span.ParentSpanID))
		if err == nil {
			exportProposal(ctx, p, span, start)
			return p, true, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, false, err
		}
	}
	return nil, false, errors.New("could not create proposal")
}

// Get returns one proposal, expiring it first when overdue.
func (g *Gate) Get(ctx context.Context, id string) (*Proposal, error) {
	if err := g.expireStale(ctx); err != nil {
		return nil, err
	}
	return g.scanProposal(g.DB.QueryRow(ctx, `SELECT `+proposalColumns+` FROM proposals WHERE id = $1`, id))
}

// List returns a user's proposals, newest first.
func (g *Gate) List(ctx context.Context, userID string, pendingOnly bool) ([]*Proposal, error) {
	if err := g.expireStale(ctx); err != nil {
		return nil, err
	}
	rows, err := g.DB.Query(ctx, `
		SELECT `+proposalColumns+` FROM proposals
		 WHERE user_id = $1 AND (NOT $2 OR state = 'pending')
		 ORDER BY created_at DESC LIMIT 200`, userID, pendingOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Proposal{}
	for rows.Next() {
		p, err := g.scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// decide atomically moves a pending, unexpired proposal to state.
func (g *Gate) decide(ctx context.Context, id, deciderID, state string) (*Proposal, error) {
	spanID := tracectx.New().SpanID
	p, err := g.scanProposal(g.DB.QueryRow(ctx, `
		UPDATE proposals SET state = $3, decided_by = $2, decided_at = now(),
		       decision_span_id = CASE WHEN trace_id IS NOT NULL THEN $4 END
		 WHERE id = $1 AND state = 'pending' AND expires_at > now()
		 RETURNING `+proposalColumns, id, deciderID, state, spanID))
	if errors.Is(err, ErrNotFound) {
		if _, getErr := g.Get(ctx, id); getErr != nil {
			return nil, getErr
		}
		return nil, ErrNotPending
	}
	if err == nil {
		g.exportDecision(ctx, p, deciderID, spanID)
	}
	return p, err
}

// Claim approves a pending proposal. Only one caller can ever succeed; that
// caller must then run it with Execute.
func (g *Gate) Claim(ctx context.Context, id, deciderID string) (*Proposal, error) {
	p, err := g.decide(ctx, id, deciderID, StateApproved)
	if err != nil {
		return nil, err
	}
	g.audit(ctx, audit.EventProposalApproved, deciderID, p)
	return p, nil
}

// Reject declines a pending proposal.
func (g *Gate) Reject(ctx context.Context, id, deciderID string) (*Proposal, error) {
	p, err := g.decide(ctx, id, deciderID, StateRejected)
	if err != nil {
		return nil, err
	}
	g.audit(ctx, audit.EventProposalRejected, deciderID, p)
	g.emit(ctx, p)
	return p, nil
}

// maxEventResult bounds the tool result carried in an event; the agent reads a
// larger one from GET /agent/v1/proposals/{id}.
const maxEventResult = 16 << 10

// emit tells the agent a proposal reached a final state (AAP §10.2.2). Expiry
// is reported by the agentevents sweep.
func (g *Gate) emit(ctx context.Context, p *Proposal) {
	if p.AgentID == nil {
		return
	}
	var eventType string
	switch p.State {
	case StateExecuted:
		eventType = agentevents.ProposalExecuted
	case StateFailed:
		eventType = agentevents.ProposalFailed
	case StateRejected:
		eventType = agentevents.ProposalRejected
	default:
		return
	}
	data := map[string]any{"id": p.ID, "state": p.State, "tool_name": p.ToolName, "effect": p.Effect, "result": nil}
	switch {
	case len(p.Result) > maxEventResult:
		data["result_truncated"] = true
	case len(p.Result) > 0:
		data["result"] = p.Result
	}
	if p.Error != nil {
		data["error"] = *p.Error
	}
	if err := agentevents.Emit(context.WithoutCancel(ctx), g.DB, *p.AgentID, p.UserID, eventType, data); err != nil {
		g.warn("failed to emit proposal event", "proposal_id", p.ID, "type", eventType, "error", err)
	}
}

func (g *Gate) audit(ctx context.Context, event, userID string, p *Proposal) {
	if g.Audit == nil {
		return
	}
	details := map[string]any{
		"proposal_id": p.ID,
		"profile_id":  p.ProfileID,
		"tool_name":   p.ToolName,
		"risk":        p.Risk,
		"effect":      p.Effect,
		"state":       p.State,
	}
	if p.AgentID != nil {
		details["agent_id"] = *p.AgentID
	}
	if p.GrantID != nil {
		details["grant_id"] = *p.GrantID
	}
	details["acting_user_id"] = p.ActingUser.ID
	if p.TraceID != nil {
		details["w3c_trace_id"] = *p.TraceID
	}
	if trace, _ := ctx.Value(traceCtxKey{}).(string); trace != "" {
		details["trace_id"] = trace
	}
	if userID != p.UserID {
		details["proposal_user_id"] = p.UserID
	}
	if err := g.Audit.Log(context.WithoutCancel(ctx), event, userID, details); err != nil {
		g.warn("failed to write audit event", "event", event, "error", err)
	}
}
