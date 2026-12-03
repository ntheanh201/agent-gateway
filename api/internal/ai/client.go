// Package ai implements the minimal model-provider client used by the task
// runner and provider validation for OpenAI-compatible, Anthropic and Bedrock
// models.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Provider describes a model provider configuration.
type Provider struct {
	Type     string
	BaseURL  string
	Model    string
	Settings map[string]any
	Secrets  Secrets
}

// Secrets holds provider credentials.
type Secrets struct {
	Key          string `json:"key,omitempty"`
	AccessKey    string `json:"access_key,omitempty"`
	SecretKey    string `json:"secret_key,omitempty"`
	SessionToken string `json:"session_token,omitempty"`
}

// ToolDef describes a callable tool.
type ToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// ToolCall is a model-requested tool invocation.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"input"`
}

// Message is a provider-agnostic conversation message.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// Request is a generation request.
type Request struct {
	Model       string
	System      string
	Messages    []Message
	Tools       []ToolDef
	MaxTokens   int
	Temperature *float64
}

// Usage reports token usage.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// Response is a generation result.
type Response struct {
	Text       string
	ToolCalls  []ToolCall
	StopReason string
	Usage      Usage
	// Message is the assistant message to append to the conversation.
	Message Message
}

// Client generates model responses.
type Client interface {
	Generate(ctx context.Context, req Request) (*Response, error)
}

// MaxTokens returns the configured max_tokens or def.
func (p *Provider) MaxTokens(def int) int {
	if v, ok := p.Settings["max_tokens"]; ok {
		switch n := v.(type) {
		case float64:
			if n > 0 {
				return int(n)
			}
		case int:
			if n > 0 {
				return n
			}
		case json.Number:
			if i, err := n.Int64(); err == nil && i > 0 {
				return int(i)
			}
		}
	}
	return def
}

// Temperature returns the configured temperature, if present.
func (p *Provider) Temperature() *float64 {
	if v, ok := p.Settings["temperature"].(float64); ok {
		return &v
	}
	return nil
}

// NewClient builds a client for a provider.
func NewClient(p Provider) (Client, error) {
	switch p.Type {
	case "openai", "openai-compatible":
		if p.Secrets.Key == "" {
			return nil, fmt.Errorf("API key is required")
		}
		if p.Type == "openai-compatible" && p.BaseURL == "" {
			return nil, fmt.Errorf("Base URL is required for OpenAI-compatible providers")
		}
		return &openAIClient{provider: p}, nil
	case "anthropic":
		if p.Secrets.Key == "" {
			return nil, fmt.Errorf("API key is required")
		}
		return &anthropicClient{provider: p}, nil
	case "bedrock":
		region, _ := p.Settings["region"].(string)
		if region == "" {
			return nil, fmt.Errorf("Region is required for Bedrock")
		}
		return newBedrockClient(p)
	default:
		return nil, fmt.Errorf("Unsupported provider type: %s", p.Type)
	}
}

// ValidationResult describes the outcome of a provider configuration check.
type ValidationResult struct {
	Valid            bool
	Message          string
	ProviderResponse string
}

// Validate performs a minimal generation to verify credentials. It mirrors
// validateProvider: required-field checks followed by a real API call.
func Validate(ctx context.Context, p Provider) ValidationResult {
	switch p.Type {
	case "anthropic", "openai", "openai-compatible":
		if p.Secrets.Key == "" {
			return ValidationResult{Message: "API key is required"}
		}
		if p.Type == "openai-compatible" && p.BaseURL == "" {
			return ValidationResult{Message: "Base URL is required for OpenAI-compatible providers"}
		}
	case "bedrock":
		region, _ := p.Settings["region"].(string)
		if region == "" {
			return ValidationResult{Message: "Region is required for Bedrock"}
		}
	}

	client, err := NewClient(p)
	if err != nil {
		return ValidationResult{Message: err.Error()}
	}
	_, err = client.Generate(ctx, Request{
		Model:     p.Model,
		Messages:  []Message{{Role: "user", Content: "Hi"}},
		MaxTokens: 16,
	})
	if err != nil {
		result := ValidationResult{
			Message:          err.Error(),
			ProviderResponse: providerResponseBody(err),
		}
		if isAuthError(err) {
			result.Message = "Invalid credentials: Authentication failed"
		} else if p.Type == "bedrock" && strings.Contains(strings.ToLower(err.Error()), "credential") {
			result.Message = "AWS credentials not configured. Provide access key/secret or ensure IAM role/environment variables are set"
		}
		return result
	}
	return ValidationResult{Valid: true, Message: "Provider configuration is valid"}
}

type httpStatusError struct {
	Status int
	Body   string
}

