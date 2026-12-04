package guardrails

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"mcp-relay/api/internal/guard"
	"mcp-relay/api/internal/security"
)

// httpClient aliases http.Client so the Chain field stays settable from tests
// without importing net/http in every file of the package.
type httpClient = http.Client

// providerRow is one row of guardrail_providers.
type providerRow struct {
	ID        string
	Name      string
	Kind      string
	URL       string
	AuthEnc   []byte // sealed auth (bearer token or header value); nil when none
	Phases    []string
	Action    Action
	TimeoutMS int
	FailMode  string
}

// Envelope is the JSON body POSTed to a webhook provider.
type Envelope struct {
	Phase  string         `json:"phase"`
	Agent  map[string]any `json:"agent"`
	Tool   string         `json:"tool,omitempty"`
	Server string         `json:"server,omitempty"`
	Text   string         `json:"text,omitempty"`
	JSON   any            `json:"json,omitempty"`
}

// typedFinding is a provider finding as the webhook contract spells it.
type typedFinding struct {
	Type   string  `json:"type"`
	Detail string  `json:"detail,omitempty"`
	Score  float64 `json:"score,omitempty"`
	Count  int     `json:"count,omitempty"`
}

// Reply is the JSON body a webhook provider answers with.
type Reply struct {
	Action   string          `json:"action"`
	Text     string          `json:"text,omitempty"`
	JSON     json.RawMessage `json:"json,omitempty"`
	Findings []typedFinding  `json:"findings,omitempty"`
}

// moderationReply is the OpenAI /v1/moderations response shape.
type moderationReply struct {
	Results []struct {
		Flagged    bool               `json:"flagged"`
		Categories map[string]bool    `json:"categories"`
		Scores     map[string]float64 `json:"category_scores"`
	} `json:"results"`
}

