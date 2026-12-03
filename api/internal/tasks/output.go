package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/email"
)

// DefaultOutputSchema is the schema used by log/webhook/task output tools when
// no custom schema is configured.
const defaultOutputSchemaJSON = `{"type":"object","properties":{"result":{"description":"The result of the task","type":"string"}},"required":["result"]}`

// emailOutputSchema is the schema for the email output tool.
const emailOutputSchemaJSON = `{"type":"object","properties":{"body":{"type":"string","description":"The body of the email"}},"required":["body"]}`

// OutputToolDef is the provider-agnostic tool definition used to force the
// output action call.
type OutputToolDef struct {
	Action      string
	Name        string
	Description string
	Parameters  json.RawMessage
}

// OutputRun is the subset of a run required by output actions.
type OutputRun struct {
	ID       string
	Name     string
	Slug     string
	TaskID   string
	TaskName string
	Payload  map[string]any
}

// OutputDeps bundles the dependencies of output actions.
type OutputDeps struct {
	DB        *database.DB
	Config    *config.Config
	Log       *slog.Logger
	Email     *email.Service
	Validator *WebhookValidator
	Now       func() time.Time
	HTTP      *http.Client
}

func (d *OutputDeps) now() time.Time {
	if d != nil && d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *OutputDeps) log() *slog.Logger {
	if d == nil || d.Log == nil {
		return slog.Default()
	}
	return d.Log
}

func (d *OutputDeps) emailService() *email.Service {
	if d != nil && d.Email != nil {
		return d.Email
	}
	return email.New(d.Config, d.log())
}

func (d *OutputDeps) validator() *WebhookValidator {
	if d != nil && d.Validator != nil {
		return d.Validator
	}
	return NewWebhookValidator(d.Config, d.log())
}

// ParseOutputSchema mirrors parseSchema: strings are JSON-parsed (falling back
// to the default schema), objects are used as-is, everything else falls back.
func ParseOutputSchema(schema any) any {
	if schema == nil {
		return defaultOutputSchema()
	}
	switch v := schema.(type) {
	case string:
		var parsed any
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			return defaultOutputSchema()
		}
		return parsed
	case map[string]any:
		return v
	default:
		return defaultOutputSchema()
	}
}

func defaultOutputSchema() any {
	var v any
	_ = json.Unmarshal([]byte(defaultOutputSchemaJSON), &v)
	return v
}

func schemaJSON(schema any) json.RawMessage {
	raw, err := json.Marshal(schema)
	if err != nil {
		return json.RawMessage(defaultOutputSchemaJSON)
	}
	return raw
}

// CreateOutputToolDef mirrors createOutputToolDef: dispatch on action and
// build the tool definition (description + input schema).
func (d *OutputDeps) CreateOutputToolDef(ctx context.Context, cfg *OutputConfig) (*OutputToolDef, error) {
	action := ActionLog
	if cfg != nil && cfg.Action != "" {
		action = cfg.Action
	}
	switch action {
	case ActionLog:
		return &OutputToolDef{
			Action:      ActionLog,
			Name:        "output",
			Description: "Returns a result",
			Parameters:  schemaJSON(defaultOutputSchema()),
		}, nil
	case ActionStructured:
		return &OutputToolDef{
			Action:      ActionStructured,
			Name:        "output",
			Description: "Returns a result",
			Parameters:  schemaJSON(ParseOutputSchema(configValue(cfg, "schema"))),
		}, nil
	case ActionEmail:
		return &OutputToolDef{
			Action:      ActionEmail,
			Name:        "output",
			Description: "sends an email",
			Parameters:  json.RawMessage(emailOutputSchemaJSON),
		}, nil
	case ActionWebhook:
		schema := defaultOutputSchema()
		if configValue(cfg, "schema") != nil {
			schema = ParseOutputSchema(configValue(cfg, "schema"))
		}
		return &OutputToolDef{
			Action:      ActionWebhook,
			Name:        "output",
			Description: "Send result to webhook URL",
			Parameters:  schemaJSON(schema),
		}, nil
	case ActionTask:
		schema := defaultOutputSchema()
		if d != nil && d.DB != nil {
			if target, _ := configValue(cfg, "task").(string); target != "" {
				var template string
				if err := d.DB.QueryRow(ctx,
					`SELECT prompt_template FROM tasks WHERE slug = $1 AND is_active = true`, target,
				).Scan(&template); err == nil {
					if extracted := schemaFromTemplate(template); extracted != nil {
						schema = extracted
					}
				}
			}
		}
		return &OutputToolDef{
			Action:      ActionTask,
			Name:        "output",
			Description: "Chain to another task",
			Parameters:  schemaJSON(schema),
		}, nil
	default:
		return nil, fmt.Errorf("Unknown action: %s", action)
	}
}

func configValue(cfg *OutputConfig, key string) any {
	if cfg == nil || cfg.Config == nil {
		return nil
	}
	return cfg.Config[key]
}

var templateVariableRe = regexp.MustCompile(`\{\{([^}]+)\}\}`)

// schemaFromTemplate extracts Mustache variables from the target task's
// prompt_template, mirroring TaskOutputTool.toolDef.
func schemaFromTemplate(template string) any {
	matches := templateVariableRe.FindAllStringSubmatch(template, -1)
	properties := map[string]any{}
	required := []string{}
	seen := map[string]struct{}{}
	var order []string
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		name := strings.TrimSpace(match[1])
		if strings.HasPrefix(name, "#") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, ">") {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		order = append(order, name)
	}
	if len(order) == 0 {
		return nil
	}
	for _, name := range order {
		properties[name] = map[string]any{
			"type":        "string",
			"description": "Value for " + name,
		}
		required = append(required, name)
	}
	return map[string]any{"type": "object", "properties": properties, "required": required}
}

