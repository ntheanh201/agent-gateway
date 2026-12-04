package a2aproxy

import (
	"context"
	"encoding/json"
	"strings"

	"mcp-relay/api/internal/policy"
)

// maxPolicyText bounds args.text, the text a condition sees.
const maxPolicyText = 64 << 10

// evaluate asks the access policies whether this call may be forwarded. A2A has
// no proposals, so a call that requires approval is refused.
func (h *Handler) evaluate(ctx context.Context, c *call) (string, error) {
	d, err := policy.New(h.DB).Check(ctx, policy.Call{
		Kind: policy.KindA2A, AgentID: c.key.Agent.ID, ProfileID: c.key.Agent.ProfileID, TargetID: c.target.ID,
		Method: c.method, Args: policyArgs(c.params), TraceID: c.span.TraceID,
	})
	if err != nil {
		return "", err
	}
	c.policy = &d
	switch d.Effect {
	case policy.Deny:
		return d.Reason, nil
	case policy.RequireApproval:
		return d.Reason + ", which A2A calls cannot wait for", nil
	}
	return "", nil
}

// policyArgs is args for an A2A call: the message text, the metadata of the
// request and of its message (the message wins) and the whole params.
func policyArgs(params map[string]any) map[string]any {
	message, _ := params["message"].(map[string]any)
	metadata := map[string]any{}
	for _, source := range []map[string]any{params, message} {
		if m, ok := source["metadata"].(map[string]any); ok {
			for k, v := range m {
				metadata[k] = v
			}
		}
	}
	var text []string
	parts, _ := message["parts"].([]any)
	for _, item := range parts {
		part, _ := item.(map[string]any)
		if s, ok := part["text"].(string); ok {
			text = append(text, s)
		}
	}
	joined := strings.Join(text, "\n")
	if len(joined) > maxPolicyText {
		joined = strings.ToValidUTF8(joined[:maxPolicyText], "")
	}
	if params == nil {
		params = map[string]any{}
	}
	return map[string]any{"text": joined, "metadata": metadata, "params": params}
}

// policyColumns are the values stored on an A2A call for its decision.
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
