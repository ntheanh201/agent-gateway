package openapitools

import (
	"encoding/json"
	"strings"
	"testing"
)

const demoSpec = `{
  "openapi": "3.1.0",
  "info": {"title": "Site Inventory", "version": "1.0.0"},
  "servers": [{"url": "http://127.0.0.1:8835"}],
  "components": {"schemas": {"Window": {"type": "object", "required": ["site_id", "reason"],
    "properties": {"site_id": {"type": "string"}, "reason": {"type": "string"},
                   "duration_minutes": {"type": "integer"}}}}},
  "paths": {
    "/sites": {"get": {"operationId": "list_sites", "description": "All sites.",
      "parameters": [{"name": "city", "in": "query", "schema": {"type": "string"}}]}},
    "/site/{id}": {"get": {"operationId": "get_site", "summary": "One site",
      "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}},
                     {"name": "X-Tag", "in": "header", "schema": {"type": "string"}}]}},
    "/maintenance-window": {"post": {"operationId": "create_maintenance_window",
      "x-risk": "write",
      "requestBody": {"required": true, "content": {"application/json":
        {"schema": {"$ref": "#/components/schemas/Window"}}}}}},
    "/maintenance-window/{id}": {"delete": {"summary": "Close window",
      "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}]}}
  }
}`

func TestParseNamesRisksAndSchemas(t *testing.T) {
	api, err := Parse([]byte(demoSpec))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if api.BaseURL != "http://127.0.0.1:8835" || api.Title != "Site Inventory" {
		t.Fatalf("api: %+v", api)
	}
	byName := map[string]Tool{}
	for _, tool := range api.Tools {
		byName[tool.Name] = tool
	}
	// operationId is kept when valid; otherwise method_path.
	if _, ok := byName["list_sites"]; !ok {
		t.Fatalf("operationId name missing: %v", names(api))
	}
	if _, ok := byName["delete_maintenance_window_by_id"]; !ok {
		t.Fatalf("derived name missing: %v", names(api))
	}

	cases := []struct {
		name, risk, method string
	}{
		{"list_sites", RiskRead, "GET"},
		{"get_site", RiskRead, "GET"},
		{"create_maintenance_window", RiskWrite, "POST"},
		{"delete_maintenance_window_by_id", RiskDestructive, "DELETE"},
	}
	for _, c := range cases {
		tool, ok := byName[c.name]
		if !ok {
			t.Fatalf("tool %s missing", c.name)
		}
		if tool.Risk != c.risk || tool.Method != c.method {
			t.Errorf("%s: risk=%s method=%s", c.name, tool.Risk, tool.Method)
		}
	}

	// $ref request body objects are flattened with their required fields.
	create := byName["create_maintenance_window"]
	if create.BodyNested || len(create.BodyProperties) != 3 {
		t.Fatalf("body not flattened: %+v", create)
	}
	required := create.InputSchema["required"].([]string)
	for _, want := range []string{"site_id", "reason"} {
		if !slicesContains(required, want) {
			t.Errorf("required body property %s missing: %v", want, required)
		}
	}
	props := create.InputSchema["properties"].(map[string]any)
	if props["duration_minutes"].(map[string]any)["type"] != "integer" {
		t.Errorf("body schema not resolved: %#v", props)
	}

	// Path and header parameters are required/scoped correctly.
	get := byName["get_site"]
	if !slicesContains(get.InputSchema["required"].([]string), "id") {
		t.Errorf("path parameter must be required: %+v", get.InputSchema)
	}

	// Annotations drive the gate's risk resolution.
	annotations := api.Annotations()
	if v, _ := annotations["list_sites"]["readOnlyHint"].(bool); !v {
		t.Errorf("read tool must be readOnlyHint: %#v", annotations["list_sites"])
	}
	if v, _ := annotations["delete_maintenance_window_by_id"]["destructiveHint"].(bool); !v {
		t.Errorf("delete tool must be destructiveHint: %#v", annotations)
	}
	if len(annotations["create_maintenance_window"]) != 0 {
		t.Errorf("write tool should carry no hint: %#v", annotations)
	}
}

func TestParseXRiskOverridesMethod(t *testing.T) {
	spec := `{"openapi":"3.0.3","paths":{"/a":{"get":{"x-risk":"destructive"}},"/b":{"delete":{"x-risk":"read"}}}}`
	api, err := Parse([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	risks := map[string]string{}
	for _, tool := range api.Tools {
		risks[tool.Name] = tool.Risk
	}
	if risks["get_a"] != RiskDestructive || risks["delete_b"] != RiskRead {
		t.Fatalf("x-risk ignored: %v", risks)
	}
}

func TestParseRejectsYAMLAndBadVersions(t *testing.T) {
	if _, err := Parse([]byte("openapi: 3.0.0\npaths: {}\n")); err == nil || !strings.Contains(err.Error(), "YAML") {
		t.Fatalf("yaml: %v", err)
	}
	if _, err := Parse([]byte(`{"openapi":"2.0","paths":{}}`)); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("version: %v", err)
	}
	if _, err := Parse([]byte(`{"openapi":"3.1.0","paths":{}}`)); err == nil || !strings.Contains(err.Error(), "no paths") {
		t.Fatalf("empty: %v", err)
	}
}

func TestParseBodyNestedOnCollision(t *testing.T) {
	spec := `{"openapi":"3.0.0","paths":{"/x":{"post":{
      "parameters":[{"name":"id","in":"query","schema":{"type":"string"}}],
      "requestBody":{"required":true,"content":{"application/json":{"schema":{
        "type":"object","properties":{"id":{"type":"string"}}}}}}}}}}`
	api, err := Parse([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	tool := api.Tools[0]
	if !tool.BodyNested {
		t.Fatalf("colliding body property must be nested: %+v", tool)
	}
	if _, ok := tool.InputSchema["properties"].(map[string]any)["body"]; !ok {
		t.Fatalf("nested body missing: %#v", tool.InputSchema)
	}
}

func TestParseToolNameCollisionAndSanitizing(t *testing.T) {
	spec := `{"openapi":"3.0.0","paths":{
      "/a b":{"get":{}},
      "/c":{"get":{"operationId":"dup"}},
      "/d":{"get":{"operationId":"dup"}},
      "/1sites":{"get":{}}}}`
	api, err := Parse([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, tool := range api.Tools {
		if seen[tool.Name] {
			t.Fatalf("duplicate tool name %s", tool.Name)
		}
		seen[tool.Name] = true
	}
	if !seen["dup_2"] {
		t.Errorf("collision suffix missing: %v", names(api))
	}
	if !seen["get_a_b"] {
		t.Errorf("sanitized name missing: %v", names(api))
	}
	if !seen["get_t_1sites"] {
		t.Errorf("digit-leading name not prefixed: %v", names(api))
	}
}

func names(api *API) []string {
	out := make([]string, 0, len(api.Tools))
	for _, tool := range api.Tools {
		out = append(out, tool.Name)
	}
	return out
}

func TestMCPToolsShape(t *testing.T) {
	api, err := Parse([]byte(demoSpec))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(api.MCPTools())
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{`"name":"list_sites"`, `"inputSchema"`, `"readOnlyHint":true`} {
		if !strings.Contains(string(raw), needle) {
			t.Errorf("missing %s in %s", needle, raw)
		}
	}
}
