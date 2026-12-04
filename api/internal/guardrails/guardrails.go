// Package guardrails runs every guardrail a tool call or A2A message passes:
// the built-in guard (package guard: PII/secret redaction, secret egress
// checks, prompt-injection detection) first, then any guardrail provider the
// admin has configured, in "order".
//
// A provider is one of
//
//   - kind "webhook": the gateway POSTs a JSON envelope (Envelope) to the
//     provider URL and applies the JSON reply (Reply). Any non-2xx status, a
//     malformed reply or a timeout follows the provider's fail_mode: "open"
//     lets the traffic pass unchanged, "closed" blocks it.
//
//   - kind "openai_moderation": the gateway POSTs {"model": ..., "input":
//     <text>} to an OpenAI-compatible POST /v1/moderations endpoint (URL is
//     the full endpoint). Any flagged category is a hit; the category names
//     become the finding types.
//
// Providers are scoped with phases (tool_request, tool_response, a2a_request,
// a2a_response) and carry an action on hit (block, redact, flag) plus their
// own timeout. Findings are recorded on gateway events and a2a_calls next to
// the built-in ones; the provider's name prefixes each finding's detail.
//
// Webhook contract:
//
//	POST <url>
//	{"phase":"tool_response","agent":{"id":"…","name":"…"},
//	 "tool":"get_report","server":"ops-demo",
//	 "text":"first text part…","json":{…payload}}
//
// and the reply:
//
//	200 {"action":"block|redact|flag|allow",
//	     "text":"replacement text (action redact)",
//	     "json":{replacement payload (action redact, A2A phases)},
//	     "findings":[{"type":"sql_injection","detail":"…","score":0.9}]}
//
// An "allow" action (or no action at all) changes nothing; findings are still
// recorded. On "redact" the gateway uses the reply's text (tool phases: the
// result's last text part; A2A: the single text it was given) and json. On
// "block" the call is refused with the reason "Blocked by gateway guardrail:
// …". On "flag" the traffic passes unchanged and only the findings are
// recorded. The auth value is a bearer token ("Bearer …" or a bare token) or
// a header ("X-Api-Key: value"); it is stored sealed and never returned.
package guardrails

import (
	"context"
	"encoding/json"
	"log/slog"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/guard"
)

// Phase selects the traffic a provider inspects.
type Phase string

// Phases.
const (
	PhaseToolRequest  Phase = "tool_request"
	PhaseToolResponse Phase = "tool_response"
	PhaseA2ARequest   Phase = "a2a_request"
	PhaseA2AResponse  Phase = "a2a_response"
)

// Action is what a guardrail does about a hit.
type Action string

// Actions.
const (
	ActionAllow  Action = "allow"
	ActionFlag   Action = "flag"
	ActionRedact Action = "redact"
	ActionBlock  Action = "block"
)

// Provider kinds.
const (
	KindWebhook          = "webhook"
	KindOpenAIModeration = "openai_moderation"
)

// Fail modes.
const (
	FailOpen   = "open"
	FailClosed = "closed"
)

// Setting keys.
const (
	SettingInjection = "tool_result_injection" // "flag" (default) | "block"
)

// Finding is one guardrail hit, recorded on gateway events and a2a_calls.
type Finding = guard.Finding

// Subject is one inspected piece of traffic.
type Subject struct {
	Phase     Phase
	AgentID   string
	AgentName string
	Tool      string // tool name (tool phases); "" on A2A
	Server    string // server name (tool phases); "" on A2A
	Text      string // the main text (args JSON on requests, result text on responses)
	JSON      any    // the payload: args, CallToolResult, A2A params or A2A response
}

// Result is the chain's verdict on a Subject. Raw carries the rewritten
// CallToolResult of a tool_response redaction.
type Result struct {
	Action      Action
	BlockReason string          // set when Action is block
	Text        string          // the redacted main text
	JSON        any             // the redacted payload (A2A) or replacement (provider)
	Raw         json.RawMessage // the rewritten CallToolResult (tool phases)
	Findings    []Finding
}

// Chain runs the built-in guard and the configured providers. It is safe for
// concurrent use and works without a database (then only the built-in guard
// runs).
type Chain struct {
	DB     *database.DB
	Secret string // IRON_SECRET: provider credentials are sealed with it
	Log    *slog.Logger
	Client *httpClient // zero: a shared client; per-call timeouts come from the context
}

// New builds a chain.
func New(db *database.DB, secret string, log *slog.Logger) *Chain {
	return &Chain{DB: db, Secret: secret, Log: log}
}

// Check runs the built-in guard, then every enabled provider for the phase, in
// order. It never returns an error: provider failures follow the provider's
// fail_mode and surface as a block (closed) or as pass-through (open).
func (c *Chain) Check(ctx context.Context, s Subject) Result {
	res := Result{Action: ActionAllow, Findings: []Finding{}}
	switch s.Phase {
	case PhaseToolRequest:
		c.builtinToolRequest(s, &res)
	case PhaseToolResponse:
		c.builtinResult(s, &res)
		c.blockInjectionIfSet(ctx, &res)
	case PhaseA2ARequest:
		c.builtinA2ARequest(s, &res)
	case PhaseA2AResponse:
		c.builtinA2AResponse(s, &res)
	}
	if c == nil || c.DB == nil || res.Action == ActionBlock {
		return res
	}
	for _, p := range c.providers(ctx, s.Phase) {
		c.apply(ctx, p, s, &res)
	}
	return res
}

