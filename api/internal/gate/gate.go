package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/guard"
	"mcp-relay/api/internal/guardrails"
	"mcp-relay/api/internal/policy"
	"mcp-relay/api/internal/tracectx"
)

// Event decisions.
const (
	DecisionAllowed  = "allowed"
	DecisionProposal = "proposal"
	DecisionBlocked  = "blocked"
	DecisionError    = "error"
	DecisionExecuted = "executed"

	DecisionRateLimited = "rate_limited"
)

const findingSecret = "secret"

type clientCtxKey struct{}

// WithClient records how the calling agent authenticated: "oauth:<client_id>",
// "apikey:<prefix>", "session" or "task:<task_id>".
func WithClient(ctx context.Context, client string) context.Context {
	return context.WithValue(ctx, clientCtxKey{}, client)
}

// ClientFrom returns the client label, or "".
func ClientFrom(ctx context.Context) string {
	v, _ := ctx.Value(clientCtxKey{}).(string)
	return v
}

type traceCtxKey struct{}

// WithTrace records the agent's trace id for the audit log (AAP §16.3).
func WithTrace(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, traceCtxKey{}, id)
}

// Gate enforces policy on tool calls.
type Gate struct {
	DB     *database.DB
	Config *config.Config
	Log    *slog.Logger
	Audit  *audit.Service

	Policies   *policy.Engine
	Guardrails *guardrails.Chain
}

// New builds a gate.
func New(db *database.DB, cfg *config.Config, log *slog.Logger) *Gate {
	return &Gate{DB: db, Config: cfg, Log: log, Audit: audit.New(db), Policies: policy.New(db),
		Guardrails: guardrails.New(db, cfg.IronSecret, log)}
}

func (g *Gate) warn(msg string, args ...any) {
	if g.Log != nil {
		g.Log.Warn(msg, args...)
	}
}

// Call describes one tool call, already resolved to an installation.
type Call struct {
	UserID       string
	ProfileID    string
	ToolName     string // prefixed name as the agent called it
	UpstreamTool string
	ServerID     string
	ServerName   string
	Rule         Rule
	Arguments    json.RawMessage
	Reason       string // the agent's own words, stored apart from the effect
}

// Invoker performs the upstream call with canonical arguments.
type Invoker func(ctx context.Context, args json.RawMessage) (json.RawMessage, error)

// Outcome says what the gate did.
type Outcome struct {
	Decision string
	Risk     string
	Proposal *Proposal // set when Decision is DecisionProposal
}

