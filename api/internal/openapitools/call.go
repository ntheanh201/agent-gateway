package openapitools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mcp-relay/api/internal/security"
)

// RequestTimeout bounds one API call made by the gateway.
const RequestTimeout = 20 * time.Second

// Auth is the upstream credential of an OpenAPI server. Tokens and passwords
// are stored sealed; ParseAuth unseals them.
type Auth struct {
	Type     string // none | bearer | header | basic
	Header   string // header name for type=header
	Token    string
	Username string
	Password string
}

// ParseAuth reads mcp_servers.auth_config. Secret fields are sealed with
// security.IronSeal; a plain value is accepted so a lab can seed one directly.
func ParseAuth(raw []byte, ironSecret string) (Auth, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return Auth{Type: "none"}, nil
	}
	var cfg struct {
		Type     string `json:"type"`
		Header   string `json:"header"`
		Token    string `json:"token"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Auth{}, fmt.Errorf("auth config is not valid JSON: %w", err)
	}
	auth := Auth{Type: strings.ToLower(strings.TrimSpace(cfg.Type)), Header: cfg.Header, Username: cfg.Username}
	if auth.Type == "" {
		auth.Type = "none"
	}
	unseal := func(sealed string) (string, error) {
		if sealed == "" {
			return "", nil
		}
		var plain string
		if err := security.IronUnseal(sealed, ironSecret, &plain); err == nil {
			return plain, nil
		}
		// Not sealed (a seeded row or an old value): use it as is.
		return sealed, nil
	}
	var err error
	if auth.Token, err = unseal(cfg.Token); err != nil {
		return Auth{}, err
	}
	if auth.Password, err = unseal(cfg.Password); err != nil {
		return Auth{}, err
	}
	switch auth.Type {
	case "none", "bearer", "header", "basic":
	case "apikey":
		auth.Type = "bearer"
	default:
		return Auth{}, fmt.Errorf("unsupported auth type %q", cfg.Type)
	}
	if auth.Type == "bearer" && auth.Token == "" {
		return Auth{}, errors.New("bearer auth needs a token")
	}
	if auth.Type == "header" && (auth.Header == "" || auth.Token == "") {
		return Auth{}, errors.New("header auth needs a header name and a token")
	}
	if auth.Type == "basic" && auth.Username == "" {
		return Auth{}, errors.New("basic auth needs a username")
	}
	return auth, nil
}

func (a Auth) apply(h http.Header) {
	switch a.Type {
	case "bearer":
		h.Set("Authorization", "Bearer "+a.Token)
	case "header":
		h.Set(a.Header, a.Token)
	case "basic":
		raw := a.Username + ":" + a.Password
		h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(raw)))
	}
}

// Backend serves one registered OpenAPI server as an in-process MCP tool
// source. It implements mcpclient.Backend.
type Backend struct {
	Name  string
	API   *API
	Auth  Auth
	Base  string
	HTTP  *http.Client
	Tools map[string]Tool
}

// NewBackend parses spec and prepares the caller.
func NewBackend(name, baseURL string, spec []byte, auth Auth, client *http.Client) (*Backend, error) {
	api, err := Parse(spec)
	if err != nil {
		return nil, err
	}
	if baseURL != "" {
		if err := validateBase(baseURL); err != nil {
			return nil, err
		}
	} else if api.BaseURL != "" {
		baseURL = api.BaseURL
	}
	if baseURL == "" {
		return nil, errors.New("base URL is required (set base_url or servers[0].url)")
	}
	if client == nil {
		client = &http.Client{Timeout: RequestTimeout}
	}
	b := &Backend{Name: name, API: api, Auth: auth, Base: strings.TrimRight(baseURL, "/"), HTTP: client}
	b.Tools = make(map[string]Tool, len(api.Tools))
	for _, tool := range api.Tools {
		b.Tools[tool.Name] = tool
	}
	return b, nil
}

// ListTools returns the operations as MCP tool definitions.
func (b *Backend) ListTools(context.Context) ([]map[string]any, error) {
	return b.API.MCPTools(), nil
}

// CallTool performs one operation and renders its answer as a CallToolResult.
// Transport failures are errors; a non-2xx answer is a tool error result, so
// the agent sees the API's own message.
func (b *Backend) CallTool(ctx context.Context, name string, args any) (json.RawMessage, error) {
	tool, ok := b.Tools[name]
	if !ok {
		return nil, fmt.Errorf("tool %q is not offered by %s", name, b.Name)
	}
	values, err := decodeArgs(args)
	if err != nil {
		return nil, err
	}
	req, err := b.buildRequest(ctx, tool, values)
	if err != nil {
		return nil, err
	}
	resp, err := b.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", tool.Method, tool.Path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s %s response: %w", tool.Method, tool.Path, err)
	}
	if len(body) > MaxResponseBytes {
		return nil, fmt.Errorf("%s %s answered more than %d bytes", tool.Method, tool.Path, MaxResponseBytes)
	}
	result := toolResult{}
	text := string(body)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		result.IsError = true
		if len(body) > 64<<10 {
			text = string(body[:64<<10]) + "\n[truncated]"
		}
		result.Content = []contentPart{{Type: "text", Text: fmt.Sprintf("HTTP %d from %s %s\n%s",
			resp.StatusCode, tool.Method, tool.Path, strings.TrimSpace(text))}}
		return marshalResult(result)
	}

	contentType := resp.Header.Get("Content-Type")
	if isJSON(contentType, body) {
		var parsed any
		if json.Unmarshal(body, &parsed) == nil {
			if obj, ok := parsed.(map[string]any); ok && len(body) <= MaxResponseBytes {
				result.StructuredContent = obj
			}
			compact, err := json.Marshal(parsed)
			if err == nil {
				text = string(compact)
			}
		}
	}
	result.Content = []contentPart{{Type: "text", Text: text}}
	return marshalResult(result)
}

func isJSON(contentType string, body []byte) bool {
	if strings.Contains(strings.ToLower(contentType), "json") {
		return true
	}
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[')
}

func (b *Backend) buildRequest(ctx context.Context, tool Tool, args map[string]any) (*http.Request, error) {
	path, query, headers, body, err := Build(tool, args)
	if err != nil {
		return nil, err
	}
	rawURL := b.Base + path
	if encoded := query.Encode(); encoded != "" {
		rawURL += "?" + encoded
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, tool.Method, rawURL, reader)
	if err != nil {
		return nil, err
	}
	for key, values := range headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json, */*")
	b.Auth.apply(req.Header)
	return req, nil
}

// Build renders one operation call: the escaped path, the encoded query, the
// header parameters and the JSON body. It is exported so the registry can test
// a call without performing it.
func Build(tool Tool, args map[string]any) (string, url.Values, http.Header, []byte, error) {
	path := tool.Path
	query := url.Values{}
	headers := http.Header{}

	for _, p := range tool.Params {
		value, present := args[p.Name]
		switch p.In {
		case "path":
			if !present || isEmpty(value) {
				return "", nil, nil, nil, fmt.Errorf("missing required path parameter %q", p.Name)
			}
			encoded, err := scalar(value)
			if err != nil {
				return "", nil, nil, nil, fmt.Errorf("path parameter %q: %w", p.Name, err)
			}
			path = strings.ReplaceAll(path, "{"+p.Name+"}", url.PathEscape(encoded))
		case "query":
			if !present {
				if p.Required {
					return "", nil, nil, nil, fmt.Errorf("missing required query parameter %q", p.Name)
				}
				continue
			}
			for _, item := range list(value) {
				encoded, err := scalar(item)
				if err != nil {
					return "", nil, nil, nil, fmt.Errorf("query parameter %q: %w", p.Name, err)
				}
				query.Add(p.Name, encoded)
			}
		case "header":
			if !present {
				if p.Required {
					return "", nil, nil, nil, fmt.Errorf("missing required header parameter %q", p.Name)
				}
				continue
			}
			encoded, err := scalar(value)
			if err != nil {
				return "", nil, nil, nil, fmt.Errorf("header parameter %q: %w", p.Name, err)
			}
			headers.Set(p.Name, encoded)
		}
	}

	var body []byte
	switch {
	case tool.BodyNested:
		raw, present := args["body"]
		if !present {
			if contains(tool.InputSchema, "body") {
				return "", nil, nil, nil, errors.New(`missing required "body" argument`)
			}
			break
		}
		encoded, err := json.Marshal(raw)
		if err != nil {
			return "", nil, nil, nil, fmt.Errorf("body: %w", err)
		}
		body = encoded
	case tool.HasBody:
		doc := map[string]any{}
		for _, name := range tool.BodyProperties {
			if value, present := args[name]; present {
				doc[name] = value
			}
		}
		for _, name := range tool.BodyRequired {
			if _, present := args[name]; !present {
				return "", nil, nil, nil, fmt.Errorf("missing required body property %q", name)
			}
		}
		if len(doc) > 0 || len(tool.BodyProperties) == 0 {
			encoded, err := json.Marshal(doc)
			if err != nil {
				return "", nil, nil, nil, fmt.Errorf("body: %w", err)
			}
			body = encoded
		}
	}
	return path, query, headers, body, nil
}

func contains(schema map[string]any, name string) bool {
	required, _ := schema["required"].([]string)
	return slicesContains(required, name)
}

func slicesContains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func isEmpty(value any) bool {
	if value == nil {
		return true
	}
	if s, ok := value.(string); ok {
		return s == ""
	}
	return false
}

func list(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return []any{value}
}

func scalar(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case bool:
		return strconv.FormatBool(v), nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case int:
		return strconv.Itoa(v), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case json.Number:
		return v.String(), nil
	default:
		return "", fmt.Errorf("expected a scalar, got %T", value)
	}
}

func decodeArgs(args any) (map[string]any, error) {
	switch v := args.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		return v, nil
	case json.RawMessage:
		return decodeArgs([]byte(v))
	case []byte:
		if len(v) == 0 {
			return map[string]any{}, nil
		}
		var out map[string]any
		if err := json.Unmarshal(v, &out); err != nil {
			return nil, fmt.Errorf("tool arguments must be a JSON object: %w", err)
		}
		return out, nil
	case string:
		return decodeArgs([]byte(v))
	default:
		return nil, fmt.Errorf("tool arguments must be a JSON object, got %T", args)
	}
}

type contentPart struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type toolResult struct {
	Content           []contentPart  `json:"content"`
	StructuredContent map[string]any `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError,omitempty"`
}

func marshalResult(result toolResult) (json.RawMessage, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// validateBase matches the SSRF guard's URL rules: absolute http(s), no
// credentials, no fragment. The address itself is checked when dialled.
func validateBase(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || u.Hostname() == "":
		return errors.New("base_url must be an absolute URL")
	case u.Scheme != "http" && u.Scheme != "https":
		return errors.New("base_url must use http or https")
	case u.User != nil:
		return errors.New("base_url must not contain credentials")
	case u.Fragment != "":
		return errors.New("base_url must not contain a fragment")
	}
	return nil
}
