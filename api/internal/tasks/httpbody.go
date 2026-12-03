package tasks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"mcp-relay/api/internal/httpx"
)

// DecodeObjectBody implements the Fastify body semantics used by the task
// routes: the body must be a JSON object; an absent/empty body, an array or a
// JSON string yields `400 {"error":"Validation Error","message":"body must be
// object"}`; unsupported content types with a body yield 415.
func DecodeObjectBody(r *http.Request) (map[string]json.RawMessage, error) {
	if r.Body == nil {
		return nil, httpx.Validation("body must be object")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, httpx.MaxJSONBodyBytes+1))
	if err != nil {
		return nil, httpx.BadRequest("Invalid request body")
	}
	if int64(len(raw)) > httpx.MaxJSONBodyBytes {
		return nil, &httpx.Error{Status: http.StatusRequestEntityTooLarge, Body: map[string]any{"error": "Request body is too large"}}
	}

	contentType := r.Header.Get("Content-Type")
	media := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	empty := len(strings.TrimSpace(string(raw))) == 0

	switch media {
	case "", "application/json":
		// Parsed below.
	case "text/plain":
		// Fastify parses text/plain as a raw string, which fails an object schema.
		return nil, httpx.Validation("body must be object")
	default:
		if !empty {
			return nil, &httpx.Error{Status: http.StatusUnsupportedMediaType, Body: map[string]any{
				"error": "Unsupported Media Type: " + contentType,
			}}
		}
		return nil, httpx.Validation("body must be object")
	}

	if empty {
		return nil, httpx.Validation("body must be object")
	}

	var probe any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, httpx.NewError(http.StatusBadRequest, "Body is not valid JSON but content-type is set to 'application/json'")
	}
	if _, ok := probe.(map[string]any); !ok {
		return nil, httpx.Validation("body must be object")
	}

	body := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, httpx.Validation("body must be object")
	}
	return body, nil
}

// Body is a decoded JSON object body with AJV-style validation helpers.
type Body map[string]json.RawMessage

// Has reports whether the field is present.
func (b Body) Has(name string) bool {
	_, ok := b[name]
	return ok
}

// Raw returns the raw JSON for a field.
func (b Body) Raw(name string) json.RawMessage { return b[name] }

// Require checks a required property.
func (b Body) Require(name string) error {
	if !b.Has(name) {
		return httpx.Validation(fmt.Sprintf("body must have required property '%s'", name))
	}
	return nil
}

func isJSONNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

// String decodes a string field. present=false when absent.
func (b Body) String(name, path string) (string, bool, error) {
	raw, ok := b[name]
	if !ok {
		return "", false, nil
	}
	if isJSONNull(raw) {
		return "", true, httpx.Validation(path + " must be string")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", true, httpx.Validation(path + " must be string")
	}
	return s, true, nil
}

// Bool decodes a boolean field (accepting "true"/"false" like AJV coercion).
func (b Body) Bool(name, path string) (bool, bool, error) {
	raw, ok := b[name]
	if !ok {
		return false, false, nil
	}
	if isJSONNull(raw) {
		return false, true, httpx.Validation(path + " must be boolean")
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err == nil {
		return v, true, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		switch s {
		case "true":
			return true, true, nil
		case "false":
			return false, true, nil
		}
	}
	return false, true, httpx.Validation(path + " must be boolean")
}

// Number decodes a numeric field, coercing numeric strings (AJV coerceTypes).
func (b Body) Number(name, path string) (float64, bool, error) {
	raw, ok := b[name]
	if !ok {
		return 0, false, nil
	}
	if isJSONNull(raw) {
		return 0, true, httpx.Validation(path + " must be number")
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return f, true, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		var n json.Number
		if err := json.Unmarshal([]byte(s), &n); err == nil {
			if parsed, err := n.Float64(); err == nil {
				return parsed, true, nil
			}
		}
	}
	return 0, true, httpx.Validation(path + " must be number")
}

// Object decodes a nested object field.
func (b Body) Object(name, path string) (Body, bool, error) {
	raw, ok := b[name]
	if !ok {
		return nil, false, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, true, httpx.Validation(path + " must be object")
	}
	return Body(obj), true, nil
}

// Any decodes a field into a generic JSON value.
func (b Body) Any(name string) (any, bool, error) {
	raw, ok := b[name]
	if !ok {
		return nil, false, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, true, httpx.Validation("body/" + name + " must be valid JSON")
	}
	return v, true, nil
}

// MinLength validates the AJV minLength message.
func MinLength(path, value string, min int) error {
	if len([]rune(value)) < min {
		return httpx.Validation(fmt.Sprintf("%s must NOT have fewer than %d characters", path, min))
	}
	return nil
}

// MaxLength validates the AJV maxLength message.
func MaxLength(path, value string, max int) error {
	if len([]rune(value)) > max {
		return httpx.Validation(fmt.Sprintf("%s must NOT have more than %d characters", path, max))
	}
	return nil
}

// Minimum validates the AJV minimum message.
func Minimum(path string, value, min float64) error {
	if value < min {
		return httpx.Validation(fmt.Sprintf("%s must be >= %s", path, trimNumber(min)))
	}
	return nil
}

// Maximum validates the AJV maximum message.
func Maximum(path string, value, max float64) error {
	if value > max {
		return httpx.Validation(fmt.Sprintf("%s must be <= %s", path, trimNumber(max)))
	}
	return nil
}

func trimNumber(f float64) string {
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%f", f), "0"), ".")
}

var uuidRe = regexp.MustCompile(`^(?:urn:uuid:)?[0-9a-fA-F]{8}-(?:[0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$`)

// FormatUUID validates the AJV `uuid` format.
func FormatUUID(path, value string) error {
	if !uuidRe.MatchString(value) {
		return httpx.Validation(path + ` must match format "uuid"`)
	}
	return nil
}

var emailRe = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// FormatEmail validates the AJV `email` format (ajv-formats-compatible enough
// for task output addresses).
func FormatEmail(path, value string) error {
	if !emailRe.MatchString(value) {
		return httpx.Validation(path + ` must match format "email"`)
	}
	return nil
}

// FormatURI validates the AJV `uri` format.
func FormatURI(path, value string) error {
	u, err := url.Parse(value)
	if err != nil || u.Scheme == "" || strings.ContainsAny(value, " \t\n") {
		return httpx.Validation(path + ` must match format "uri"`)
	}
	return nil
}

// Enum validates the AJV enum message.
func Enum(path, value string, allowed ...string) error {
	for _, candidate := range allowed {
		if value == candidate {
			return nil
		}
	}
	return httpx.Validation(path + " must be equal to one of the allowed values")
}
