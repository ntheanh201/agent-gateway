// Package policy is the Agent Gateway access policy engine: CEL conditions
// over who calls (agent, acting user), what is called (tool or A2A target) and
// with which arguments.
//
// A policy has a scope (global, agent, profile, server), a condition, an effect
// and a mode. Among the enforced policies that match, deny wins, then
// require_approval, then allow. When none matches, the gateway setting
// policy_default decides: "legacy" leaves the call to the risk rules, "deny"
// refuses it. An allow never skips the risk rules: a write still needs a human.
// Policies in audit (log only) mode never change the outcome; what they would
// have done is returned in Decision.AuditOnly.
//
// A condition that cannot be evaluated for a call (a missing argument, a type
// that does not compare, the cost limit) fails closed: it counts as matched for
// deny and require_approval and as not matched for allow. Guard optional
// arguments with has(), for example has(args.count) && args.count > 10.
package policy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"mcp-relay/api/internal/database"
)

// Kinds of a call.
const (
	KindTool = "tool"
	KindA2A  = "a2a"
)

// Effect is what a policy does, and what a Decision says.
type Effect string

// Effects.
const (
	Allow           Effect = "allow"
	Deny            Effect = "deny"
	RequireApproval Effect = "require_approval"
)

// Scopes.
const (
	ScopeGlobal  = "global"
	ScopeAgent   = "agent"
	ScopeProfile = "profile"
	ScopeServer  = "server"
)

// Modes.
const (
	ModeEnforce = "enforce"
	ModeAudit   = "audit"
)

// AppliesAll covers tool and A2A calls.
const AppliesAll = "all"

// Gateway setting policy_default.
const (
	SettingDefault = "policy_default"
	DefaultLegacy  = "legacy"
	DefaultDeny    = "deny"
)

// DefaultDenyReason explains a refusal that no policy caused.
const DefaultDenyReason = "no policy allows this call (default deny)"

// Input is one call as the conditions see it.
//
// Besides the fields of the shared contract, Tool carries server_id and Request
// carries profile_id; server and profile scopes match against them. Args holds
// decoded JSON (json.Number is accepted).
type Input struct {
	Kind    string         `json:"kind"`    // "tool" | "a2a"
	Agent   map[string]any `json:"agent"`   // id, name, kind, team, owner_email, audience, max_risk, framework
	User    map[string]any `json:"user"`    // acting user: id, email, roles ([]string); empty when none
	Tool    map[string]any `json:"tool"`    // name, server, server_id, risk, description (kind tool)
	Args    map[string]any `json:"args"`    // tool arguments, or A2A message metadata + text (kind a2a)
	Target  map[string]any `json:"target"`  // A2A target agent (kind a2a)
	Request map[string]any `json:"request"` // time (RFC3339), hour (int), trace_id, ip, profile_id, method
}

// Hit is a policy that matched a call.
type Hit struct {
	PolicyID   string `json:"policy_id"`
	PolicyName string `json:"policy_name"`
	Effect     Effect `json:"effect"`
	Scope      string `json:"scope"`
	Error      string `json:"error,omitempty"` // the condition could not be evaluated
}

// Decision is the outcome for one call.
type Decision struct {
	Effect     Effect `json:"effect"`
	PolicyID   string `json:"policy_id"`   // "" when no policy decided
	PolicyName string `json:"policy_name"` //
	Reason     string `json:"reason"`
	Matched    []Hit  `json:"matched"`    // every enforced policy that matched
	AuditOnly  []Hit  `json:"audit_only"` // what log-only policies would have done
}

// Policy is a stored policy.
type Policy struct {
	ID        string
	Name      string
	Scope     string
	ScopeID   string
	AppliesTo string // KindTool, KindA2A or AppliesAll
	Condition string
	Effect    Effect
	Mode      string
	Priority  int
}

// Engine evaluates the stored policies.
type Engine struct {
	DB *database.DB
}

// New builds an engine.
func New(db *database.DB) *Engine { return &Engine{DB: db} }

