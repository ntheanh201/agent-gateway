package policy

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCompile(t *testing.T) {
	for _, ok := range []string{
		`true`,
		`tool.name.startsWith("ops_") && args.region == "prod"`,
		`has(args.count) && args.count > 10`,
		`request.hour < 7`,
		`"admin" in user.roles && agent.owner_email.endsWith("@example.com")`,
		`request.kind == "a2a" && target.team == "core"`,
		`args.items.exists(x, x == "a")`,
	} {
		if err := Compile(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for src, want := range map[string]struct {
		message      string
		line, column int
	}{
		``:                             {"empty", 0, 0},
		`tool.name ==`:                 {"Syntax error", 1, 13},
		"true &&\n  nope == 1":         {"undeclared reference", 2, 3},
		`"text"`:                       {"boolean", 1, 1},
		`tool.nmae == "x"`:             {"unknown field tool.nmae", 1, 5},
		strings.Repeat("true||", 1000): {"longer than", 0, 0},
	} {
		err := Compile(src)
		var ce *CompileError
		if !errors.As(err, &ce) || !strings.Contains(ce.Message, want.message) {
			t.Errorf("%.20q: got %v, want %q", src, err, want.message)
			continue
		}
		if want.line != 0 && (ce.Line != want.line || ce.Column < 1) {
			t.Errorf("%q: position %d:%d, want line %d", src, ce.Line, ce.Column, want.line)
		}
	}
}

func toolInput(args string) Input {
	m := map[string]any{}
	d := json.NewDecoder(strings.NewReader(args))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		panic(err)
	}
	return Input{
		Kind:    KindTool,
		Agent:   map[string]any{"id": "A1", "name": "triage"},
		User:    map[string]any{"id": "U1", "roles": []string{"ops"}},
		Tool:    map[string]any{"name": "ops_scale_service", "server_id": "S1", "risk": "write"},
		Args:    m,
		Request: map[string]any{"profile_id": "P1"},
	}
}

func p(name string, effect Effect, condition string) Policy {
	return Policy{ID: name, Name: name, Scope: ScopeGlobal, AppliesTo: AppliesAll, Condition: condition, Effect: effect, Mode: ModeEnforce}
}

func TestPrecedence(t *testing.T) {
	allow, approve, deny := p("allow", Allow, "true"), p("approve", RequireApproval, "true"), p("deny", Deny, "true")
	for name, c := range map[string]struct {
		policies []Policy
		mode     string
		effect   Effect
		by       string
	}{
		"nothing, legacy":       {nil, DefaultLegacy, Allow, ""},
		"nothing, default deny": {nil, DefaultDeny, Deny, ""},
		"allow":                 {[]Policy{allow}, DefaultDeny, Allow, "allow"},
		"approval over allow":   {[]Policy{allow, approve}, DefaultDeny, RequireApproval, "approve"},
		"deny over everything":  {[]Policy{allow, approve, deny}, DefaultLegacy, Deny, "deny"},
		"first of equals":       {[]Policy{p("high", Deny, "true"), deny}, DefaultLegacy, Deny, "high"},
		"no match":              {[]Policy{p("other", Deny, `tool.name == "x"`)}, DefaultDeny, Deny, ""},
	} {
		d := Decide(c.policies, c.mode, toolInput(`{}`))
		if d.Effect != c.effect || d.PolicyName != c.by {
			t.Errorf("%s: got %s by %q", name, d.Effect, d.PolicyName)
		}
	}
}

func TestScopes(t *testing.T) {
	for scope, ids := range map[string][2]string{
		ScopeAgent: {"A1", "A2"}, ScopeProfile: {"P1", "P2"}, ScopeServer: {"S1", "S2"},
	} {
		for i, id := range ids {
			pol := p("d", Deny, "true")
			pol.Scope, pol.ScopeID = scope, id
			if got := Decide([]Policy{pol}, DefaultLegacy, toolInput(`{}`)).Effect == Deny; got != (i == 0) {
				t.Errorf("scope %s id %s: matched=%v", scope, id, got)
			}
		}
	}
	toolOnly := p("d", Deny, "true")
	toolOnly.AppliesTo = KindTool
	if Decide([]Policy{toolOnly}, DefaultLegacy, Input{Kind: KindA2A}).Effect != Allow {
		t.Error("a tool policy applied to an A2A call")
	}
}

func TestAuditNeverChangesTheOutcome(t *testing.T) {
	dry := p("dry", Deny, "true")
	dry.Mode = ModeAudit
	dryAllow := p("dry-allow", Allow, "true")
	dryAllow.Mode = ModeAudit
	for mode, want := range map[string]Effect{DefaultLegacy: Allow, DefaultDeny: Deny} {
		d := Decide([]Policy{dry, dryAllow}, mode, toolInput(`{}`))
		if d.Effect != want || d.PolicyID != "" || len(d.Matched) != 0 || len(d.AuditOnly) != 2 || d.AuditOnly[0].Effect != Deny {
			t.Errorf("%s: %+v", mode, d)
		}
	}
}

func TestParametersAndFailClosed(t *testing.T) {
	over := p("over", Deny, "args.count > 10")
	for args, deny := range map[string]bool{
		`{"count":11}`:   true,
		`{"count":10}`:   false,
		`{"count":10.5}`: true,
		`{"count":"3"}`:  true, // does not compare: fails closed
		`{}`:             true, // missing: fails closed
	} {
		d := Decide([]Policy{over}, DefaultLegacy, toolInput(args))
		if (d.Effect == Deny) != deny {
			t.Errorf("%s: %s %s", args, d.Effect, d.Reason)
		}
	}
	guarded := p("guarded", Deny, "has(args.count) && args.count > 10")
	if Decide([]Policy{guarded}, DefaultLegacy, toolInput(`{}`)).Effect != Allow {
		t.Error("has() guard did not help")
	}
	// A broken allow grants nothing.
	if d := Decide([]Policy{p("a", Allow, "args.count > 10")}, DefaultDeny, toolInput(`{}`)); d.Effect != Deny || d.PolicyID != "" {
		t.Errorf("broken allow: %+v", d)
	}
	// Missing user and target fields are empty, not errors.
	if d := Decide([]Policy{p("u", Deny, `user.email == "x" || target.name == "y"`)}, DefaultLegacy,
		Input{Kind: KindTool}); d.Effect != Allow {
		t.Errorf("empty variables: %+v", d)
	}
	hour := toolInput(`{}`)
	hour.Request["hour"] = int64(3)
	if Decide([]Policy{p("night", Deny, "request.hour < 7")}, DefaultLegacy, hour).Effect != Deny {
		t.Error("request.hour")
	}
}

func TestCostLimit(t *testing.T) {
	list := strings.Repeat("1,", 2000) + "1"
	d := Decide([]Policy{p("heavy", Deny, "args.l.all(a, args.l.all(b, args.l.all(c, a == b && b == c)))")},
		DefaultLegacy, toolInput(`{"l":[`+list+`]}`))
	if d.Effect != Deny || len(d.Matched) != 1 || !strings.Contains(d.Matched[0].Error, "cost") {
		t.Fatalf("expected the cost limit: %+v", d)
	}
}
