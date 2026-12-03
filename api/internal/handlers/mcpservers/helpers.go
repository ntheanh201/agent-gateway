package mcpservers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// maskSecrets mirrors src/handlers/mcp-servers.ts maskSecrets: keys containing
// (case-insensitively) one of the secret field names have non-empty string
// values replaced with ***MASKED***; every other nested object/array is walked.
func maskSecrets(obj any) any {
	switch v := obj.(type) {
	case nil:
		return nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, value := range v {
			if isSecretKey(key) {
				if s, ok := value.(string); ok && s != "" {
					out[key] = "***MASKED***"
				} else {
					out[key] = value
				}
				continue
			}
			out[key] = maskSecrets(value)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, value := range v {
			out[i] = maskSecrets(value)
		}
		return out
	default:
		return obj
	}
}

var secretFields = []string{"clientSecret", "access_token", "refresh_token", "api_key", "password", "secret"}

func isSecretKey(key string) bool {
	lower := strings.ToLower(key)
	for _, field := range secretFields {
		if strings.Contains(lower, strings.ToLower(field)) {
			return true
		}
	}
	return false
}

// decodeJSONObject parses a jsonb value into an object, defaulting to {}.
func decodeJSONObject(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 || string(raw) == "null" {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	if out == nil {
		return map[string]any{}
	}
	return out
}

// decodeJSONValue parses a jsonb value that may be a JSON object or a JSON
// string containing an object (the original code handles both).
func decodeJSONValue(raw []byte) (any, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	if s, ok := value.(string); ok {
		var parsed any
		if err := json.Unmarshal([]byte(s), &parsed); err != nil {
			return nil, err
		}
		return parsed, nil
	}
	return value, nil
}

func decodeJSONArray(raw []byte) []any {
	out := []any{}
	if len(raw) == 0 || string(raw) == "null" {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return []any{}
	}
	if out == nil {
		return []any{}
	}
	return out
}

func nullableString(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func randomUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:])
}

// logoExtension mirrors generateLogoKey's filename.split('.').pop() fallback.
func logoExtension(filename string) string {
	if filename != "" && strings.Contains(filename, ".") {
		parts := strings.Split(filename, ".")
		return parts[len(parts)-1]
	}
	return "jpg"
}

func logoObjectKey(serverID, filename string) string {
	return "logos/" + serverID + "/" + itoa(time.Now().UnixMilli()) + "." + logoExtension(filename)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// logoContentTypeCreate maps a filename suffix to a content type, exactly like
// the create route (.png/.gif/.webp/.svg, everything else jpeg).
func logoContentTypeCreate(filename string) string {
	filename = strings.ToLower(filename)
	switch {
	case strings.HasSuffix(filename, ".png"):
		return "image/png"
	case strings.HasSuffix(filename, ".gif"):
		return "image/gif"
	case strings.HasSuffix(filename, ".webp"):
		return "image/webp"
	case strings.HasSuffix(filename, ".svg"):
		return "image/svg+xml"
	default:
		return "image/jpeg"
	}
}

// logoContentTypeUpdate maps a filename suffix to a content type, exactly like
// the update route (.png/.jpg/.jpeg/.gif/.webp/.svg, everything else jpeg).
func logoContentTypeUpdate(filename string) string {
	filename = strings.ToLower(filename)
	switch {
	case strings.HasSuffix(filename, ".png"):
		return "image/png"
	case strings.HasSuffix(filename, ".jpg") || strings.HasSuffix(filename, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(filename, ".gif"):
		return "image/gif"
	case strings.HasSuffix(filename, ".webp"):
		return "image/webp"
	case strings.HasSuffix(filename, ".svg"):
		return "image/svg+xml"
	default:
		return "image/jpeg"
	}
}

const maxLogoBytes = 2 * 1024 * 1024

var errNotMultipart = &uploadError{status: http.StatusNotAcceptable, message: "the request is not multipart"}

type uploadError struct {
	status  int
	message string
}

func (e *uploadError) Error() string { return e.message }

type parsedForm struct {
	fields       map[string]any
	logo         []byte
	logoFilename string
	logoMIME     string
}

// parseMultipart reads the multipart body. createMode enables the create
// route's MIME allow-list. Files larger than the 2 MiB plugin limit are
// rejected with the @fastify/multipart error (413 "request file too large").
func parseMultipart(r *http.Request, createMode bool) (*parsedForm, error) {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		return nil, errNotMultipart
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, &uploadError{status: http.StatusBadRequest, message: "Invalid multipart body"}
	}
	form := &parsedForm{fields: map[string]any{}}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, &uploadError{status: http.StatusBadRequest, message: "Invalid multipart body"}
		}
		if part.FileName() != "" && part.FormName() == "logo" {
			data, err := io.ReadAll(io.LimitReader(part, maxLogoBytes+1))
			_ = part.Close()
			if err != nil {
				return nil, &uploadError{status: http.StatusBadRequest, message: "Invalid multipart body"}
			}
			if len(data) > maxLogoBytes {
				return nil, &uploadError{status: http.StatusRequestEntityTooLarge, message: "request file too large"}
			}
			form.logo = data
			form.logoFilename = part.FileName()
			form.logoMIME = part.Header.Get("Content-Type")
			if createMode {
				switch form.logoMIME {
				case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp", "image/svg+xml":
				default:
					return nil, &uploadError{
						status:  http.StatusBadRequest,
						message: "Invalid file type. Only PNG, JPEG, GIF, WebP, and SVG are allowed.",
					}
				}
			}
			continue
		}
		value, err := io.ReadAll(io.LimitReader(part, 8<<20))
		_ = part.Close()
		if err != nil {
			return nil, &uploadError{status: http.StatusBadRequest, message: "Invalid multipart body"}
		}
		name := part.FormName()
		switch name {
		case "auth_config", "headers", "allowed_tools":
			var parsed any
			if err := json.Unmarshal(value, &parsed); err != nil {
				if createMode {
					if name == "allowed_tools" {
						parsed = []any{}
					} else {
						parsed = map[string]any{}
					}
				} else {
					// PUT keeps the raw string on a parse failure.
					parsed = string(value)
				}
			}
			form.fields[name] = parsed
		default:
			form.fields[name] = string(value)
		}
	}
	return form, nil
}

// jsTruthy approximates JavaScript truthiness for multipart field values.
func jsTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case float64:
		return x != 0
	case map[string]any:
		return true
	case []any:
		return true
	default:
		return true
	}
}

func stringField(fields map[string]any, key string) string {
	v, _ := fields[key].(string)
	return v
}

// spreadObject approximates `{...value}` for the PUT fallback where a JSON
// parse error leaves auth_config as a raw string.
func spreadObject(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = val
		}
		return out
	case string:
		out := make(map[string]any, len(x))
		i := int64(0)
		for _, r := range x {
			out[itoa(i)] = string(r)
			i++
		}
		return out
	default:
		return map[string]any{}
	}
}

func (h *Handler) presign(ctx context.Context, key *string) (any, error) {
	if key == nil || *key == "" || h.Storage == nil {
		return nil, nil
	}
	u, err := h.Storage.PresignedURL(ctx, *key, 7*24*time.Hour)
	if err != nil {
		return nil, err
	}
	return u, nil
}
