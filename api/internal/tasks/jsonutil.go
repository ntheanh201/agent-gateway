package tasks

import (
	"bytes"
	"encoding/json"
	"strings"
)

// safeJSONStringify mirrors utils.ts safeJsonStringify:
//
//	JSON.stringify(value ?? null, null, space)
//
// with a fallback object when serialization fails. `space` is the indentation
// width (0 or 2 in practice).
func safeJSONStringify(value any, space int) string {
	if value == nil {
		return "null"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if space > 0 {
		enc.SetIndent("", strings.Repeat(" ", space))
	}
	if err := enc.Encode(value); err != nil {
		fallback, _ := json.Marshal(map[string]any{
			"error":   "Failed to serialize value",
			"message": err.Error(),
		})
		return string(fallback)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// normalizeJSONValue decodes JSON into the generic shapes used through the
// runner (map[string]any / []any / float64 / string / bool / nil).
func normalizeJSONValue(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return v
}
