// Package openapitools turns an OpenAPI 3.0/3.1 description into MCP tools and
// calls the described REST API on the gateway's behalf.
//
// Only JSON documents are accepted: the api has no YAML parser dependency, and
// adding one is an orchestrator decision. A YAML body is rejected with a clear
// message rather than half-parsed.
//
// Naming: a tool is named after operationId when it is a valid MCP tool name,
// otherwise "<method>_<path segments>" with "{x}" rendered as "by_x" (for
// example get_site_by_id). Descriptions come from the operation's description,
// then its summary, then "METHOD /path".
//
// Input schema: path, query and header parameters become properties. A JSON
// request body whose schema is a non-empty object is flattened into the same
// property bag; a body that is not an object, or whose property names collide
// with a parameter, becomes one "body" property holding the whole value.
//
// Risk: operation x-risk when it is read, write or destructive; otherwise
// GET/HEAD = read, DELETE = destructive, everything else = write. The same
// classification is exposed as MCP annotations so gate.LoadRules reaches it.
package openapitools

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Limits shared by the registry handlers and the caller.
const (
	// MaxSpecBytes bounds an inline or fetched OpenAPI document.
	MaxSpecBytes = 2 << 20
	// MaxResponseBytes bounds the body of one API call.
	MaxResponseBytes = 1 << 20
)

// Risk classes, matching api/internal/gate.
const (
	RiskRead        = "read"
	RiskWrite       = "write"
	RiskDestructive = "destructive"
)

// API is a parsed OpenAPI document reduced to what tool generation needs.
type API struct {
	Version string
	Title   string
	BaseURL string // servers[0].url, may be empty
	Tools   []Tool
}

// Param is one path, query or header parameter of an operation.
type Param struct {
	Name        string
	In          string // path | query | header
	Required    bool
	Description string
	Schema      map[string]any
}

// Tool is one operation exposed as an MCP tool.
type Tool struct {
	Name        string
	Method      string // upper case
	Path        string
	Description string
	Risk        string
	Params      []Param

	// BodyProperties are the argument names that form the JSON body, in
	// schema order. They are flattened from an object schema.
	BodyProperties []string
	// BodyRequired are the body properties that must be supplied.
	BodyRequired []string
	// BodyNested means the whole body is passed as the "body" argument.
	BodyNested bool
	// HasBody reports whether the operation takes a request body.
	HasBody bool

	InputSchema map[string]any
}

type document struct {
	OpenAPI    string                          `json:"openapi"`
	Info       struct{ Title, Version string } `json:"info"`
	Servers    []struct{ URL string }          `json:"servers"`
	Paths      map[string]json.RawMessage      `json:"paths"`
	Components struct {
		Schemas map[string]any `json:"schemas"`
	} `json:"components"`
}

type parameter struct {
	Name        string                    `json:"name"`
	In          string                    `json:"in"`
	Required    bool                      `json:"required"`
	Description string                    `json:"description"`
	Schema      map[string]any            `json:"schema"`
	Content     map[string]map[string]any `json:"content"`
}

type requestBody struct {
	Required bool                      `json:"required"`
	Content  map[string]map[string]any `json:"content"`
}

type operation struct {
	OperationID string       `json:"operationId"`
	Summary     string       `json:"summary"`
	Description string       `json:"description"`
	XRisk       string       `json:"x-risk"`
	Deprecated  bool         `json:"deprecated"`
	Parameters  []parameter  `json:"parameters"`
	RequestBody *requestBody `json:"requestBody"`
}

var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch"}

var toolNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Parse reads an OpenAPI 3.0 or 3.1 document.
func Parse(raw []byte) (*API, error) {
	if len(raw) == 0 {
		return nil, errors.New("OpenAPI document is empty")
	}
	if len(raw) > MaxSpecBytes {
		return nil, fmt.Errorf("OpenAPI document is larger than %d bytes", MaxSpecBytes)
	}
	trimmed := strings.TrimLeft(string(raw), " \t\r\n")
	if strings.HasPrefix(trimmed, "openapi:") || strings.HasPrefix(trimmed, "swagger:") {
		return nil, errors.New("YAML OpenAPI documents are not supported; send JSON")
	}

	var doc document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("OpenAPI document is not valid JSON: %w", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.0") && !strings.HasPrefix(doc.OpenAPI, "3.1") {
		return nil, fmt.Errorf("unsupported OpenAPI version %q (want 3.0 or 3.1)", doc.OpenAPI)
	}
	if len(doc.Paths) == 0 {
		return nil, errors.New("OpenAPI document has no paths")
	}

	api := &API{Version: doc.OpenAPI, Title: doc.Info.Title}
	if len(doc.Servers) > 0 {
		api.BaseURL = doc.Servers[0].URL
	}
	components := doc.Components.Schemas

	paths := make([]string, 0, len(doc.Paths))
	for path := range doc.Paths {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	used := map[string]int{}
	for _, path := range paths {
		var item struct {
			Parameters []parameter                `json:"parameters"`
			Methods    map[string]json.RawMessage `json:"-"`
		}
		var rawItem map[string]json.RawMessage
		if err := json.Unmarshal(doc.Paths[path], &rawItem); err != nil {
			return nil, fmt.Errorf("path %s: %w", path, err)
		}
		var ref string
		if rawRef, ok := rawItem["$ref"]; ok {
			_ = json.Unmarshal(rawRef, &ref)
		}
		if ref != "" {
			// Path-level $refs are rare; refuse rather than guess.
			return nil, fmt.Errorf("path %s: $ref path items are not supported", path)
		}
		if params, ok := rawItem["parameters"]; ok {
			if err := json.Unmarshal(params, &item.Parameters); err != nil {
				return nil, fmt.Errorf("path %s parameters: %w", path, err)
			}
		}
		for _, method := range httpMethods {
			rawOp, ok := rawItem[method]
			if !ok {
				continue
			}
			var op operation
			if err := json.Unmarshal(rawOp, &op); err != nil {
				return nil, fmt.Errorf("%s %s: %w", method, path, err)
			}
			if op.Deprecated {
				continue
			}
			tool, err := buildTool(path, method, op, item.Parameters, components)
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", method, path, err)
			}
			tool.Name = uniqueName(tool.Name, used)
			api.Tools = append(api.Tools, tool)
		}
	}
	if len(api.Tools) == 0 {
		return nil, errors.New("OpenAPI document exposes no operations")
	}
	sort.Slice(api.Tools, func(i, j int) bool { return api.Tools[i].Name < api.Tools[j].Name })
	return api, nil
}

// Tool returns one tool by name.
func (a *API) Tool(name string) (Tool, bool) {
	for _, tool := range a.Tools {
		if tool.Name == name {
			return tool, true
		}
	}
	return Tool{}, false
}

// Annotations maps every tool to its MCP annotations, which is how the gate
// resolves risk for a tool that has no explicit policy.
func (a *API) Annotations() map[string]map[string]any {
	out := make(map[string]map[string]any, len(a.Tools))
	for _, tool := range a.Tools {
		out[tool.Name] = annotations(tool.Risk)
	}
	return out
}

func annotations(risk string) map[string]any {
	switch risk {
	case RiskRead:
		return map[string]any{"readOnlyHint": true}
	case RiskDestructive:
		return map[string]any{"destructiveHint": true}
	default:
		return map[string]any{}
	}
}

// MCPTools renders the operations as MCP tool definitions.
func (a *API) MCPTools() []map[string]any {
	out := make([]map[string]any, 0, len(a.Tools))
	for _, tool := range a.Tools {
		out = append(out, map[string]any{
			"name":        tool.Name,
			"description": tool.Description,
			"inputSchema": tool.InputSchema,
			"annotations": annotations(tool.Risk),
		})
	}
	return out
}