// call invokes one provider and normalises its answer.
func (c *Chain) call(ctx context.Context, p providerRow, s Subject) (acted bool, text string, value any, findings []Finding, err error) {
	timeout := time.Duration(p.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var payload []byte
	input := s.Text
	if input == "" {
		if raw, ok := marshalArg(s.JSON); ok {
			input = moderationInput(raw)
		}
	}
	switch p.Kind {
	case KindOpenAIModeration:
		payload, err = json.Marshal(map[string]any{"model": "guardrail", "input": input})
	default: // webhook
		// A subject that carries only a payload (tool_request args, A2A
		// params) still gives the provider its text: the marshaled JSON.
		text := s.Text
		if text == "" {
			text = input
		}
		payload, err = json.Marshal(Envelope{
			Phase:  string(s.Phase),
			Agent:  map[string]any{"id": s.AgentID, "name": s.AgentName},
			Tool:   s.Tool,
			Server: s.Server,
			Text:   text,
			JSON:   s.JSON,
		})
	}
	if err != nil {
		return false, "", nil, nil, err
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, p.URL, bytes.NewReader(payload))
	if err != nil {
		return false, "", nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Guardrail-Provider", p.Name)
	if len(p.AuthEnc) > 0 {
		var auth string
		if err := security.IronUnseal(string(p.AuthEnc), c.Secret, &auth); err != nil {
			return false, "", nil, nil, fmt.Errorf("read the provider credential: %w", err)
		}
		name, value, hasColon := strings.Cut(auth, ":")
		switch {
		case hasColon && name != "Bearer" && !strings.Contains(name, " "):
			req.Header.Set(name, value)
		default:
			req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(auth, "Bearer "))
		}
	}
	client := c.Client
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, "", nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return false, "", nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, "", nil, nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	if p.Kind == KindOpenAIModeration {
		var m moderationReply
		if err := json.Unmarshal(body, &m); err != nil {
			return false, "", nil, nil, fmt.Errorf("malformed reply: %w", err)
		}
		kind := "moderation"
		out := []Finding{}
		flagged := false
		for _, r := range m.Results {
			if !r.Flagged {
				continue
			}
			flagged = true
			for cat, on := range r.Categories {
				if !on {
					continue
				}
				detail := ""
				if score, ok := r.Scores[cat]; ok {
					detail = fmt.Sprintf("score %.2f", score)
				}
				out = append(out, Finding{Kind: cat, Detail: p.Name + ": " + detail, Count: 1})
			}
		}
		if len(out) == 0 && flagged {
			out = append(out, Finding{Kind: kind, Detail: p.Name + ": flagged", Count: 1})
		}
		return flagged, "", nil, out, nil
	}

	var reply Reply
	if err := json.Unmarshal(body, &reply); err != nil {
		return false, "", nil, nil, fmt.Errorf("malformed reply: %w", err)
	}
	action := Action(reply.Action)
	if action == "" || action == ActionAllow {
		return false, "", nil, providerFindings(p.Name, reply.Findings), nil
	}
	if action != ActionRedact && action != ActionBlock && action != ActionFlag {
		return false, "", nil, nil, fmt.Errorf("unknown action %q", reply.Action)
	}
	var replacement any
	if len(reply.JSON) > 0 {
		if err := json.Unmarshal(reply.JSON, &replacement); err != nil {
			return false, "", nil, nil, fmt.Errorf("malformed json in reply: %w", err)
		}
	}
	return true, reply.Text, replacement, providerFindings(p.Name, reply.Findings), nil
}

// moderationInput reduces a payload to the text a moderation endpoint should
// judge: the first text part of a CallToolResult, else the raw JSON.
func moderationInput(raw json.RawMessage) string {
	if text := resultText(raw); text != "" {
		return text
	}
	return string(raw)
}

func providerFindings(provider string, in []typedFinding) []Finding {
	out := make([]Finding, 0, len(in))
	for _, f := range in {
		if f.Type == "" {
			f.Type = "provider_finding"
		}
		detail := f.Detail
		if detail == "" && f.Score > 0 {
			detail = fmt.Sprintf("score %.2f", f.Score)
		}
		count := f.Count
		if count <= 0 {
			count = 1
		}
		out = append(out, Finding{Kind: f.Type, Detail: provider + ": " + detail, Count: count})
	}
	return out
}

// providers loads the enabled providers of a phase, in order.
func (c *Chain) providers(ctx context.Context, phase Phase) []providerRow {
	rows, err := c.DB.Query(ctx, `
		SELECT id::text, name, kind, url, COALESCE(auth_enc, ''), phases, action, timeout_ms, fail_mode
		  FROM guardrail_providers
		 WHERE enabled AND $1 = ANY(phases)
		 ORDER BY "order", name`, string(phase))
	if err != nil {
		c.warn("failed to load guardrail providers", "error", err)
		return nil
	}
	defer rows.Close()
	var out []providerRow
	for rows.Next() {
		var p providerRow
		if err := rows.Scan(&p.ID, &p.Name, &p.Kind, &p.URL, &p.AuthEnc, &p.Phases, &p.Action, &p.TimeoutMS, &p.FailMode); err != nil {
			c.warn("failed to scan a guardrail provider", "error", err)
			return out
		}
		out = append(out, p)
	}
	return out
}

// injectionSetting reads the tool_result_injection gateway setting: "flag"
// (default, today's behaviour) or "block".
func (c *Chain) injectionSetting(ctx context.Context) string {
	var v string
	err := c.DB.QueryRow(ctx, `
		SELECT COALESCE((SELECT value #>> '{}' FROM gateway_settings WHERE key = $1), '')`,
		SettingInjection).Scan(&v)
	if err != nil {
		return "flag"
	}
	if v == "block" {
		return "block"
	}
	return "flag"
}

// ---------------------------------------------------------------------------
// A2A built-in helpers (moved unchanged from handlers/a2aproxy/protocol.go)

// RedactText runs the built-in result guard over one bare text and returns the
// redacted text. A2A uses it for event payloads that are not JSON objects; no
// notice is added (agent-to-agent traffic carries instructions).
func RedactText(text string, findings *[]Finding) string {
	return redactA2AText(text, findings)
}

// RedactData runs the built-in result guard over one structured part.
func RedactData(data any, findings *[]Finding) any {
	return redactA2AData(data, findings)
}

// merge deduplicates findings of the same kind and detail.
func mergeFindings(findings []Finding, f Finding) []Finding {
	for i := range findings {
		if findings[i].Kind == f.Kind && findings[i].Detail == f.Detail {
			findings[i].Count += f.Count
			return findings
		}
	}
	return append(findings, f)
}

// redactA2AText runs the result guard on one text and returns the redacted
// text. Its notice to a model is not added to agent-to-agent traffic; the
// finding is recorded.
func redactA2AText(text string, findings *[]Finding) string {
	raw, err := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
	if err != nil {
		return text
	}
	out, found := guard.InspectResult(raw)
	for _, f := range found {
		*findings = mergeFindings(*findings, f)
	}
	var result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if len(found) == 0 || json.Unmarshal(out, &result) != nil || len(result.Content) == 0 {
		return text
	}
	return result.Content[len(result.Content)-1].Text
}

// decodeNumberPreserving reads one JSON value keeping numbers as written.
func decodeNumberPreserving(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// redactA2AData redacts one structured part.
func redactA2AData(data any, findings *[]Finding) any {
	raw, err := json.Marshal(map[string]any{"structuredContent": data})
	if err != nil {
		return data
	}
	out, found := guard.InspectResult(raw)
	for _, f := range found {
		*findings = mergeFindings(*findings, f)
	}
	if len(found) == 0 {
		return data
	}
	value, err := decodeNumberPreserving(out)
	if err != nil {
		return data
	}
	if object, ok := value.(map[string]any); ok {
		return object["structuredContent"]
	}
	return data
}

// redactA2A rewrites, in place, the text and data of every message or artifact
// part, and an error message.
func redactA2A(value any, findings *[]Finding) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			redactA2A(item, findings)
		}
	case map[string]any:
		for key, child := range v {
			if parts, ok := child.([]any); ok && key == "parts" {
				for _, p := range parts {
					part, ok := p.(map[string]any)
					if !ok {
						continue
					}
					if text, ok := part["text"].(string); ok {
						part["text"] = redactA2AText(text, findings)
					}
					if data, ok := part["data"]; ok {
						part["data"] = redactA2AData(data, findings)
					}
				}
				continue
			}
			if e, ok := child.(map[string]any); ok && key == "error" {
				if message, ok := e["message"].(string); ok {
					e["message"] = redactA2AText(message, findings)
				}
				if data, ok := e["data"]; ok {
					e["data"] = redactA2AData(data, findings)
				}
			}
			redactA2A(child, findings)
		}
	}
}

