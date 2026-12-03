package mcpservers

import "testing"

func TestMaskSecrets(t *testing.T) {
	in := map[string]any{
		"clientSecret": "top",
		"nested": map[string]any{
			"x_api_key": "abc",
			"empty":     "",
			"other":     "keep",
			"list":      []any{map[string]any{"password": "pw"}},
		},
	}
	out := maskSecrets(in).(map[string]any)
	if out["clientSecret"] != "***MASKED***" {
		t.Fatalf("clientSecret: %v", out["clientSecret"])
	}
	nested := out["nested"].(map[string]any)
	if nested["x_api_key"] != "***MASKED***" || nested["empty"] != "" || nested["other"] != "keep" {
		t.Fatalf("nested mask: %#v", nested)
	}
	list := nested["list"].([]any)
	if list[0].(map[string]any)["password"] != "***MASKED***" {
		t.Fatalf("array mask: %#v", list)
	}
}
