package tasks

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func compilePattern(pattern string) (*regexp.Regexp, error) { return regexp.Compile(pattern) }

// This file implements the small subset of JSON-Schema validation used by the
// `structured` output action. The Node implementation delegates to AJV with
// `{strict:false, allErrors:true}` and joins errors as
// `${instancePath} ${message}`; the messages below match AJV for the keywords
// used by task output schemas.

// ValidateAgainstSchema validates value against schema. It returns the joined
// AJV-style error string ("" when valid).
func ValidateAgainstSchema(schema any, value any) string {
	errs := validateSchema(schema, value, "")
	return strings.Join(errs, ", ")
}

func validateSchema(schema any, value any, path string) []string {
	obj, ok := schema.(map[string]any)
	if !ok {
		return nil
	}
	var errs []string

	if ref, ok := obj["$ref"].(string); ok && ref != "" {
		// Local $ref support is not needed for task output schemas; treat as
		// unconstrained rather than failing.
		_ = ref
	}

	if typeSpec, ok := obj["type"]; ok {
		if !matchesType(typeSpec, value) {
			errs = append(errs, path+" must be "+typeName(typeSpec))
			return errs
		}
	}

	if enum, ok := obj["enum"].([]any); ok && len(enum) > 0 {
		found := false
		for _, candidate := range enum {
			if jsonEqual(candidate, value) {
				found = true
				break
			}
		}
		if !found {
			errs = append(errs, path+" must be equal to one of the allowed values")
		}
	}

	if constVal, ok := obj["const"]; ok && !jsonEqual(constVal, value) {
		errs = append(errs, path+" must be equal to constant")
	}

	// Numeric constraints.
	if num, ok := toFloat(value); ok {
		if min, ok := toFloat(obj["minimum"]); ok && num < min {
			errs = append(errs, fmt.Sprintf("%s must be >= %s", path, formatSchemaNumber(min)))
		}
		if max, ok := toFloat(obj["maximum"]); ok && num > max {
			errs = append(errs, fmt.Sprintf("%s must be <= %s", path, formatSchemaNumber(max)))
		}
		if exclMin, ok := toFloat(obj["exclusiveMinimum"]); ok && num <= exclMin {
			errs = append(errs, fmt.Sprintf("%s must be > %s", path, formatSchemaNumber(exclMin)))
		}
		if exclMax, ok := toFloat(obj["exclusiveMaximum"]); ok && num >= exclMax {
			errs = append(errs, fmt.Sprintf("%s must be < %s", path, formatSchemaNumber(exclMax)))
		}
		if multiple, ok := toFloat(obj["multipleOf"]); ok && multiple != 0 {
			if q := num / multiple; q != float64(int64(q)) {
				errs = append(errs, path+" must be multiple of "+formatSchemaNumber(multiple))
			}
		}
	}

	// String constraints.
	if s, ok := value.(string); ok {
		if min, ok := toFloat(obj["minLength"]); ok && float64(len([]rune(s))) < min {
			errs = append(errs, fmt.Sprintf("%s must NOT have fewer than %s characters", path, formatSchemaNumber(min)))
		}
		if max, ok := toFloat(obj["maxLength"]); ok && float64(len([]rune(s))) > max {
			errs = append(errs, fmt.Sprintf("%s must NOT have more than %s characters", path, formatSchemaNumber(max)))
		}
		if pattern, ok := obj["pattern"].(string); ok && pattern != "" {
			if re, err := compilePattern(pattern); err == nil && !re.MatchString(s) {
				errs = append(errs, path+" must match pattern "+strconv.Quote(pattern))
			}
		}
	}

	// Array constraints.
	if arr, ok := value.([]any); ok {
		if min, ok := toFloat(obj["minItems"]); ok && float64(len(arr)) < min {
			errs = append(errs, fmt.Sprintf("%s must NOT have fewer than %s items", path, formatSchemaNumber(min)))
		}
		if max, ok := toFloat(obj["maxItems"]); ok && float64(len(arr)) > max {
			errs = append(errs, fmt.Sprintf("%s must NOT have more than %s items", path, formatSchemaNumber(max)))
		}
		if items, ok := obj["items"]; ok {
			for i, item := range arr {
				errs = append(errs, validateSchema(items, item, path+"/"+strconv.Itoa(i))...)
			}
		}
	}

	// Object constraints.
	if m, ok := value.(map[string]any); ok {
		if required, ok := obj["required"].([]any); ok {
			for _, req := range required {
				name, ok := req.(string)
				if !ok {
					continue
				}
				if _, present := m[name]; !present {
					errs = append(errs, path+" must have required property '"+name+"'")
				}
			}
		}
		if props, ok := obj["properties"].(map[string]any); ok {
			names := make([]string, 0, len(props))
			for name := range props {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				if child, present := m[name]; present {
					errs = append(errs, validateSchema(props[name], child, path+"/"+escapeJSONPointer(name))...)
				}
			}
		}
		if additional, ok := obj["additionalProperties"].(bool); ok && !additional {
			allowed := map[string]struct{}{}
			if props, ok := obj["properties"].(map[string]any); ok {
				for name := range props {
					allowed[name] = struct{}{}
				}
			}
			for name := range m {
				if _, ok := allowed[name]; !ok {
					errs = append(errs, path+" must NOT have additional properties")
					break
				}
			}
		}
		if patternProps, ok := obj["patternProperties"].(map[string]any); ok {
			for pattern, sub := range patternProps {
				re, err := compilePattern(pattern)
				if err != nil {
					continue
				}
				for name, child := range m {
					if re.MatchString(name) {
						errs = append(errs, validateSchema(sub, child, path+"/"+escapeJSONPointer(name))...)
					}
				}
			}
		}
	}

	if anyOf, ok := obj["anyOf"].([]any); ok && len(anyOf) > 0 {
		matched := false
		for _, sub := range anyOf {
			if len(validateSchema(sub, value, path)) == 0 {
				matched = true
				break
			}
		}
		if !matched {
			errs = append(errs, path+" must match a schema in anyOf")
		}
	}
	if allOf, ok := obj["allOf"].([]any); ok {
		for _, sub := range allOf {
			errs = append(errs, validateSchema(sub, value, path)...)
		}
	}
	if oneOf, ok := obj["oneOf"].([]any); ok && len(oneOf) > 0 {
		matches := 0
		for _, sub := range oneOf {
			if len(validateSchema(sub, value, path)) == 0 {
				matches++
			}
		}
		if matches != 1 {
			errs = append(errs, path+" must match exactly one schema in oneOf")
		}
	}

	return errs
}

func matchesType(spec any, value any) bool {
	switch t := spec.(type) {
	case string:
		return matchesTypeName(t, value)
	case []any:
		for _, item := range t {
			if name, ok := item.(string); ok && matchesTypeName(name, value) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func matchesTypeName(name string, value any) bool {
	switch name {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		_, ok := toFloat(value)
		return ok
	case "integer":
		f, ok := toFloat(value)
		return ok && f == float64(int64(f))
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	default:
		return true
	}
}

func typeName(spec any) string {
	switch t := spec.(type) {
	case string:
		return t
	case []any:
		names := make([]string, 0, len(t))
		for _, item := range t {
			if name, ok := item.(string); ok {
				names = append(names, name)
			}
		}
		return strings.Join(names, ",")
	default:
		return "any"
	}
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func formatSchemaNumber(f float64) string {
	return jsNumberString(f)
}

func jsonEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return string(ab) == string(bb)
}

func escapeJSONPointer(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}