// inspectA2A reports what the result guard sees in a request, without changing
// what is forwarded.
func inspectA2A(params map[string]any) []Finding {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil
	}
	var copied any
	if json.Unmarshal(raw, &copied) != nil {
		return nil
	}
	findings := []Finding{}
	redactA2A(copied, &findings)
	return findings
}

// ---------------------------------------------------------------------------
// Small helpers

func marshalArg(v any) (json.RawMessage, bool) {
	switch x := v.(type) {
	case nil:
		return nil, false
	case json.RawMessage:
		return x, len(x) > 0
	case []byte:
		return json.RawMessage(x), len(x) > 0
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	return raw, true
}

func resultText(raw json.RawMessage) string {
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return ""
	}
	parts := make([]string, 0, len(r.Content))
	for _, c := range r.Content {
		if c.Type == "text" {
			parts = append(parts, c.Text)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

// withLastText rewrites the last text part of a CallToolResult JSON.
func withLastText(raw json.RawMessage, text string) json.RawMessage {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return raw
	}
	var content []json.RawMessage
	rawContent, ok := top["content"]
	if !ok {
		return raw
	}
	if json.Unmarshal(rawContent, &content) != nil || len(content) == 0 {
		return raw
	}
	for i := len(content) - 1; i >= 0; i-- {
		var part map[string]json.RawMessage
		if json.Unmarshal(content[i], &part) != nil {
			continue
		}
		var t string
		if rawType, ok := part["type"]; ok {
			_ = json.Unmarshal(rawType, &t)
		}
		if t != "text" {
			continue
		}
		encoded, err := json.Marshal(text)
		if err != nil {
			return raw
		}
		part["text"] = encoded
		updated, err := json.Marshal(part)
		if err != nil {
			return raw
		}
		content[i] = updated
		newContent, err := json.Marshal(content)
		if err != nil {
			return raw
		}
		top["content"] = newContent
		out, err := json.Marshal(top)
		if err != nil {
			return raw
		}
		return out
	}
	return raw
}

func strongest(a, b Action) Action {
	if actionRank(b) > actionRank(a) {
		return b
	}
	return a
}

func actionRank(a Action) int {
	switch a {
	case ActionBlock:
		return 3
	case ActionRedact:
		return 2
	case ActionFlag:
		return 1
	}
	return 0
}

func hasKind(findings []Finding, kind string) bool {
	for _, f := range findings {
		if f.Kind == kind {
			return true
		}
	}
	return false
}

func firstDetail(findings []Finding, fallback string) string {
	for _, f := range findings {
		if f.Detail != "" {
			return f.Detail
		}
	}
	return fallback
}

func (c *Chain) warn(msg string, args ...any) {
	if c.Log != nil {
		c.Log.Warn(msg, args...)
	}
}
