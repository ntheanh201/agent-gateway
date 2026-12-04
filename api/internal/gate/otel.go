package gate

// OpenTelemetry export of the gate's records. Attribute names follow the OTel
// GenAI and MCP semantic conventions; what they do not cover is under
// "agent_gateway.". Arguments and results are never exported.

import (
	"context"
	"slices"
	"time"

	"mcp-relay/api/internal/otelx"
	"mcp-relay/api/internal/tracectx"
)

// exportEvent exports one gateway event as a finished span.
func exportEvent(ctx context.Context, ev event, span tracectx.Span, decision, risk string, start time.Time) {
	if !otelx.Enabled() {
		return
	}
	attrs := map[string]any{
		"gen_ai.operation.name":  "execute_tool",
		"gen_ai.tool.name":       ev.ToolName,
		"mcp.method.name":        "tools/call",
		"gen_ai.agent.name":      ev.agentName,
		"user.id":                ev.UserID,
		"agent_gateway.record":   "tool_call",
		"agent_gateway.decision": decision,
		"agent_gateway.risk":     risk,
		"agent_gateway.client":   ev.client,

		"agent_gateway.profile.id":    ev.ProfileID,
		"agent_gateway.server.name":   ev.ServerName,
		"agent_gateway.upstream_tool": ev.UpstreamTool,
	}
	if ev.agentID != nil {
		attrs["gen_ai.agent.id"] = *ev.agentID
	}
	if ev.proposalID != nil {
		attrs["agent_gateway.proposal.id"] = *ev.proposalID
		if ev.span.TraceID != "" { // set by Execute
			attrs["agent_gateway.record"] = "execution"
		}
	}
	kinds := []string{}
	for _, f := range ev.findings {
		if !slices.Contains(kinds, f.Kind) {
			kinds = append(kinds, f.Kind)
		}
	}
	attrs["agent_gateway.finding.kinds"] = kinds
	status := otelx.StatusOK
	switch decision {
	case DecisionError:
		status, attrs["error.type"] = otelx.StatusError, "tool_error"
	case DecisionBlocked, DecisionRateLimited:
		status, attrs["error.type"] = otelx.StatusError, decision
	}
	otelx.Emit(ctx, otelx.Span{
		TraceID: span.TraceID, SpanID: span.SpanID, ParentSpanID: span.ParentSpanID,
		Name: "tools/call " + ev.ToolName, Kind: otelx.KindServer,
		Start: start, End: time.Now(), Status: status, Attrs: attrs,
	})
}

func proposalAttrs(p *Proposal, record string) map[string]any {
	attrs := map[string]any{
		"gen_ai.tool.name":             p.ToolName,
		"mcp.method.name":              "tools/call",
		"user.id":                      p.ActingUser.ID,
		"agent_gateway.record":         record,
		"agent_gateway.risk":           p.Risk,
		"agent_gateway.proposal.id":    p.ID,
		"agent_gateway.proposal.state": p.State,
		"agent_gateway.profile.id":     p.ProfileID,
		"agent_gateway.upstream_tool":  p.UpstreamTool,
	}
	if p.AgentID != nil {
		attrs["gen_ai.agent.id"] = *p.AgentID
	}
	if p.AgentName != nil {
		attrs["gen_ai.agent.name"] = *p.AgentName
	}
	return attrs
}

// exportProposal exports the creation of a proposal. The span ends at once: the
// wait for a human is the approval span below it.
func exportProposal(ctx context.Context, p *Proposal, span tracectx.Span, start time.Time) {
	if !otelx.Enabled() {
		return
	}
	otelx.Emit(ctx, otelx.Span{
		TraceID: span.TraceID, SpanID: span.SpanID, ParentSpanID: span.ParentSpanID,
		Name: "proposal " + p.ToolName, Kind: otelx.KindInternal,
		Start: start, End: time.Now(), Status: otelx.StatusOK, Attrs: proposalAttrs(p, "proposal"),
	})
}

// exportDecision exports a human's approval or rejection, from the creation of
// the proposal to the decision. Expiry has no span.
func (g *Gate) exportDecision(ctx context.Context, p *Proposal, deciderID, spanID string) {
	if !otelx.Enabled() || p.TraceID == nil {
		return
	}
	var created, decided time.Time
	if err := g.DB.QueryRow(context.WithoutCancel(ctx),
		`SELECT created_at, decided_at FROM proposals WHERE id = $1`, p.ID).Scan(&created, &decided); err != nil {
		g.warn("failed to export the approval span", "proposal_id", p.ID, "error", err)
		return
	}
	attrs := proposalAttrs(p, "approval")
	attrs["agent_gateway.decision"] = p.State
	attrs["agent_gateway.approver.id"] = deciderID
	otelx.Emit(ctx, otelx.Span{
		TraceID: *p.TraceID, SpanID: spanID, ParentSpanID: p.SpanID,
		Name: "approval " + p.ToolName, Kind: otelx.KindInternal,
		Start: created, End: decided, Status: otelx.StatusOK, Attrs: attrs,
	})
}