// Handle applies the policy to a call made by an agent. invoke is only run for
// read tools whose arguments pass the egress check.
func (g *Gate) Handle(ctx context.Context, c Call, invoke Invoker) (json.RawMessage, Outcome, error) {
	start := time.Now()
	out := Outcome{Decision: DecisionBlocked, Risk: c.Rule.Risk}
	ev := event{Call: c, client: ClientFrom(ctx)}

	caller, err := g.identify(ctx, c)
	if err != nil {
		out.Decision = DecisionError
		ev.resultPreview = "could not verify the caller"
		g.record(ctx, ev, out.Decision, start)
		g.warn("failed to verify caller", "tool", c.ToolName, "error", err)
		return nil, out, errors.New("Gateway could not verify the caller; the tool was not run")
	}
	ev.setAgent(caller.agent)

	args, parsed, err := CanonicalArgs(c.Arguments)
	if err != nil {
		out.Decision = DecisionError
		ev.resultPreview = err.Error()
		g.record(ctx, ev, out.Decision, start)
		return nil, out, err
	}
	argsCheck := g.Guardrails.Check(ctx, guardrails.Subject{
		Phase: guardrails.PhaseToolRequest, AgentID: agentID(caller.agent), AgentName: agentName(caller.agent),
		Tool: c.ToolName, Server: c.ServerName, JSON: json.RawMessage(args),
	})
	findings := argsCheck.Findings
	secret := hasKind(findings, findingSecret)
	if argsCheck.Action == guardrails.ActionBlock {
		ev.findings = findings
		ev.argsPreview = argsPreview(args, secret)
		g.record(ctx, ev, out.Decision, start)
		return textResult("Blocked by gateway guardrail: "+argsCheck.BlockReason+".", true), out, nil
	}
	ev.findings = findings
	ev.argsPreview = argsPreview(args, secret)

	if caller.denied != "" {
		ev.findings = append(ev.findings, policyFinding(caller.denied))
		g.record(ctx, ev, out.Decision, start)
		return textResult("Blocked by gateway: "+caller.denied+".", true), out, nil
	}
	if a := caller.agent; a != nil && c.Rule.Risk != RiskBlocked {
		if violation := a.PolicyViolation(c.ToolName, c.Rule.Risk); violation != "" {
			ev.findings = append(ev.findings, policyFinding(violation))
			g.record(ctx, ev, out.Decision, start)
			return textResult(fmt.Sprintf("Blocked by gateway policy: tool %s %s.", c.ToolName, policyPhrase(violation)), true), out, nil
		}
	}
	limited, err := g.admitCall(ctx, caller.agent)
	if err != nil {
		out.Decision = DecisionError
		ev.resultPreview = "could not check agent limits"
		g.record(ctx, ev, out.Decision, start)
		g.warn("failed to check agent limits", "tool", c.ToolName, "error", err)
		return nil, out, errors.New("Gateway could not check the agent limits; the tool was not run")
	}
	if limited != nil {
		return g.refuseRate(ctx, ev, out, limited, start)
	}

	if c.Rule.Risk == RiskBlocked {
		g.record(ctx, ev, out.Decision, start)
		return textResult(fmt.Sprintf("Blocked by gateway policy: tool %s is not allowed.", c.ToolName), true), out, nil
	}

	// Access policies come after identity, scope and limits and before the
	// risk rules. They fail closed.
	decision, err := g.accessDecision(ctx, caller.agent, c, parsed)
	if err != nil {
		out.Decision = DecisionError
		ev.resultPreview = "could not evaluate the access policies"
		g.record(ctx, ev, out.Decision, start)
		g.warn("failed to evaluate access policies", "tool", c.ToolName, "error", err)
		return nil, out, errors.New("Gateway could not evaluate the access policies; the tool was not run")
	}
	ev.policy = &decision
	if decision.Effect == policy.Deny {
		ev.findings = append(ev.findings, policyFinding(decision.Reason))
		g.record(ctx, ev, out.Decision, start)
		return textResult(fmt.Sprintf("Blocked by gateway policy: %s.", decision.Reason), true), out, nil
	}
	route := c.Rule.Risk
	if decision.Effect == policy.RequireApproval && route == RiskRead {
		route = RiskWrite // a read needs a human too; the proposal keeps its risk
	}

	switch route {
	case RiskRead:
		raw, err := invoke(ctx, args)
		if err != nil {
			out.Decision = DecisionError
			message, errFindings := redactText(err.Error())
			ev.findings = append(ev.findings, errFindings...)
			ev.resultPreview = message
			g.record(ctx, ev, out.Decision, start)
			if len(errFindings) > 0 {
				err = errors.New(message)
			}
			return nil, out, err
		}
		resultCheck := g.Guardrails.Check(ctx, guardrails.Subject{
			Phase: guardrails.PhaseToolResponse, AgentID: agentID(caller.agent), AgentName: agentName(caller.agent),
			Tool: c.ToolName, Server: c.ServerName, JSON: json.RawMessage(raw),
		})
		redacted := resultCheck.Raw
		if len(redacted) == 0 {
			redacted = raw
		}
		out.Decision = DecisionAllowed
		ev.findings = append(ev.findings, resultCheck.Findings...)
		if resultCheck.Action == guardrails.ActionBlock {
			out.Decision = DecisionBlocked
			message := "Blocked by gateway guardrail: " + resultCheck.BlockReason + "."
			ev.resultPreview = message
			g.record(ctx, ev, out.Decision, start)
			return textResult(message, true), out, nil
		}
		ev.resultPreview = resultText(redacted)
		g.record(ctx, ev, out.Decision, start)
		return redacted, out, nil

	default: // write, destructive and anything unexpected need a human.
		effect, generic := RenderEffect(c.Rule.EffectTemplate, c.UpstreamTool, c.ServerName, parsed)
		p, created, limited, err := g.propose(ctx, caller.agent, c, args, effect, generic)
		if limited != nil {
			return g.refuseRate(ctx, ev, out, limited, start)
		}
		if err != nil {
			out.Decision = DecisionError
			ev.resultPreview = "could not create proposal"
			g.record(ctx, ev, out.Decision, start)
			g.warn("failed to create proposal", "tool", c.ToolName, "error", err)
			return nil, out, errors.New("Gateway could not create an approval proposal; the tool was not run")
		}
		if created {
			g.audit(ctx, audit.EventProposalCreated, c.UserID, p)
		}
		out.Decision, out.Proposal = DecisionProposal, p
		ev.proposalID = &p.ID
		g.record(ctx, ev, out.Decision, start)
		result, err := proposalResult(p)
		return result, out, err
	}
}

