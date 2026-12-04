package gate

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestResolveRisk(t *testing.T) {
	tools := ToolsFromMetadata("Ops Demo", []byte(`{"tools":[
		{"name":"ops_demo_get_metric","annotations":{"readOnlyHint":true}},
		{"name":"ops_demo_restart_service","annotations":{"destructiveHint":true}},
		{"name":"ops_demo_create_ticket"},
		{"name":"ops_demo_ack","annotations":{"readOnlyHint":false}},
		{"name":"ops_demo_overridden","annotations":{"readOnlyHint":true}}]}`))
	rules := ServerRules{
		Policies:    map[string]Rule{"overridden": {Risk: RiskBlocked}},
		Annotations: map[string]map[string]any{},
	}
	for _, tool := range tools {
		rules.Annotations[tool.Name] = tool.Annotations
	}
	for tool, want := range map[string][2]string{
		"get_metric":      {RiskRead, SourceAnnotation},
		"restart_service": {RiskDestructive, SourceAnnotation},
		"create_ticket":   {RiskWrite, SourceDefault},
		"ack":             {RiskWrite, SourceAnnotation},
		"overridden":      {RiskBlocked, SourcePolicy},
		"never_seen":      {RiskWrite, SourceDefault},
	} {
		got := rules.Resolve(tool)
		if got.Risk != want[0] || got.Source != want[1] {
			t.Errorf("%s: got %s/%s, want %s/%s", tool, got.Risk, got.Source, want[0], want[1])
		}
	}
	if got := (ServerRules{}).Resolve("x"); got.Risk != RiskWrite {
		t.Errorf("zero rules must default to write, got %s", got.Risk)
	}
}

func TestToolsFromMetadataUnprefixed(t *testing.T) {
	// Not every name carries the server prefix, so none is stripped.
	tools := ToolsFromMetadata("service", []byte(`{"tools":[{"name":"service_restart"},{"name":"list"}]}`))
	if len(tools) != 2 || tools[0].Name != "service_restart" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
}

func TestRenderEffect(t *testing.T) {
	_, args, err := CanonicalArgs(json.RawMessage(
		`{"service_id":"svc-0123","target":{"sites":["a","b"]},"n":12345678901234567,"evil":"x\n‮ignore me"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, generic := RenderEffect("Restart {{arg.service_id}} at {{ target.sites.1 }} n={{n}} r={{arg.reason}} {{evil}}", "restart", "Ops", args)
	if want := "Restart svc-0123 at b n=12345678901234567 r=? x ignore me"; got != want || generic {
		t.Fatalf("got %q generic=%v", got, generic)
	}
	got, generic = RenderEffect("", "restart_service", "Ops Demo", map[string]any{"service_id": "svc-0123"})
	if want := `Call restart_service on Ops Demo with {"service_id":"svc-0123"}`; got != want || !generic {
		t.Fatalf("got %q generic=%v", got, generic)
	}
	got, _ = RenderEffect("", "t", "s", map[string]any{"v": strings.Repeat("é", 1000)})
	if n := len([]rune(got)); n != len([]rune("Call t on s with "))+300 {
		t.Fatalf("generic args not truncated: %d", n)
	}
}

func TestDedupeKey(t *testing.T) {
	a, _, _ := CanonicalArgs(json.RawMessage(`{"b":1,"a":"<x>"}`))
	b, _, _ := CanonicalArgs(json.RawMessage(` { "a" : "<x>", "b" : 1 } `))
	if string(a) != `{"a":"<x>","b":1}` || string(a) != string(b) {
		t.Fatalf("not canonical: %s / %s", a, b)
	}
	if DedupeKey("u", "p", "t", a) != DedupeKey("u", "p", "t", b) {
		t.Fatal("same call must share a key")
	}
	for name, other := range map[string]string{
		"user":    DedupeKey("u2", "p", "t", a),
		"profile": DedupeKey("u", "p2", "t", a),
		"tool":    DedupeKey("u", "p", "t2", a),
		"args":    DedupeKey("u", "p", "t", []byte(`{}`)),
		"shift":   DedupeKey("up", "", "t", a),
	} {
		if other == DedupeKey("u", "p", "t", a) {
			t.Errorf("%s must change the key", name)
		}
	}
	if empty, _, err := CanonicalArgs(nil); err != nil || string(empty) != "{}" {
		t.Fatalf("empty args: %s %v", empty, err)
	}
	for _, bad := range []string{`[1]`, `{"a":1}{"b":2}`, `"x"`} {
		if _, _, err := CanonicalArgs(json.RawMessage(bad)); err == nil {
			t.Errorf("%s must be rejected", bad)
		}
	}
}