func (e *httpStatusError) Error() string {
	if body := friendlyErrorBody(e.Body); body != "" {
		return fmt.Sprintf("Provider request failed (HTTP %d): %s", e.Status, body)
	}
	return fmt.Sprintf("Provider request failed (HTTP %d)", e.Status)
}

const maxProviderErrorDetail = 2000

const maxProviderResponseDetail = 8000

// providerResponseBody returns the provider's raw response, pretty-printed
// when it is JSON, so users can inspect the full error while debugging.
func providerResponseBody(err error) string {
	var statusErr *httpStatusError
	if !errors.As(err, &statusErr) {
		return ""
	}
	return prettyProviderBody(statusErr.Body)
}

func prettyProviderBody(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	var payload any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return truncateText(body, maxProviderResponseDetail)
	}
	pretty, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return truncateText(body, maxProviderResponseDetail)
	}
	return truncateText(string(pretty), maxProviderResponseDetail)
}

// friendlyErrorBody extracts the human-readable part of a provider error
// response. OpenAI-compatible and Anthropic APIs wrap it as
// {"error":{"message":"..."}}, but gateways use several other shapes, so fall
// back to pretty-printed JSON or the raw body when no message can be found.
func friendlyErrorBody(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}

	var payload any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return truncateText(body, maxProviderErrorDetail)
	}
	if message := providerErrorMessage(payload); message != "" {
		return truncateText(message, maxProviderErrorDetail)
	}
	pretty, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return truncateText(body, maxProviderErrorDetail)
	}
	return truncateText(string(pretty), maxProviderErrorDetail)
}

func providerErrorMessage(payload any) string {
	if text, ok := payload.(string); ok {
		return strings.TrimSpace(text)
	}
	obj, ok := payload.(map[string]any)
	if !ok {
		return ""
	}
	for _, key := range []string{"error", "message", "detail", "error_description"} {
		value, ok := obj[key]
		if !ok {
			continue
		}
		switch v := value.(type) {
		case string:
			if message := strings.TrimSpace(v); message != "" {
				return message
			}
		case map[string]any:
			for _, nestedKey := range []string{"message", "detail", "error_description"} {
				if message, ok := v[nestedKey].(string); ok && strings.TrimSpace(message) != "" {
					return strings.TrimSpace(message)
				}
			}
		}
	}
	return ""
}

func truncateText(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

func isAuthError(err error) bool {
	se, ok := err.(*httpStatusError)
	return ok && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden)
}

var aiHTTPClient = &http.Client{Timeout: 120 * time.Second}

func postJSON(ctx context.Context, url string, headers map[string]string, body any) ([]byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := aiHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &httpStatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(data))}
	}
	return data, nil
}

// openAIClient talks to OpenAI's Chat Completions API (also used by
// OpenAI-compatible servers).
type openAIClient struct{ provider Provider }

func (c *openAIClient) endpoint() string {
	base := c.provider.BaseURL
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	return base + "/chat/completions"
}