// Deny records a call that never reached policy evaluation (unknown or
// disabled tool). It returns a *RateLimitError when an agent limit applies.
func (g *Gate) Deny(ctx context.Context, c Call, reason string) error {
	start := time.Now()
	c.Rule.Risk = RiskBlocked
	ev := event{Call: c, client: ClientFrom(ctx), resultPreview: reason}
	if args, _, err := CanonicalArgs(c.Arguments); err == nil {
		check := g.Guardrails.Check(ctx, guardrails.Subject{
			Phase: guardrails.PhaseToolRequest, Tool: c.ToolName, Server: c.ServerName, JSON: json.RawMessage(args),
		})
		ev.findings = check.Findings
		ev.argsPreview = argsPreview(args, hasKind(ev.findings, findingSecret))
	}
	caller, err := g.identify(ctx, c)
	if err != nil {
		g.warn("failed to verify caller", "tool", c.ToolName, "error", err)
	}
	ev.setAgent(caller.agent)
	switch {
	case caller.denied != "":
		ev.findings = append(ev.findings, policyFinding(caller.denied))
	case caller.agent != nil && !caller.agent.AllowsTool(c.ToolName):
		ev.findings = append(ev.findings, policyFinding(caller.agent.PolicyViolation(c.ToolName, c.Rule.Risk)))
	case caller.agent != nil:
		limited, err := g.admitCall(ctx, caller.agent)
		if err != nil {
			g.warn("failed to check agent limits", "tool", c.ToolName, "error", err)
		}
		if limited != nil {
			_, _, err := g.refuseRate(ctx, ev, Outcome{Risk: RiskBlocked}, limited, start)
			return err
		}
	}
	g.record(ctx, ev, DecisionBlocked, start)
	return nil
}

// Refuse records a call the agent API turns down without running it or creating
// a proposal (a direct write, for one), and charges it to the agent's limits.
func (g *Gate) Refuse(ctx context.Context, c Call, reason string) error {
	start := time.Now()
	ev := event{Call: c, client: ClientFrom(ctx), resultPreview: reason}
	if args, _, err := CanonicalArgs(c.Arguments); err == nil {
		check := g.Guardrails.Check(ctx, guardrails.Subject{
			Phase: guardrails.PhaseToolRequest, Tool: c.ToolName, Server: c.ServerName, JSON: json.RawMessage(args),
		})
		ev.findings = check.Findings
		ev.argsPreview = argsPreview(args, hasKind(ev.findings, findingSecret))
	}
	caller, err := g.identify(ctx, c)
	if err != nil {
		return err
	}
	ev.setAgent(caller.agent)
	ev.findings = append(ev.findings, policyFinding(reason))
	if _, parsed, err := CanonicalArgs(c.Arguments); err == nil && caller.denied == "" {
		d, err := g.accessDecision(ctx, caller.agent, c, parsed)
		if err != nil {
			return err
		}
		ev.policy = &d
	}
	if caller.denied == "" {
		limited, err := g.admitCall(ctx, caller.agent)
		if err != nil {
			return err
		}
		if limited != nil {
			_, _, err := g.refuseRate(ctx, ev, Outcome{Risk: c.Rule.Risk}, limited, start)
			return err
		}
	}
	g.record(ctx, ev, DecisionBlocked, start)
	return nil
}

