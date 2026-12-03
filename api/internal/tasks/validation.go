package tasks

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// Output configuration actions.
const (
	ActionLog        = "log"
	ActionStructured = "structured"
	ActionEmail      = "email"
	ActionWebhook    = "webhook"
	ActionTask       = "task"
)

// Limits shared with the Node implementation (Appendix B).
const (
	MaxSchemaSizeChars = 10000
	MaxSchemaDepth     = 20
	MaxChainDepth      = 5
)

// OutputConfig is the tasks.output_config JSONB shape.
type OutputConfig struct {
	Action string         `json:"action"`
	Config map[string]any `json:"config"`
}

// ParseOutputConfig decodes an output_config value. It returns nil for an
// absent/null value.
func ParseOutputConfig(raw json.RawMessage) (*OutputConfig, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var cfg OutputConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	if cfg.Config == nil {
		cfg.Config = map[string]any{}
	}
	return &cfg, nil
}

// Slugify reproduces the exact slug generation of the Node API:
//
//	name.toLowerCase().replace(/\s+/g, '-').replace(/[^a-z0-9\-]/g, '')
//
// It is intentionally lossy: no trimming, whitespace runs collapse to a single
// dash, and every character outside [a-z0-9-] is removed.
func Slugify(name string) string {
	lowered := strings.ToLower(name)
	var b strings.Builder
	inSpace := false
	for _, r := range lowered {
		if unicode.IsSpace(r) {
			if !inSpace {
				b.WriteByte('-')
				inSpace = true
			}
			continue
		}
		inSpace = false
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// TaskSlug builds `<username>/<slugify(name)>`.
func TaskSlug(username, name string) string { return username + "/" + Slugify(name) }

// GetJSONDepth mirrors getJsonDepth: primitives are depth 0 and each nesting
// level adds one, taking the maximum over children.
func GetJSONDepth(v any, currentDepth int) int {
	switch value := v.(type) {
	case map[string]any:
		if len(value) == 0 {
			return currentDepth
		}
		max := currentDepth
		for _, child := range value {
			if d := GetJSONDepth(child, currentDepth+1); d > max {
				max = d
			}
		}
		return max
	case []any:
		if len(value) == 0 {
			return currentDepth
		}
		max := currentDepth
		for _, child := range value {
			if d := GetJSONDepth(child, currentDepth+1); d > max {
				max = d
			}
		}
		return max
	default:
		return currentDepth
	}
}

var taskSlugPattern = regexp.MustCompile(`^[a-z0-9_-]+/[a-z0-9_-]+$`)

// ValidateOutputConfig reproduces tasks.ts validateOutputConfig. It returns
// the exact error message or "" when the configuration is valid.
func ValidateOutputConfig(cfg *OutputConfig) string {
	if cfg == nil {
		return ""
	}
	action := cfg.Action
	config := cfg.Config
	if config == nil {
		config = map[string]any{}
	}

	if action == ActionEmail && !truthyString(config["email"]) {
		return "Email address is required for email output"
	}

	if action == ActionWebhook {
		rawURL, _ := config["url"].(string)
		if rawURL == "" {
			return "URL is required for webhook output"
		}
		if ok, msg := ValidateWebhookURLFormat(rawURL); !ok {
			return msg
		}
	}

	if action == ActionTask {
		slug, _ := config["task"].(string)
		if slug == "" {
			return "Target task slug is required for task output"
		}
		if !taskSlugPattern.MatchString(slug) {
			return "Task slug must be in format: username/taskname"
		}
	}

	if schema, ok := config["schema"].(string); ok && schema != "" {
		var parsed any
		if err := json.Unmarshal([]byte(schema), &parsed); err != nil {
			return "Invalid JSON schema"
		}
		if len(schema) > MaxSchemaSizeChars {
			return fmt.Sprintf("Schema exceeds maximum size of %d bytes", MaxSchemaSizeChars)
		}
		if depth := GetJSONDepth(parsed, 0); depth > MaxSchemaDepth {
			return fmt.Sprintf("Schema exceeds maximum nesting depth of %d", MaxSchemaDepth)
		}
	}

	return ""
}

func truthyString(v any) bool {
	s, ok := v.(string)
	return ok && s != ""
}

// ValidateWebhookURLFormat reproduces validateWebhookUrlFormat: save-time
// validation with no DNS resolution.
func ValidateWebhookURLFormat(rawURL string) (bool, string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false, "Invalid webhook URL format"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false, "Webhook URL must use HTTP or HTTPS protocol"
	}
	hostname := webhookHostname(u)
	if len(hostname) >= 255 {
		return false, fmt.Sprintf("Webhook URL blocked: hostname too long (%d chars)", len(hostname))
	}
	return true, ""
}

// webhookHostname returns the hostname with the same shape as the WHATWG URL
// `hostname` property (lowercased, IPv6 in brackets, no port).
func webhookHostname(u *url.URL) string {
	host := u.Hostname()
	if strings.Contains(u.Host, "[") {
		host = "[" + host + "]"
	}
	return strings.ToLower(host)
}

// webhookURLPort returns the effective port of a parsed URL, mirroring the
// WHATWG URL `port` property (explicit default ports are normalised away).
func webhookURLPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	if u.Scheme == "https" && port == "443" {
		return "443"
	}
	if u.Scheme == "http" && port == "80" {
		return "80"
	}
	return port
}