func (c *openAIClient) Generate(ctx context.Context, req Request) (*Response, error) {
	type oaTool struct {
		Type     string `json:"type"`
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description,omitempty"`
			Parameters  json.RawMessage `json:"parameters,omitempty"`
		} `json:"function"`
	}
	// OpenAI wire format for tool calls (not the provider-agnostic shape used
	// by ai.Message): {"id": "...", "type": "function", "function": {...}}.
	type oaToolCall struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	type oaMessage struct {
		Role       string       `json:"role"`
		Content    any          `json:"content,omitempty"`
		ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
		ToolCallID string       `json:"tool_call_id,omitempty"`
		Name       string       `json:"name,omitempty"`
	}
	msgs := []oaMessage{}
	if req.System != "" {
		msgs = append(msgs, oaMessage{Role: "system", Content: req.System})
	}
	for _, m := range req.Messages {
		om := oaMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		if m.Role != "tool" {
			// OpenAI's tool message schema only has role/content/tool_call_id;
			// a name is not part of it and strict gateways reject it.
			om.Name = m.Name
		}
		if m.Role == "assistant" {
			for _, tc := range m.ToolCalls {
				args := tc.Arguments
				if args == "" {
					args = "{}"
				}
				var call oaToolCall
				call.ID = tc.ID
				call.Type = "function"
				call.Function.Name = tc.Name
				call.Function.Arguments = args
				om.ToolCalls = append(om.ToolCalls, call)
			}
			if len(m.ToolCalls) > 0 && m.Content == "" {
				om.Content = nil
			}
		}
		msgs = append(msgs, om)
	}
	body := map[string]any{
		"model":    req.Model,
		"messages": msgs,
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if len(req.Tools) > 0 {
		tools := make([]oaTool, 0, len(req.Tools))
		for _, t := range req.Tools {
			var tool oaTool
			tool.Type = "function"
			tool.Function.Name = t.Name
			tool.Function.Description = t.Description
			tool.Function.Parameters = t.Parameters
			tools = append(tools, tool)
		}
		body["tools"] = tools
	}

	data, err := postJSON(ctx, c.endpoint(), map[string]string{
		"Authorization": "Bearer " + c.provider.Secrets.Key,
	}, body)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content   *string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("decode provider response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("provider returned no choices")
	}
	choice := parsed.Choices[0]
	text := ""
	if choice.Message.Content != nil {
		text = *choice.Message.Content
	}
	calls := []ToolCall{}
	for _, tc := range choice.Message.ToolCalls {
		calls = append(calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	return &Response{
		Text:       text,
		ToolCalls:  calls,
		StopReason: choice.FinishReason,
		Usage: Usage{
			InputTokens:  parsed.Usage.PromptTokens,
			OutputTokens: parsed.Usage.CompletionTokens,
			TotalTokens:  parsed.Usage.TotalTokens,
		},
		Message: Message{Role: "assistant", Content: text, ToolCalls: calls},
	}, nil
}

// anthropicClient talks to the Anthropic Messages API.
type anthropicClient struct{ provider Provider }

func (c *anthropicClient) endpoint() string {
	base := c.provider.BaseURL
	if base == "" {
		base = "https://api.anthropic.com"
	}
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/v1/messages") {
		return base
	}
	return base + "/v1/messages"
}

func (c *anthropicClient) Generate(ctx context.Context, req Request) (*Response, error) {
	type contentBlock struct {
		Type      string          `json:"type"`
		Text      string          `json:"text,omitempty"`
		ID        string          `json:"id,omitempty"`
		Name      string          `json:"name,omitempty"`
		Input     json.RawMessage `json:"input,omitempty"`
		ToolUseID string          `json:"tool_use_id,omitempty"`
		Content   string          `json:"content,omitempty"`
		IsError   bool            `json:"is_error,omitempty"`
	}
	type antMessage struct {
		Role    string         `json:"role"`
		Content []contentBlock `json:"content"`
	}
	msgs := []antMessage{}
	for _, m := range req.Messages {
		switch m.Role {
		case "assistant":
			blocks := []contentBlock{}
			if m.Content != "" {
				blocks = append(blocks, contentBlock{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				input := json.RawMessage(tc.Arguments)
				if len(input) == 0 {
					input = json.RawMessage(`{}`)
				}
				blocks = append(blocks, contentBlock{Type: "tool_use", ID: tc.ID, Name: tc.Name, Input: input})
			}
			msgs = append(msgs, antMessage{Role: "assistant", Content: blocks})
		case "tool":
			msgs = append(msgs, antMessage{Role: "user", Content: []contentBlock{{
				Type: "tool_result", ToolUseID: m.ToolCallID, Content: m.Content,
			}}})
		default:
			msgs = append(msgs, antMessage{Role: "user", Content: []contentBlock{{Type: "text", Text: m.Content}}})
		}
	}

	body := map[string]any{
		"model":      req.Model,
		"messages":   msgs,
		"max_tokens": req.MaxTokens,
	}
	if body["max_tokens"] == 0 {
		body["max_tokens"] = 1024
	}
	if req.System != "" {
		body["system"] = req.System
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if len(req.Tools) > 0 {
		tools := []map[string]any{}
		for _, t := range req.Tools {
			var schema any = map[string]any{"type": "object", "properties": map[string]any{}}
			if len(t.Parameters) > 0 {
				var parsed any
				if err := json.Unmarshal(t.Parameters, &parsed); err == nil {
					schema = parsed
				}
			}
			tools = append(tools, map[string]any{
				"name":         t.Name,
				"description":  t.Description,
				"input_schema": schema,
			})
		}
		body["tools"] = tools
	}

	data, err := postJSON(ctx, c.endpoint(), map[string]string{
		"x-api-key":         c.provider.Secrets.Key,
		"anthropic-version": "2023-06-01",
	}, body)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("decode provider response: %w", err)
	}
	text := ""
	calls := []ToolCall{}
	for _, block := range parsed.Content {
		switch block.Type {
		case "text":
			text += block.Text
		case "tool_use":
			args := string(block.Input)
			if args == "" {
				args = "{}"
			}
			calls = append(calls, ToolCall{ID: block.ID, Name: block.Name, Arguments: args})
		}
	}
	return &Response{
		Text:       text,
		ToolCalls:  calls,
		StopReason: parsed.StopReason,
		Usage: Usage{
			InputTokens:  parsed.Usage.InputTokens,
			OutputTokens: parsed.Usage.OutputTokens,
			TotalTokens:  parsed.Usage.InputTokens + parsed.Usage.OutputTokens,
		},
		Message: Message{Role: "assistant", Content: text, ToolCalls: calls},
	}, nil
}