func policyPhrase(violation string) string {
	switch {
	case strings.HasPrefix(violation, "exceeds"):
		return violation
	case strings.Contains(violation, "granted"):
		return "is not in the granted tools"
	}
	return "is not in the agent's allowed tools"
}

func (g *Gate) refuseRate(ctx context.Context, ev event, out Outcome, limited *RateLimitError, start time.Time) (json.RawMessage, Outcome, error) {
	out.Decision = DecisionRateLimited
	ev.findings = append(ev.findings, policyFinding(limited.Message))
	ev.resultPreview = limited.Message
	g.record(ctx, ev, out.Decision, start)
	return nil, out, limited
}

// propose creates (or finds) the proposal for a call, within the agent's daily
// proposal budget. A repeat of a pending proposal costs nothing.
func (g *Gate) propose(ctx context.Context, a *agents.Agent, c Call, args json.RawMessage, effect string, generic bool) (p *Proposal, created bool, limited *RateLimitError, err error) {
	var agentID, grantID *string
	if a != nil {
		agentID = &a.ID
		if a.GrantID != "" {
			grantID = &a.GrantID
		}
	}
	create := func() error {
		p, created, err = g.createProposal(ctx, c, agentID, grantID, args, effect, generic)
		return err
	}
	if a == nil {
		err = create()
		return p, created, nil, err
	}
	if p, err = g.pendingProposal(ctx, dedupeKey(c, agentID, grantID, args)); !errors.Is(err, ErrNotFound) {
		return p, false, nil, err
	}
	exceeded, err := agents.SharedLimiter.WithProposalSlot(ctx, g.DB, a, create)
	if exceeded != nil {
		return nil, false, &RateLimitError{Message: exceeded.Message, RetryAfter: exceeded.RetryAfter}, nil
	}
	return p, created, nil, err
}

