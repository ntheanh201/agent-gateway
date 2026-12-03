package profilemcp

import "testing"

func allowed(items ...map[string]any) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func TestEnabledToolSetAcceptsPrefixedAndUnprefixedNames(t *testing.T) {
	entries := allowed(
		map[string]any{"name": "notion-search", "enabled": true},
		map[string]any{"name": "notion_notion-fetch", "enabled": true},
		map[string]any{"name": "my-install_notion-query", "enabled": true},
		map[string]any{"name": "notion-delete-pages", "enabled": false},
	)

	set := enabledToolSet("Notion", "my-install", entries)

	for _, want := range []string{
		"notion-search",
		"notion_notion-fetch",
		"notion-fetch",
		"my-install_notion-query",
		"notion-query",
	} {
		if _, ok := set[want]; !ok {
			t.Errorf("expected %q to be enabled; set=%v", want, set)
		}
	}
	for _, unwanted := range []string{"notion-delete-pages", "delete-pages"} {
		if _, ok := set[unwanted]; ok {
			t.Errorf("expected %q to remain disabled", unwanted)
		}
	}
}

func TestEnabledToolSetServerNameNormalization(t *testing.T) {
	set := enabledToolSet("My Fancy Server", "install", allowed(
		map[string]any{"name": "my_fancy_server_echo", "enabled": true},
	))
	if _, ok := set["echo"]; !ok {
		t.Fatalf("expected server-prefixed tool to alias to echo: %v", set)
	}
}