func buildTool(path, method string, op operation, pathParams []parameter, components map[string]any) (Tool, error) {
	tool := Tool{
		Name:        toolName(op.OperationID, method, path),
		Method:      strings.ToUpper(method),
		Path:        path,
		Description: description(op, method, path),
		Risk:        risk(op.XRisk, method),
	}

	// Operation parameters override path-level ones with the same name+in.
	params := map[string]parameter{}
	order := []string{}
	add := func(p parameter) {
		key := p.In + "\x00" + p.Name
		if _, seen := params[key]; !seen {
			order = append(order, key)
		}
		params[key] = p
	}
	for _, p := range pathParams {
		add(p)
	}
	for _, p := range op.Parameters {
		add(p)
	}

	properties := map[string]any{}
	required := []string{}
	names := map[string]bool{}
	for _, key := range order {
		p := params[key]
		if p.Name == "" {
			return Tool{}, errors.New("parameter without a name")
		}
		if p.In != "path" && p.In != "query" && p.In != "header" {
			// cookie parameters are not supported
			continue
		}
		schema := resolve(p.Schema, components, 0)
		if schema == nil && len(p.Content) > 0 {
			if media, ok := p.Content["application/json"]; ok {
				if raw, ok := media["schema"].(map[string]any); ok {
					schema = resolve(raw, components, 0)
				}
			}
		}
		if schema == nil {
			schema = map[string]any{"type": "string"}
		}
		if p.Description != "" {
			if _, ok := schema["description"]; !ok {
				schema = cloneMap(schema)
				schema["description"] = p.Description
			}
		}
		if p.In == "path" {
			p.Required = true
		}
		properties[p.Name] = schema
		names[p.Name] = true
		if p.Required {
			required = append(required, p.Name)
		}
		tool.Params = append(tool.Params, Param{
			Name: p.Name, In: p.In, Required: p.Required,
			Description: p.Description, Schema: schema,
		})
	}

	if op.RequestBody != nil {
		media, ok := op.RequestBody.Content["application/json"]
		if !ok {
			for _, m := range op.RequestBody.Content {
				media, ok = m, true
				break
			}
		}
		if ok {
			tool.HasBody = true
			rawSchema, _ := media["schema"].(map[string]any)
			schema := resolve(rawSchema, components, 0)
			if props, isObject := objectProperties(schema); isObject && len(props) > 0 && !collides(props, names) {
				tool.BodyProperties = make([]string, 0, len(props))
				keys := make([]string, 0, len(props))
				for name := range props {
					keys = append(keys, name)
				}
				sort.Strings(keys)
				var bodyRequired []string
				if list, ok := schema["required"].([]any); ok {
					for _, v := range list {
						if s, ok := v.(string); ok {
							bodyRequired = append(bodyRequired, s)
						}
					}
				}
				sort.Strings(bodyRequired)
				requiredBody := map[string]bool{}
				for _, name := range bodyRequired {
					requiredBody[name] = true
				}
				for _, name := range keys {
					tool.BodyProperties = append(tool.BodyProperties, name)
					properties[name] = props[name]
					names[name] = true
					if requiredBody[name] {
						tool.BodyRequired = append(tool.BodyRequired, name)
						required = append(required, name)
					}
				}
			} else {
				tool.BodyNested = true
				properties["body"] = schema
				names["body"] = true
				if op.RequestBody.Required {
					required = append(required, "body")
				}
			}
		}
	}

	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		sort.Strings(required)
		schema["required"] = required
	}
	tool.InputSchema = schema
	return tool, nil
}