// Execute runs a claimed (approved) proposal and stores the outcome. It
// detaches from ctx cancellation: once approved, a closed browser tab must not
// leave the proposal half done.
func (g *Gate) Execute(ctx context.Context, p *Proposal, invoke Invoker) (*Proposal, error) {
	if p.State != StateApproved {
		return nil, ErrNotPending
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	start := time.Now()
	ev := event{
		Call: Call{
			UserID: p.UserID, ProfileID: p.ProfileID, ToolName: p.ToolName,
			UpstreamTool: p.UpstreamTool, ServerID: p.ServerID, Rule: Rule{Risk: p.Risk},
		},
		proposalID: &p.ID,
		agentID:    p.AgentID,
		client:     "session",
	}
	if p.AgentName != nil {
		ev.agentName = *p.AgentName
	}
	// The execution is a child of the proposal's span, not of the request that
	// approved it.
	if p.TraceID != nil && p.SpanID != "" {
		ev.span = tracectx.Span{TraceID: *p.TraceID, SpanID: p.SpanID, Sampled: true}.Child()
		ctx = tracectx.With(ctx, ev.span)
	}
	_ = g.DB.QueryRow(ctx,
		`SELECT COALESCE(client, 'session') FROM gateway_events WHERE proposal_id = $1 ORDER BY id LIMIT 1`,
		p.ID).Scan(&ev.client)

	var (
		result    json.RawMessage
		errorText *string
		state     = StateExecuted
		decision  = DecisionExecuted
	)
	args, _, err := CanonicalArgs(p.Arguments)
	if err == nil {
		ev.argsPreview = argsPreview(args, false)
		var raw json.RawMessage
		raw, err = invoke(ctx, args)
		if err == nil {
			resultCheck := g.Guardrails.Check(ctx, guardrails.Subject{
				Phase: guardrails.PhaseToolResponse, Tool: p.ToolName, JSON: json.RawMessage(raw),
			})
			result = resultCheck.Raw
			if len(result) == 0 {
				result = raw
			}
			ev.findings = append(ev.findings, resultCheck.Findings...)
			if resultCheck.Action == guardrails.ActionBlock {
				message := "Blocked by gateway guardrail: " + resultCheck.BlockReason + "."
				state, decision = StateFailed, DecisionError
				ev.resultPreview = message
				errorText = &message
				result = textResult(message, true)
			} else {
				ev.resultPreview = resultText(result)
				if isErrorResult(result) {
					state, decision = StateFailed, DecisionError
					errorText = &ev.resultPreview
				}
			}
		}
	}
	if err != nil {
		state, decision = StateFailed, DecisionError
		message, findings := redactText(err.Error())
		ev.findings = findings
		ev.resultPreview = message
		errorText = &message
	}

	finish := func(result json.RawMessage, errorText *string) (*Proposal, error) {
		var stored any
		if len(result) > 0 {
			stored = string(result)
		}
		return g.scanProposal(g.DB.QueryRow(ctx, `
			UPDATE proposals SET state = $2, result = $3, error = $4, executed_at = now()
			 WHERE id = $1 AND state = 'approved' RETURNING `+proposalColumns,
			p.ID, state, stored, errorText))
	}
	done, err := finish(result, errorText)
	if err != nil {
		// jsonb rejects some payloads (e.g. NUL); keep the state truthful.
		g.warn("failed to store proposal result", "proposal_id", p.ID, "error", err)
		done, err = finish(nil, ptr("The tool ran but its result could not be stored"))
	}
	g.record(ctx, ev, decision, start)
	if err != nil {
		return nil, err
	}
	decider := p.UserID
	_ = g.DB.QueryRow(ctx, `SELECT decided_by::text FROM proposals WHERE id = $1`, p.ID).Scan(&decider)
	g.audit(ctx, audit.EventProposalExecuted, decider, done)
	g.emit(ctx, done)
	return done, nil
}

func ptr(s string) *string { return &s }

type event struct {
	Call
	client        string
	agentID       *string
	agentName     string // for the exported span
	proposalID    *string
	findings      []guard.Finding
	argsPreview   json.RawMessage
	resultPreview string
	span          tracectx.Span // zero: the span of the context, if any
	policy        *policy.Decision
}

func (ev *event) setAgent(a *agents.Agent) {
	if a != nil {
		ev.agentID, ev.agentName = &a.ID, a.Name
	}
}

// record writes a gateway event. Failures are logged, never returned.
func (g *Gate) record(ctx context.Context, ev event, decision string, start time.Time) {
	ctx = context.WithoutCancel(ctx)
	findings := ev.findings
	if findings == nil {
		findings = []guard.Finding{}
	}
	findingsJSON, err := json.Marshal(findings)
	if err != nil {
		findingsJSON = []byte("[]")
	}
	client := ev.client
	if client == "" {
		client = "session"
	}
	var serverID any
	if ev.ServerID != "" {
		serverID = ev.ServerID
	}
	risk := ev.Rule.Risk
	if risk == "" {
		risk = RiskWrite
	}
	span := ev.span
	if span.TraceID == "" {
		span, _ = tracectx.From(ctx)
	}
	policyID, policyName, policyEffect, policyAudit, policyMatched := policyColumns(ev.policy)
	insert := func(args, preview any) error {
		_, err := g.DB.Exec(ctx, `
			INSERT INTO gateway_events (profile_id, user_id, client, tool_name, server_id, risk, decision,
			                            proposal_id, latency_ms, findings, args_preview, result_preview, agent_id,
			                            trace_id, span_id, parent_span_id,
			                            policy_id, policy_name, policy_effect, policy_audit, policy_matched)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13,
			        NULLIF($14, ''), NULLIF($15, ''), NULLIF($16, ''), $17, $18, $19, $20, $21)`,
			ev.ProfileID, ev.UserID, client, ev.ToolName, serverID, risk, decision,
			ev.proposalID, time.Since(start).Milliseconds(), string(findingsJSON), args, preview, ev.agentID,
			span.TraceID, span.SpanID, span.ParentSpanID,
			policyID, policyName, policyEffect, policyAudit, policyMatched)
		return err
	}
	var args, preview any
	if len(ev.argsPreview) > 0 {
		args = string(ev.argsPreview)
	}
	if ev.resultPreview != "" {
		preview = truncate(strings.ReplaceAll(ev.resultPreview, "\x00", ""), maxResultPreview)
	}
	if err := insert(args, preview); err != nil {
		if err = insert(nil, nil); err != nil {
			g.warn("failed to record gateway event", "tool", ev.ToolName, "error", err)
		}
	}
	exportEvent(ctx, ev, span, decision, risk, start)
}

func hasKind(findings []guard.Finding, kind string) bool {
	for _, f := range findings {
		if f.Kind == kind {
			return true
		}
	}
	return false
}

// redactText runs a bare string through the result guardrails and returns the
// redacted string (the last text part; notices are prepended before it).
func redactText(text string) (string, []guard.Finding) {
	raw, findings := guard.InspectResult(textResult(text, false))
	var result toolResult
	if json.Unmarshal(raw, &result) != nil || len(result.Content) == 0 {
		return "[unavailable]", findings
	}
	return result.Content[len(result.Content)-1].Text, findings
}

// argsPreview is the redacted form of the arguments kept in the event log.
func argsPreview(args json.RawMessage, secret bool) json.RawMessage {
	if secret {
		return json.RawMessage(`{"redacted":"arguments contain a secret"}`)
	}
	redacted, _ := redactText(string(args))
	if len(redacted) <= maxArgsPreview && json.Valid([]byte(redacted)) {
		return json.RawMessage(redacted)
	}
	out, err := encodeJSON(truncate(redacted, maxArgsPreview))
	if err != nil {
		return nil
	}
	return out
}

type contentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content           []contentPart  `json:"content"`
	IsError           bool           `json:"isError"`
	StructuredContent map[string]any `json:"structuredContent,omitempty"`
}