// DefaultMode reads the gateway setting policy_default.
func DefaultMode(ctx context.Context, db *database.DB) (string, error) {
	var deny bool
	err := db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM gateway_settings WHERE key = $1 AND value = '"deny"'::jsonb)`, SettingDefault).Scan(&deny)
	if err != nil {
		return "", err
	}
	if deny {
		return DefaultDeny, nil
	}
	return DefaultLegacy, nil
}

// Evaluate decides one call. An error means the policies could not be read; the
// caller must not run the call.
func (e *Engine) Evaluate(ctx context.Context, in Input) (Decision, error) {
	mode, err := DefaultMode(ctx, e.DB)
	if err != nil {
		return Decision{}, err
	}
	policies, err := e.Load(ctx, in.Kind)
	if err != nil {
		return Decision{}, err
	}
	return Decide(policies, mode, in), nil
}

// Load reads the enabled policies that apply to a kind of call, by priority.
func (e *Engine) Load(ctx context.Context, kind string) ([]Policy, error) {
	rows, err := e.DB.Query(ctx, `
		SELECT id::text, name, scope, COALESCE(scope_id::text, ''), applies_to, condition, effect, mode, priority
		  FROM policies WHERE enabled AND applies_to IN ($1, 'all')
		 ORDER BY priority DESC, created_at, id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var policies []Policy
	for rows.Next() {
		var p Policy
		if err := rows.Scan(&p.ID, &p.Name, &p.Scope, &p.ScopeID, &p.AppliesTo, &p.Condition, &p.Effect, &p.Mode, &p.Priority); err != nil {
			return nil, err
		}
		policies = append(policies, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return policies, nil
}

// Decide applies policies, already ordered by priority, to a call.
func Decide(policies []Policy, defaultMode string, in Input) Decision {
	if _, ok := in.Request["time"]; !ok {
		in.Request = stamp(in.Request, time.Now())
	}
	vars := bind(in)
	d := Decision{Matched: []Hit{}, AuditOnly: []Hit{}}
	var winner *Hit
	for _, p := range policies {
		if (p.AppliesTo != AppliesAll && p.AppliesTo != in.Kind) || !inScope(p, in) {
			continue
		}
		hit := Hit{PolicyID: p.ID, PolicyName: p.Name, Effect: p.Effect, Scope: p.Scope}
		matched, err := matches(p.Condition, vars)
		if err != nil {
			if p.Effect == Allow && p.Mode == ModeEnforce {
				continue
			}
			hit.Error = clip(err.Error(), 200)
		} else if !matched {
			continue
		}
		if p.Mode != ModeEnforce {
			d.AuditOnly = append(d.AuditOnly, hit)
			continue
		}
		d.Matched = append(d.Matched, hit)
		if winner == nil || rank(hit.Effect) > rank(winner.Effect) {
			h := hit
			winner = &h
		}
	}
	if winner == nil {
		if defaultMode == DefaultDeny {
			d.Effect, d.Reason = Deny, DefaultDenyReason
		} else {
			d.Effect = Allow
		}
		return d
	}
	d.Effect, d.PolicyID, d.PolicyName = winner.Effect, winner.PolicyID, winner.PolicyName
	switch winner.Effect {
	case Deny:
		d.Reason = "denied by policy " + winner.PolicyName
	case RequireApproval:
		d.Reason = "policy " + winner.PolicyName + " requires approval"
	default:
		d.Reason = "allowed by policy " + winner.PolicyName
	}
	if winner.Error != "" {
		d.Reason += " (its condition could not be evaluated for this call: " + winner.Error + ")"
	}
	return d
}

// rank orders effects by precedence; an unknown effect counts as deny.
func rank(e Effect) int {
	switch e {
	case Allow:
		return 1
	case RequireApproval:
		return 2
	}
	return 3
}

func matches(condition string, vars map[string]any) (bool, error) {
	p, err := program(condition)
	if err != nil {
		return false, fmt.Errorf("condition does not compile: %w", err)
	}
	return eval(p, vars)
}

func inScope(p Policy, in Input) bool {
	var got any
	switch p.Scope {
	case ScopeGlobal:
		return true
	case ScopeAgent:
		got = in.Agent["id"]
	case ScopeProfile:
		got = in.Request["profile_id"]
	case ScopeServer:
		got = in.Tool["server_id"]
	default:
		return false
	}
	s, _ := got.(string)
	return s != "" && strings.EqualFold(s, p.ScopeID)
}

// stamp adds time and hour (in the gateway's time zone, TZ) to a request map.
func stamp(request map[string]any, now time.Time) map[string]any {
	out := map[string]any{}
	for k, v := range request {
		out[k] = v
	}
	out["time"] = now.Format(time.RFC3339)
	if _, ok := out["hour"]; !ok {
		out["hour"] = int64(now.Hour())
	}
	return out
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
