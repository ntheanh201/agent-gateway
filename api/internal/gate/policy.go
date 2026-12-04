package gate

import (
	"context"
	"encoding/json"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/policy"
	"mcp-relay/api/internal/tracectx"
)

// accessDecision asks the access policies about one call (agent may be nil).
func (g *Gate) accessDecision(ctx context.Context, a *agents.Agent, c Call, args map[string]any) (policy.Decision, error) {
	call := policy.Call{
		Kind: policy.KindTool, UserID: c.UserID, ProfileID: c.ProfileID,
		ToolName: c.ToolName, ServerID: c.ServerID, Risk: c.Rule.Risk, Args: args,
	}
	if a != nil {
		call.AgentID = a.ID
	}
	if span, ok := tracectx.From(ctx); ok {
		call.TraceID = span.TraceID
	}
	return g.Policies.Check(ctx, call)
}

// RequiresApproval reports whether a policy turns this call into a proposal,
// whatever its risk. Nothing is recorded.
func (g *Gate) RequiresApproval(ctx context.Context, c Call) (bool, error) {
	caller, err := g.identify(ctx, c)
	if err != nil {
		return false, err
	}
	_, args, err := CanonicalArgs(c.Arguments)
	if err != nil {
		return false, nil // the call itself reports it
	}
	d, err := g.accessDecision(ctx, caller.agent, c, args)
	return d.Effect == policy.RequireApproval, err
}

// policyBlock says why a policy now forbids running an approved proposal, or "".
// request.ip is empty here: the request at hand is the approver's.
func (g *Gate) policyBlock(ctx context.Context, p *Proposal, risk string) (string, error) {
	_, args, err := CanonicalArgs(p.Arguments)
	if err != nil {
		return "", err
	}
	call := policy.Call{
		Kind: policy.KindTool, UserID: p.UserID, ProfileID: p.ProfileID,
		ToolName: p.ToolName, ServerID: p.ServerID, Risk: risk, Args: args,
	}
	if p.AgentID != nil {
		call.AgentID = *p.AgentID
	}
	if p.TraceID != nil {
		call.TraceID = *p.TraceID
	}
	d, err := g.Policies.Check(policy.WithoutIP(ctx), call)
	if err != nil || d.Effect != policy.Deny {
		return "", err
	}
	return d.Reason, nil
}

// policyColumns are the values stored on a gateway event for a decision.
func policyColumns(d *policy.Decision) (id, name, effect, audit, matched any) {
	if d == nil {
		return
	}
	if d.Decided() {
		effect = string(d.Effect)
		if d.PolicyID != "" {
			id, name = d.PolicyID, d.PolicyName
		}
	}
	if len(d.AuditOnly) > 0 {
		if raw, err := json.Marshal(d.AuditOnly); err == nil {
			audit = string(raw)
		}
	}
	if len(d.Matched) > 0 {
		if raw, err := json.Marshal(d.Matched); err == nil {
			matched = string(raw)
		}
	}
	return
}
