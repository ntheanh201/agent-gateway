package a2aproxy_test

import (
	"strings"
	"testing"
)

func TestAccessPolicies(t *testing.T) {
	f := setup(t)
	f.allow()
	policy := func(name, effect, condition, mode string) {
		f.console(adminID, "POST", "/api/policies", map[string]any{
			"name": name, "scope": "global", "applies_to": "all", "effect": effect, "condition": condition, "mode": mode,
		}, 201)
	}
	f.call(f.callerKey, "POST", "/a2a/planner", send("hello"), 200)
	f.console(adminID, "PUT", "/api/gateway/settings", map[string]any{"policy_default": "deny"}, 200)
	n := f.count()
	if body := f.call(f.callerKey, "POST", "/a2a/planner", send("hello"), 403); !strings.Contains(body, "default deny") || f.count() != n {
		t.Fatalf("default deny: %s", body)
	}
	policy("to-capacity", "allow", `request.kind == "a2a" && agent.name == "triage" && target.team == "Capacity"`, "enforce")
	f.call(f.callerKey, "POST", "/a2a/planner", send("hello"), 200)
	policy("dry", "deny", `args.text.contains("hello")`, "audit")
	f.call(f.callerKey, "POST", "/a2a/planner", send("hello"), 200)
	if got := f.value(`SELECT policy_name || ' ' || (policy_audit->0->>'policy_name') FROM a2a_calls ORDER BY started_at DESC LIMIT 1`); got != "to-capacity dry" {
		t.Fatalf("recorded: %s", got)
	}
	policy("no-reboot", "deny", `args.text.contains("reboot")`, "enforce")
	n = f.count()
	if body := f.call(f.callerKey, "POST", "/a2a/planner", send("reboot everything"), 403); !strings.Contains(body, "no-reboot") || f.count() != n {
		t.Fatalf("parameter rule: %s", body)
	}
	policy("ask", "require_approval", `args.text.contains("scale")`, "enforce")
	if body := f.call(f.callerKey, "POST", "/a2a/planner", send("scale"), 403); !strings.Contains(body, "requires approval") || f.count() != n {
		t.Fatalf("approval: %s", body)
	}
}
