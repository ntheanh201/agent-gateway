// Package httpx contains the HTTP plumbing shared by every handler: JSON
// responses with Node-compatible timestamps, errors, request decoding, query
// helpers, middleware and static-file serving.
package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MaxJSONBodyBytes mirrors Fastify's default 1 MiB JSON body limit.
const MaxJSONBodyBytes = 1 << 20

// MaxMultipartBytes mirrors the 2 MiB logo upload limit.
const MaxMultipartBytes = 2 * 1024 * 1024

// Time formats a nullable timestamp the way JSON.stringify(new Date()) does:
// UTC with exactly three fractional digits, or null when unset.
func Time(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ISOString(*t)
}

// ISOString formats t exactly like a JavaScript Date's toISOString().
func ISOString(t time.Time) string {
	return t.UTC().Truncate(time.Millisecond).Format("2006-01-02T15:04:05.000Z")
}

// NowISO returns the current time in JS ISO format.
func NowISO() string { return ISOString(time.Now()) }

// Ptr returns a pointer to v.
func Ptr[T any](v T) *T { return &v }

// JSON writes v as JSON with the given status.
func JSON(w http.ResponseWriter, status int, v any) {
	buf, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"Internal Server Error"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf)
}

// Raw writes bytes with the given status and content type.
func Raw(w http.ResponseWriter, status int, contentType string, body []byte) {
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// Error is an application error with an associated HTTP status.
type Error struct {
	Status  int
	Message string
	// Body, when non-nil, is serialized verbatim.
	Body any
	// Validation marks Fastify-style schema validation failures.
	Validation bool
}

func (e *Error) Error() string { return e.Message }

// NewError builds an Error.
func NewError(status int, message string) *Error {
	return &Error{Status: status, Message: message}
}

// BadRequest builds a 400 error.
func BadRequest(message string) *Error { return NewError(http.StatusBadRequest, message) }

// NotFound builds a 404 error.
func NotFound(message string) *Error { return NewError(http.StatusNotFound, message) }

// Unauthorized builds a 401 error.
func Unauthorized(message string) *Error { return NewError(http.StatusUnauthorized, message) }

// Forbidden builds a 403 error.
func Forbidden(message string) *Error { return NewError(http.StatusForbidden, message) }

// Validation builds a Fastify-compatible validation error.
func Validation(message string) *Error {
	return &Error{Status: http.StatusBadRequest, Message: message, Validation: true}
}

// WriteError serializes err in the same shape as the original error handler.
func WriteError(w http.ResponseWriter, err error) {
	var e *Error
	if !errors.As(err, &e) {
		JSON(w, http.StatusInternalServerError, map[string]any{"error": "Internal Server Error"})
		return
	}
	if e.Body != nil {
		JSON(w, e.Status, e.Body)
		return
	}
	// Fastify's default error serialization is what the original API emits in
	// practice (its custom onError handler is shadowed by the routes).
	if e.Validation {
		JSON(w, e.Status, map[string]any{
			"statusCode": e.Status,
			"code":       "FST_ERR_VALIDATION",
			"error":      "Bad Request",
			"message":    e.Message,
		})
		return
	}
	JSON(w, e.Status, map[string]any{
		"statusCode": e.Status,
		"error":      http.StatusText(e.Status),
		"message":    e.Message,
	})
}

// DecodeJSON decodes a JSON request body. Empty bodies decode to an empty map,
// matching Fastify's content-type parser used by the logout route.
func DecodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	limited := io.LimitReader(r.Body, MaxJSONBodyBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return BadRequest("Invalid request body")
	}
	if int64(len(body)) > MaxJSONBodyBytes {
		return NewError(http.StatusRequestEntityTooLarge, "Request body is too large")
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		body = []byte("{}")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return BadRequest("Invalid request body")
	}
	return nil
}

// DecodeMap decodes a JSON object body into a map.
func DecodeMap(r *http.Request) (map[string]any, error) {
	out := map[string]any{}
	if err := DecodeJSON(r, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// PathParam returns a chi URL parameter.
func PathParam(r *http.Request, name string) string {
	return chiURLParam(r, name)
}

// Query returns a query parameter or the fallback when absent.
func Query(r *http.Request, name, fallback string) string {
	if v, ok := r.URL.Query()[name]; ok && len(v) > 0 {
		return v[0]
	}
	return fallback
}

// QueryInt parses an integer query parameter, returning fallback when absent
// and an error when present but invalid.
func QueryInt(r *http.Request, name string, fallback int) (int, error) {
	raw := Query(r, name, "")
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, Validation(fmt.Sprintf("querystring/%s must be integer", name))
	}
	return n, nil
}

// QueryBool parses common boolean spellings.
func QueryBool(r *http.Request, name string, fallback bool) bool {
	raw := strings.ToLower(Query(r, name, ""))
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return fallback
}

// StringOr returns the string at key, or fallback.
func StringOr(m map[string]any, key, fallback string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return fallback
}

// String returns the string at key, or "".
func String(m map[string]any, key string) string { return StringOr(m, key, "") }

// IsEmptyJSONObject reports whether v is nil or an empty object.
func IsEmptyJSONObject(v map[string]any) bool { return len(v) == 0 }