// builtinToolRequest is the egress DLP of outgoing tool arguments: a secret
// found in the arguments blocks the call (the message matches the previous
// wording exactly).
func (c *Chain) builtinToolRequest(s Subject, res *Result) {
	raw, ok := marshalArg(s.JSON)
	if !ok {
		return
	}
	findings := guard.InspectArgs(raw)
	res.Findings = append(res.Findings, findings...)
	if hasKind(findings, guard.KindSecret) {
		res.Action = ActionBlock
		res.BlockReason = "the arguments contain a secret. Remove it and do not send credentials to tools"
	}
}

// builtinResult is the ingress DLP of a CallToolResult: redaction plus the
// untrusted-data notice, exactly what guard.InspectResult produced before the
// chain existed.
func (c *Chain) builtinResult(s Subject, res *Result) {
	raw, ok := marshalArg(s.JSON)
	if !ok {
		return
	}
	out, findings := guard.InspectResult(raw)
	res.Findings = append(res.Findings, findings...)
	res.Raw = out
	res.Text = resultText(out)
	if len(findings) > 0 {
		res.Action = ActionRedact
	}
}

// blockInjectionIfSet upgrades a redaction caused by a prompt injection to a
// block when the tool_result_injection setting is "block".
func (c *Chain) blockInjectionIfSet(ctx context.Context, res *Result) {
	if res.Action != ActionRedact || !hasKind(res.Findings, guard.KindInjection) {
		return
	}
	if c.injectionSetting(ctx) != "block" {
		return
	}
	res.Action = ActionBlock
	res.BlockReason = "the tool result contains a prompt injection"
}

// builtinA2ARequest is what the A2A proxy did inline: secrets block the call,
// injection signals are recorded only (agents send each other instructions),
// and the other findings (PII) are recorded when there is no secret.
func (c *Chain) builtinA2ARequest(s Subject, res *Result) {
	params, ok := s.JSON.(map[string]any)
	if !ok {
		return
	}
	raw, ok := marshalArg(params)
	if !ok {
		return
	}
	secrets := guard.InspectArgs(raw)
	copied := inspectA2A(params)
	kept := make([]Finding, 0, len(copied)+len(secrets))
	for _, f := range copied {
		if f.Kind == guard.KindInjection || (len(secrets) == 0 && f.Kind != guard.KindSecret) {
			kept = append(kept, f)
		}
	}
	res.Findings = append(res.Findings, secrets...)
	res.Findings = append(res.Findings, kept...)
	if len(secrets) > 0 {
		res.Action = ActionBlock
		res.BlockReason = "the message contains a secret: " + secrets[0].Detail
	}
}

// builtinA2AResponse redacts an A2A payload in place (message/artifact parts
// and error messages); the caller forwards the mutated object.
func (c *Chain) builtinA2AResponse(s Subject, res *Result) {
	if obj, ok := s.JSON.(map[string]any); ok {
		findings := []Finding{}
		redactA2A(obj, &findings)
		res.Findings = append(res.Findings, findings...)
		if len(findings) > 0 {
			res.Action = ActionRedact
		}
		return
	}
	if s.Text != "" {
		res.Text = redactA2AText(s.Text, &res.Findings)
		if len(res.Findings) > 0 {
			res.Action = ActionRedact
		}
	}
}

// apply runs one provider over the subject and merges its verdict into res.
func (c *Chain) apply(ctx context.Context, p providerRow, s Subject, res *Result) {
	acted, text, value, findings, err := c.call(ctx, p, s)
	if err != nil {
		if p.FailMode != FailClosed {
			c.warn("guardrail provider failed open", "provider", p.Name, "error", err)
			return
		}
		c.warn("guardrail provider failed closed", "provider", p.Name, "error", err)
		res.Action = strongest(res.Action, ActionBlock)
		res.BlockReason = p.Name + " is unavailable (" + err.Error() + ")"
		res.Findings = append(res.Findings, Finding{
			Kind: "provider_error", Detail: p.Name + ": " + err.Error(), Count: 1,
		})
		return
	}
	res.Findings = append(res.Findings, findings...)
	if !acted || len(findings) == 0 {
		return
	}
	switch p.Action {
	case ActionBlock:
		if strongest(res.Action, ActionBlock) == ActionBlock && res.Action != ActionBlock {
			res.BlockReason = firstDetail(findings, p.Name+" blocked the traffic")
		}
		res.Action = ActionBlock
	case ActionRedact:
		res.Action = strongest(res.Action, ActionRedact)
		if text != "" {
			res.Text = text
			if len(res.Raw) > 0 {
				res.Raw = withLastText(res.Raw, text)
			}
		}
		if value != nil {
			res.JSON = value
		}
	case ActionFlag:
		res.Action = strongest(res.Action, ActionFlag)
	}
}
