package a2aproxy

// OpenTelemetry export of A2A calls, with the OTel GenAI attribute names; what
// they do not cover is under "agent_gateway.". Message content is never
// exported.

import (
	"context"
	"slices"
	"time"

	"mcp-relay/api/internal/otelx"
)

// export exports the finished call as a span. The target gets this span's id in
// traceparent, so its own spans become children of it.
func export(ctx context.Context, c *call, decision string) {
	if !otelx.Enabled() {
		return
	}
	attrs := map[string]any{
		"agent_gateway.record":            "a2a_call",
		"agent_gateway.decision":          decision,
		"agent_gateway.a2a.method":        c.method,
		"agent_gateway.a2a.task.id":       c.taskID,
		"agent_gateway.a2a.task.state":    c.state,
		"agent_gateway.caller.agent.id":   c.key.Agent.ID,
		"agent_gateway.caller.agent.name": c.key.Agent.Name,
		"gen_ai.conversation.id":          c.contextID,
	}
	// gen_ai.agent.* describe the invoked agent.
	name, targetName := "a2a "+c.method, ""
	if c.target != nil {
		targetName = c.target.Name
		attrs["gen_ai.agent.id"], attrs["gen_ai.agent.name"] = c.target.ID, c.target.Name
	}
	if c.op == opSend || c.op == opStream {
		attrs["gen_ai.operation.name"] = "invoke_agent"
		name = "invoke_agent " + targetName
	}
	kinds := []string{}
	for _, f := range c.findings {
		if !slices.Contains(kinds, f.Kind) {
			kinds = append(kinds, f.Kind)
		}
	}
	attrs["agent_gateway.finding.kinds"] = kinds
	status := otelx.StatusOK
	if decision != "allowed" {
		status, attrs["error.type"] = otelx.StatusError, decision
	}
	otelx.Emit(ctx, otelx.Span{
		TraceID: c.span.TraceID, SpanID: c.span.SpanID, ParentSpanID: c.span.ParentSpanID,
		Name: name, Kind: otelx.KindClient,
		Start: c.started, End: time.Now(), Status: status, Attrs: attrs,
	})
}
