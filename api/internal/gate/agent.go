package gate

import (
	"context"
	"fmt"
	"time"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/guard"
)

const (
	findingPolicy = "policy"

	killSwitchReason = "gateway kill switch is on"
)

// RateLimitError means an agent limit refused the call; nothing was run.
type RateLimitError struct {
	Message    string
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string { return e.Message }

// RetryAfterSeconds is the value of the Retry-After header.
func (e *RateLimitError) RetryAfterSeconds() int {
	return max(1, int((e.RetryAfter+time.Second-1)/time.Second))
}

// admission says who is calling and whether anything stops them before the tool
// is even looked at.
type admission struct {
	agent  *agents.Agent
	denied string // reason, or ""
}

// identify applies, in order: the kill switch (everyone), the caller's agent and
// its status and profile, and require_registered_agents for MCP callers. The
// endpoint checks the latter two as well; repeating them here covers streams
// that stay open while an operator changes something.
func (g *Gate) identify(ctx context.Context, c Call) (admission, error) {
	var a admission
	caller, fromMCP := agents.CallerFrom(ctx)
	var denial *agents.Denial
	if fromMCP {
		var err error
		a.agent, denial, err = agents.Resolve(ctx, g.DB, caller, c.UserID, c.ProfileID)
		if err != nil {
			return a, err
		}
	}
	settings, err := agents.LoadSettings(ctx, g.DB)
	if err != nil {
		return a, err
	}
	switch {
	case settings.KillSwitch:
		a.denied = killSwitchReason
	case denial != nil:
		a.denied = denial.Message
	case a.agent == nil && fromMCP && settings.RequireRegisteredAgents:
		a.denied = agents.UnregisteredDenial().Message
	case a.agent != nil:
		if err := agents.Touch(ctx, g.DB, a.agent.ID); err != nil {
			g.warn("failed to update agent last use", "agent_id", a.agent.ID, "error", err)
		}
	}
	return a, nil
}

func policyFinding(detail string) guard.Finding {
	return guard.Finding{Kind: findingPolicy, Detail: detail, Count: 1}
}

func agentID(a *agents.Agent) string {
	if a == nil {
		return ""
	}
	return a.ID
}

func agentName(a *agents.Agent) string {
	if a == nil {
		return ""
	}
	return a.Name
}

// admitCall charges the call against the agent's rate limits.
func (g *Gate) admitCall(ctx context.Context, a *agents.Agent) (*RateLimitError, error) {
	if a == nil {
		return nil, nil
	}
	exceeded, err := agents.SharedLimiter.AdmitCall(ctx, g.DB, a)
	if err != nil || exceeded == nil {
		return nil, err
	}
	return &RateLimitError{Message: exceeded.Message, RetryAfter: exceeded.RetryAfter}, nil
}

// ExecutionBlock says why an approved proposal must not run now, or "": the
// kill switch, or its agent having lost the right to make this call. risk is the
// tool's current risk. The user's Grant is checked separately by GrantBlock: a
// proposal whose grant ended fails, it does not stay pending.
func (g *Gate) ExecutionBlock(ctx context.Context, p *Proposal, risk string) (string, error) {
	reason, err := g.callerBlock(ctx, p, risk)
	if err != nil || reason != "" {
		return reason, err
	}
	// A deny added since the proposal was created also stops it.
	return g.policyBlock(ctx, p, risk)
}

// callerBlock is the kill switch and the agent's own rights.
func (g *Gate) callerBlock(ctx context.Context, p *Proposal, risk string) (string, error) {
	settings, err := agents.LoadSettings(ctx, g.DB)
	if err != nil {
		return "", err
	}
	if settings.KillSwitch {
		return killSwitchReason, nil
	}
	if p.AgentID == nil {
		return "", nil
	}
	a, err := agents.Load(ctx, g.DB, *p.AgentID)
	if err != nil {
		return "", err
	}
	switch {
	case a == nil:
		return "the agent no longer exists", nil
	case a.Status != agents.StatusActive:
		return "agent is " + a.Status, nil
	case a.Audience == agents.AudienceOwner && (a.OwnerID != p.UserID || a.ProfileID != p.ProfileID):
		return "agent is not allowed to use this profile", nil
	}
	if violation := a.PolicyViolation(p.ToolName, risk); violation != "" {
		return fmt.Sprintf("agent may no longer call this tool: %s", violation), nil
	}
	return "", nil
}

// GrantBlock says why the Grant behind a proposal no longer allows running it,
// or "" (AAP §10.3.4). Proposals of agents that act for their owner need none.
func (g *Gate) GrantBlock(ctx context.Context, p *Proposal, risk string) (string, error) {
	if p.AgentID == nil {
		return "", nil
	}
	a, err := agents.Load(ctx, g.DB, *p.AgentID)
	if err != nil || a == nil || (a.Audience == agents.AudienceOwner && p.GrantID == nil) {
		return "", err // ExecutionBlock covers these
	}
	if p.GrantID == nil || a.Audience != agents.AudienceUsers {
		return "grant revoked", nil
	}
	grant, reason, err := agents.GrantEndedReason(ctx, g.DB, *p.GrantID, a.ID, p.UserID, p.ProfileID)
	if err != nil || reason != "" {
		return reason, err
	}
	if violation := agents.Effective(a, grant).PolicyViolation(p.ToolName, risk); violation != "" {
		return "grant no longer allows this tool: " + violation, nil
	}
	return "", nil
}