func textResult(text string, isError bool) json.RawMessage {
	raw, _ := json.Marshal(toolResult{Content: []contentPart{{Type: "text", Text: text}}, IsError: isError})
	return raw
}

func proposalResult(p *Proposal) (json.RawMessage, error) {
	text := fmt.Sprintf("Approval required (risk: %s). Effect: %s. A human must approve at %s (proposal %s, expires %s). Do not retry; you will not be able to approve this yourself.",
		p.Risk, strings.TrimRight(p.Effect, "."), p.ApprovalURL, p.ID, p.ExpiresAt)
	return json.Marshal(toolResult{
		Content:           []contentPart{{Type: "text", Text: text}},
		StructuredContent: map[string]any{"proposal": p},
	})
}

func isErrorResult(raw json.RawMessage) bool {
	var r struct {
		IsError bool `json:"isError"`
	}
	return json.Unmarshal(raw, &r) == nil && r.IsError
}

func resultText(raw json.RawMessage) string {
	var r toolResult
	if json.Unmarshal(raw, &r) == nil {
		parts := []string{}
		for _, c := range r.Content {
			if c.Type == "text" {
				parts = append(parts, c.Text)
			}
		}
		if len(parts) > 0 {
			return truncate(strings.Join(parts, "\n"), maxResultPreview)
		}
	}
	return truncate(string(raw), maxResultPreview)
}