// OutputTool executes an output action.
type OutputTool interface {
	Call(ctx context.Context, toolName string, args map[string]any) error
}

// CreateOutputTool mirrors createOutputTool: construct the callable for the
// configured action.
func (d *OutputDeps) CreateOutputTool(run OutputRun, cfg *OutputConfig) (OutputTool, error) {
	action := ActionLog
	if cfg != nil && cfg.Action != "" {
		action = cfg.Action
	}
	switch action {
	case ActionEmail:
		to, _ := configValue(cfg, "email").(string)
		return &emailOutputTool{deps: d, run: run, to: to}, nil
	case ActionWebhook:
		rawURL, _ := configValue(cfg, "url").(string)
		return &webhookOutputTool{deps: d, url: rawURL, headers: webhookHeaders(configValue(cfg, "headers"))}, nil
	case ActionTask:
		target, _ := configValue(cfg, "task").(string)
		return &taskOutputTool{deps: d, run: run, targetSlug: target}, nil
	case ActionStructured, ActionLog:
		return &noopOutputTool{}, nil
	default:
		return nil, fmt.Errorf("Unknown action: %s", action)
	}
}

// webhookHeaders mirrors `headers || {'Content-Type':'application/json'}`: an
// explicitly supplied empty object suppresses the default content type.
func webhookHeaders(v any) map[string]string {
	if v == nil {
		return map[string]string{"Content-Type": "application/json"}
	}
	out := map[string]string{}
	if m, ok := v.(map[string]any); ok {
		for key, value := range m {
			if s, ok := value.(string); ok {
				out[key] = s
			}
		}
	}
	return out
}

type noopOutputTool struct{}

func (n *noopOutputTool) Call(context.Context, string, map[string]any) error { return nil }

type emailOutputTool struct {
	deps *OutputDeps
	run  OutputRun
	to   string
}

func (t *emailOutputTool) Call(ctx context.Context, _ string, args map[string]any) error {
	body := ""
	if v, ok := args["body"]; ok && v != nil {
		if s, ok := v.(string); ok {
			body = s
		} else {
			body = fmt.Sprint(v)
		}
	}
	formattedDate := t.deps.now().Format("January 2, 2006")
	taskName := t.run.TaskName
	if taskName == "" {
		taskName = "Task"
	}
	subject := taskName + " - " + formattedDate
	result := t.deps.emailService().Send(ctx, email.Params{
		To:       t.to,
		Subject:  subject,
		Body:     body,
		RunID:    t.run.ID,
		TaskName: taskName,
	})
	if !result.Success {
		message := result.Error
		if message == "" {
			message = "Failed to send email"
		}
		t.deps.log().Error("email sending failed", "run_id", t.run.ID, "to", t.to, "error", result.Error)
		return fmt.Errorf("Failed to send email: %s", message)
	}
	t.deps.log().Info("email sent successfully", "run_id", t.run.ID, "to", t.to)
	return nil
}

type webhookOutputTool struct {
	deps    *OutputDeps
	url     string
	headers map[string]string
}

func (t *webhookOutputTool) Call(ctx context.Context, _ string, args map[string]any) error {
	if msg := t.deps.validator().ValidateURL(ctx, t.url); msg != "" {
		t.deps.log().Error("webhook validation failed", "url", t.url, "error", msg)
		return fmt.Errorf("Webhook validation failed: %s", msg)
	}
	body, err := json.Marshal(args)
	if err != nil {
		body = []byte("{}")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, t.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("Webhook request failed: %s", err.Error())
	}
	for key, value := range t.headers {
		req.Header.Set(key, value)
	}
	client := t.deps.HTTP
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Webhook request failed: %s", err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		statusText := http.StatusText(resp.StatusCode)
		t.deps.log().Error("webhook request failed", "url", t.url, "status", resp.StatusCode, "status_text", statusText)
		return fmt.Errorf("Webhook request failed: %d %s", resp.StatusCode, statusText)
	}
	t.deps.log().Info("webhook request successful", "url", t.url)
	return nil
}

type taskOutputTool struct {
	deps       *OutputDeps
	run        OutputRun
	targetSlug string
}

func (t *taskOutputTool) Call(ctx context.Context, _ string, args map[string]any) error {
	var (
		taskID     string
		profileID  *string
		providerID *string
	)
	err := t.deps.DB.QueryRow(ctx,
		`SELECT id, default_profile_id, default_model_provider_id FROM tasks WHERE slug = $1 AND is_active = true`,
		t.targetSlug,
	).Scan(&taskID, &profileID, &providerID)
	if err != nil {
		t.deps.log().Error("target task not found or inactive", "target_task_slug", t.targetSlug)
		return fmt.Errorf("Target task not found or inactive: %s", t.targetSlug)
	}

	runName := fmt.Sprintf("task-output-%d", t.deps.now().UnixMilli())
	payload := args
	if payload == nil {
		payload = map[string]any{}
	}
	var newRunID string
	err = t.deps.DB.QueryRow(ctx, `
		INSERT INTO runs (task_id, name, slug, profile_id, model_provider_id, payload, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'pending')
		ON CONFLICT (task_id, name) DO NOTHING
		RETURNING id`,
		taskID, runName, t.targetSlug+"/"+runName, profileID, providerID, payload,
	).Scan(&newRunID)
	if err != nil {
		if database.IsNoRows(err) {
			t.deps.log().Warn("task chain: run already exists (conflict)", "source_run_id", t.run.ID, "target_task_slug", t.targetSlug, "run_name", runName)
			return nil
		}
		return err
	}
	t.deps.log().Info("task chain: created new run in target task", "source_run_id", t.run.ID, "target_task_slug", t.targetSlug, "new_run_id", newRunID)
	return nil
}
