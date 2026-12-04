// Package gate is the Agent Gateway control point: it classifies every profile
// tool call by risk, runs reads through the guardrails, turns writes into
// human-approved proposals and records what happened.
package gate

import (
	"context"
	"encoding/json"
	"strings"

	"mcp-relay/api/internal/database"
)

// Risk classes.
const (
	RiskRead        = "read"
	RiskWrite       = "write"
	RiskDestructive = "destructive"
	RiskBlocked     = "blocked"
)

// Rule sources.
const (
	SourcePolicy     = "policy"
	SourceAnnotation = "annotation"
	SourceDefault    = "default"
)

// ValidRisk reports whether risk is a known class.
func ValidRisk(risk string) bool {
	switch risk {
	case RiskRead, RiskWrite, RiskDestructive, RiskBlocked:
		return true
	}
	return false
}

// Rule is the effective policy of one upstream tool.
type Rule struct {
	Risk           string
	EffectTemplate string
	Source         string
}

// Tool is one entry of a server's reviewed tools_metadata, under its upstream
// (unprefixed) name.
type Tool struct {
	Name        string
	Annotations map[string]any
}

// ServerRules holds what is needed to classify the tools of one server.
type ServerRules struct {
	Policies    map[string]Rule
	Annotations map[string]map[string]any
}

// Resolve applies: explicit policy, else MCP annotations, else "write".
func (s ServerRules) Resolve(tool string) Rule {
	if rule, ok := s.Policies[tool]; ok && ValidRisk(rule.Risk) {
		rule.Source = SourcePolicy
		return rule
	}
	ann := s.Annotations[tool]
	if v, _ := ann["readOnlyHint"].(bool); v {
		return Rule{Risk: RiskRead, Source: SourceAnnotation}
	}
	if v, _ := ann["destructiveHint"].(bool); v {
		return Rule{Risk: RiskDestructive, Source: SourceAnnotation}
	}
	if len(ann) > 0 {
		if _, ok := ann["readOnlyHint"]; ok {
			return Rule{Risk: RiskWrite, Source: SourceAnnotation}
		}
		if _, ok := ann["destructiveHint"]; ok {
			return Rule{Risk: RiskWrite, Source: SourceAnnotation}
		}
	}
	return Rule{Risk: RiskWrite, Source: SourceDefault}
}

// ServerToolPrefix is the prefix tool discovery puts in front of tool names.
func ServerToolPrefix(serverName string) string {
	return strings.Join(strings.Fields(strings.ToLower(serverName)), "_") + "_"
}

// ToolsFromMetadata parses mcp_servers.tools_metadata. Discovery stores names
// prefixed with the server name; the prefix is removed when every tool has it.
func ToolsFromMetadata(serverName string, raw []byte) []Tool {
	var meta struct {
		Tools []struct {
			Name        string         `json:"name"`
			Annotations map[string]any `json:"annotations"`
		} `json:"tools"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &meta) != nil {
		return []Tool{}
	}
	prefix := ServerToolPrefix(serverName)
	prefixed := true
	for _, t := range meta.Tools {
		if !strings.HasPrefix(t.Name, prefix) || len(t.Name) == len(prefix) {
			prefixed = false
			break
		}
	}
	out := make([]Tool, 0, len(meta.Tools))
	for _, t := range meta.Tools {
		name := t.Name
		if prefixed {
			name = strings.TrimPrefix(name, prefix)
		}
		if name == "" {
			continue
		}
		out = append(out, Tool{Name: name, Annotations: t.Annotations})
	}
	return out
}

// LoadRules reads the rules of the given servers.
func LoadRules(ctx context.Context, db *database.DB, serverIDs []string) (map[string]ServerRules, error) {
	out := make(map[string]ServerRules, len(serverIDs))
	if len(serverIDs) == 0 {
		return out, nil
	}
	rows, err := db.Query(ctx,
		`SELECT id::text, name, tools_metadata FROM mcp_servers WHERE id = ANY($1::uuid[])`, serverIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		var raw []byte
		if err := rows.Scan(&id, &name, &raw); err != nil {
			return nil, err
		}
		rules := ServerRules{Policies: map[string]Rule{}, Annotations: map[string]map[string]any{}}
		for _, t := range ToolsFromMetadata(name, raw) {
			rules.Annotations[t.Name] = t.Annotations
		}
		out[id] = rules
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	policies, err := db.Query(ctx, `
		SELECT server_id::text, tool_name, risk, COALESCE(effect_template, '')
		  FROM tool_policies WHERE server_id = ANY($1::uuid[])`, serverIDs)
	if err != nil {
		return nil, err
	}
	defer policies.Close()
	for policies.Next() {
		var id, tool string
		var rule Rule
		if err := policies.Scan(&id, &tool, &rule.Risk, &rule.EffectTemplate); err != nil {
			return nil, err
		}
		if rules, ok := out[id]; ok {
			rules.Policies[tool] = rule
		}
	}
	return out, policies.Err()
}