func objectProperties(schema map[string]any) (map[string]map[string]any, bool) {
	if schema == nil {
		return nil, false
	}
	if t, _ := schema["type"].(string); t != "" && t != "object" {
		return nil, false
	}
	raw, ok := schema["properties"].(map[string]any)
	if !ok {
		return nil, false
	}
	out := make(map[string]map[string]any, len(raw))
	for name, value := range raw {
		if m, ok := value.(map[string]any); ok {
			out[name] = m
		} else {
			out[name] = map[string]any{}
		}
	}
	return out, true
}

func collides(props map[string]map[string]any, names map[string]bool) bool {
	for name := range props {
		if names[name] {
			return true
		}
	}
	return false
}

func description(op operation, method, path string) string {
	text := strings.TrimSpace(op.Description)
	if text == "" {
		text = strings.TrimSpace(op.Summary)
	}
	if text == "" {
		text = strings.ToUpper(method) + " " + path
	}
	if len(text) > 4000 {
		text = text[:4000]
	}
	return text
}

func risk(xrisk, method string) string {
	switch strings.ToLower(strings.TrimSpace(xrisk)) {
	case RiskRead:
		return RiskRead
	case RiskWrite:
		return RiskWrite
	case RiskDestructive:
		return RiskDestructive
	}
	switch strings.ToUpper(method) {
	case "GET", "HEAD":
		return RiskRead
	case "DELETE":
		return RiskDestructive
	default:
		return RiskWrite
	}
}

func toolName(operationID, method, path string) string {
	if id := strings.TrimSpace(operationID); toolNamePattern.MatchString(id) {
		return id
	}
	segments := []string{}
	for _, segment := range strings.Split(path, "/") {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			name := strings.TrimSuffix(strings.TrimPrefix(segment, "{"), "}")
			segments = append(segments, "by_"+sanitize(name))
			continue
		}
		segments = append(segments, sanitize(segment))
	}
	name := strings.ToLower(method)
	if len(segments) > 0 {
		name += "_" + strings.Join(segments, "_")
	}
	if len(name) > 64 {
		name = name[:64]
	}
	if name == "" {
		name = "tool"
	}
	return name
}

func sanitize(s string) string {
	var b strings.Builder
	lastUnderscore := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastUnderscore = false
		default:
			if !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "x"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "t_" + out
	}
	return out
}

func uniqueName(name string, used map[string]int) string {
	used[name]++
	if used[name] == 1 {
		return name
	}
	base := name
	for {
		candidate := base + "_" + strconv.Itoa(used[name])
		if used[candidate] == 0 {
			used[candidate]++
			return candidate
		}
		used[name]++
	}
}

// resolve dereferences local #/components/schemas refs, up to a small depth.
func resolve(schema map[string]any, components map[string]any, depth int) map[string]any {
	if schema == nil {
		return nil
	}
	if depth > 5 {
		return map[string]any{"type": "object"}
	}
	ref, _ := schema["$ref"].(string)
	if ref != "" {
		const prefix = "#/components/schemas/"
		if !strings.HasPrefix(ref, prefix) {
			return map[string]any{}
		}
		target, ok := components[strings.TrimPrefix(ref, prefix)].(map[string]any)
		if !ok {
			return map[string]any{}
		}
		return resolve(target, components, depth+1)
	}
	out := cloneMap(schema)
	if props, ok := out["properties"].(map[string]any); ok {
		resolved := make(map[string]any, len(props))
		for name, value := range props {
			if m, ok := value.(map[string]any); ok {
				resolved[name] = resolve(m, components, depth+1)
			} else {
				resolved[name] = value
			}
		}
		out["properties"] = resolved
	}
	if items, ok := out["items"].(map[string]any); ok {
		out["items"] = resolve(items, components, depth+1)
	}
	if allOf, ok := out["allOf"].([]any); ok {
		parts := make([]any, 0, len(allOf))
		for _, value := range allOf {
			if m, ok := value.(map[string]any); ok {
				parts = append(parts, resolve(m, components, depth+1))
			}
		}
		out["allOf"] = parts
	}
	return out
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
