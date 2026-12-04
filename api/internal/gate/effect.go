package gate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const (
	maxEffectValue   = 80
	maxGenericArgs   = 300
	maxResultPreview = 300
	maxArgsPreview   = 2000
)

var placeholderRe = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

// CanonicalArgs parses tool arguments and re-encodes them with sorted keys.
// The canonical form is what gets inspected, stored and sent upstream.
func CanonicalArgs(raw json.RawMessage) (json.RawMessage, map[string]any, error) {
	obj := map[string]any{}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&obj); err != nil {
			return nil, nil, errors.New("Tool arguments must be a JSON object")
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, nil, errors.New("Tool arguments must be a JSON object")
		}
	}
	out, err := encodeJSON(obj)
	if err != nil {
		return nil, nil, err
	}
	return out, obj, nil
}

func encodeJSON(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// RenderEffect produces the sentence a human approves. It is built by the
// gateway from the policy template (or a generic form), never by the agent.
// Argument values are flattened and truncated so they cannot restructure it.
func RenderEffect(template, upstreamTool, serverName string, args map[string]any) (string, bool) {
	if strings.TrimSpace(template) == "" {
		compact, err := encodeJSON(args)
		if err != nil {
			compact = []byte("{}")
		}
		return "Call " + upstreamTool + " on " + serverName + " with " +
			truncate(oneLine(string(compact)), maxGenericArgs), true
	}
	return placeholderRe.ReplaceAllStringFunc(template, func(m string) string {
		path := placeholderRe.FindStringSubmatch(m)[1]
		value, ok := lookup(args, path)
		if !ok {
			for _, p := range []string{"arg.", "args."} {
				if strings.HasPrefix(path, p) {
					value, ok = lookup(args, strings.TrimPrefix(path, p))
					break
				}
			}
		}
		if !ok || value == nil {
			return "?"
		}
		text, isString := value.(string)
		if !isString {
			raw, err := encodeJSON(value)
			if err != nil {
				return "?"
			}
			text = string(raw)
		}
		if text = truncate(oneLine(text), maxEffectValue); text == "" {
			return "?"
		}
		return text
	}), false
}

func lookup(value any, path string) (any, bool) {
	for _, key := range strings.Split(path, ".") {
		switch node := value.(type) {
		case map[string]any:
			next, ok := node[key]
			if !ok {
				return nil, false
			}
			value = next
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(node) {
				return nil, false
			}
			value = node[i]
		default:
			return nil, false
		}
	}
	return value, true
}

// oneLine removes control and invisible formatting characters (including bidi
// overrides) and collapses whitespace.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-1]) + "…"
}

// DedupeKey identifies identical calls by one user through one profile.
func DedupeKey(userID, profileID, toolName string, canonicalArgs []byte) string {
	h := sha256.New()
	for _, part := range [][]byte{[]byte(userID), []byte(profileID), []byte(toolName), canonicalArgs} {
		_, _ = h.Write([]byte(strconv.Itoa(len(part)) + ":"))
		_, _ = h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}
