package tasks

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Render renders a Mustache template with HTML escaping, sections and
// inverted sections.
//
// Supported: variables with HTML escaping, triple-brace/`&` unescaped
// variables, sections, inverted sections, comments, set-delimiter tags,
// dotted names, the implicit iterator (`{{.}}`) and standalone-line stripping.
// Partials are not registered, so `{{>name}}` renders as the empty string, and
// lambdas cannot originate from JSONB payloads.
func Render(template string, data any) (string, error) {
	if template == "" {
		return "", nil
	}
	tokens, err := parseTemplate(template)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := renderNodes(&b, tokens, []any{data}, template); err != nil {
		return "", err
	}
	return b.String(), nil
}

// MustRender is Render, discarding the error. Unclosed tags/sections render as
// the empty string. It exists for callers that prefer the Node-style
// mustache.render() convenience.
func MustRender(template string, data any) string {
	out, _ := Render(template, data)
	return out
}

// ---------------------------------------------------------------------------
// HTML escaping — mustache.js entityMap
// ---------------------------------------------------------------------------

var mustacheEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	"\"", "&quot;",
	"'", "&#39;",
	"/", "&#x2F;",
	"`", "&#x60;",
	"=", "&#x3D;",
)

// escapeHTML mirrors mustache.js escapeHtml (entityMap + RegExp replacement).
func escapeHTML(s string) string { return mustacheEscaper.Replace(s) }

// ---------------------------------------------------------------------------
// Tokenizer
// ---------------------------------------------------------------------------

type tokenKind byte

const (
	tokText tokenKind = iota
	tokName
	tokUnescaped
	tokSection
	tokInverted
	tokClose
	tokComment
	tokPartial
	tokDelimiter
)

type token struct {
	kind     tokenKind
	value    string
	children []token
	// deleted is set by standalone-line whitespace stripping.
	deleted bool
}

func isMustacheSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\v', '\f':
		return true
	}
	return false
}

func trimMustacheSpace(s string) string {
	start, end := 0, len(s)
	for start < end && isMustacheSpace(s[start]) {
		start++
	}
	for end > start && isMustacheSpace(s[end-1]) {
		end--
	}
	return s[start:end]
}

// parseTemplate mirrors mustache.js parseTemplate: text tokens are tracked per
// line so that lines containing only section/comment/partial/delimiter tags
// (and whitespace) are removed entirely.
func parseTemplate(template string) ([]token, error) {
	var (
		tokens            []token
		sections          []int // indices into tokens of open section tokens
		spaces            []int // indices of whitespace-only text tokens on the current line
		hasTag            bool
		nonSpace          bool
		openTag, closeTag = "{{", "}}"
		pos               int
	)

	stripSpace := func() {
		if hasTag && !nonSpace {
			for _, idx := range spaces {
				tokens[idx].deleted = true
			}
		}
		spaces = spaces[:0]
		hasTag = false
		nonSpace = false
	}

	appendText := func(text string) {
		// Split at newlines so a whitespace-only segment can be deleted per line.
		start := 0
		for i := 0; i < len(text); i++ {
			if text[i] != '\n' {
				continue
			}
			appendTextSegment(&tokens, text[start:i+1], &spaces, &nonSpace)
			stripSpace()
			start = i + 1
		}
		if start < len(text) {
			appendTextSegment(&tokens, text[start:], &spaces, &nonSpace)
		}
	}

	for pos < len(template) {
		idx := strings.Index(template[pos:], openTag)
		if idx < 0 {
			appendText(template[pos:])
			pos = len(template)
			break
		}
		idx += pos
		if idx > pos {
			appendText(template[pos:idx])
		}
		pos = idx

		// Match the opening tag, including trailing whitespace (mustache's
		// openingTagRe is `\{\{\s*`).
		start := pos
		pos += len(openTag)
		for pos < len(template) && isMustacheSpace(template[pos]) {
			pos++
		}
		hasTag = true

		// Determine the tag type.
		kind := tokName
		triple := false
		if pos < len(template) {
			switch template[pos] {
			case '#':
				kind = tokSection
				pos++
			case '^':
				kind = tokInverted
				pos++
			case '/':
				kind = tokClose
				pos++
			case '>':
				kind = tokPartial
				pos++
			case '&':
				kind = tokUnescaped
				pos++
			case '{':
				kind = tokUnescaped
				triple = true
				pos++
			case '=':
				kind = tokDelimiter
				pos++
			case '!':
				kind = tokComment
				pos++
			}
		}
		for pos < len(template) && isMustacheSpace(template[pos]) {
			pos++
		}

		var value string
		if kind == tokDelimiter {
			// `{{=<% %>=}}`: value ends at the closing `=` (whitespace trimmed).
			rest := template[pos:]
			eq := strings.Index(rest, "=")
			if eq < 0 {
				return nil, fmt.Errorf("Unclosed tag at %d", len(template))
			}
			value = trimMustacheSpace(rest[:eq])
			pos += eq + 1
			for pos < len(template) && isMustacheSpace(template[pos]) {
				pos++
			}
			if !strings.HasPrefix(template[pos:], closeTag) {
				return nil, fmt.Errorf("Unclosed tag at %d", len(template))
			}
			pos += len(closeTag)
			parts := strings.Fields(value)
			if len(parts) == 2 {
				openTag, closeTag = parts[0], parts[1]
			} else {
				return nil, fmt.Errorf("Invalid tags: %s", value)
			}
			tokens = append(tokens, token{kind: kind, value: value})
			continue
		}

		// Find the closing delimiter. Triple-brace tags close with `}}}`.
		closing := closeTag
		if triple {
			closing = "}" + closeTag
		}
		end := strings.Index(template[pos:], closing)
		if end < 0 {
			return nil, fmt.Errorf("Unclosed tag at %d", len(template))
		}
		value = trimMustacheSpace(template[pos : pos+end])
		pos += end + len(closing)

		switch kind {
		case tokName, tokUnescaped:
			nonSpace = true
		}

		switch kind {
		case tokSection, tokInverted:
			tokens = append(tokens, token{kind: kind, value: value})
			sections = append(sections, len(tokens)-1)
		case tokClose:
			if len(sections) == 0 {
				return nil, fmt.Errorf("Unopened section %q at %d", value, start)
			}
			open := tokens[sections[len(sections)-1]]
			sections = sections[:len(sections)-1]
			if open.value != value {
				return nil, fmt.Errorf("Unclosed section %q at %d", open.value, start)
			}
			tokens = append(tokens, token{kind: tokClose, value: value})
		default:
			tokens = append(tokens, token{kind: kind, value: value})
		}
	}

	stripSpace()
	if len(sections) > 0 {
		open := tokens[sections[len(sections)-1]]
		return nil, fmt.Errorf("Unclosed section %q at %d", open.value, len(template))
	}

	return nestTokens(tokens), nil
}

// appendTextSegment appends one text segment, recording whitespace-only
// segments so they can be stripped with their line.
func appendTextSegment(tokens *[]token, seg string, spaces *[]int, nonSpace *bool) {
	if seg == "" {
		return
	}
	ws := true
	for i := 0; i < len(seg); i++ {
		if !isMustacheSpace(seg[i]) {
			ws = false
			break
		}
	}
	if ws {
		*spaces = append(*spaces, len(*tokens))
	} else {
		*nonSpace = true
	}
	*tokens = append(*tokens, token{kind: tokText, value: seg})
}

// nestTokens builds the section tree, mirroring mustache.js nestTokens.
func nestTokens(flat []token) []token {
	var (
		out   []token
		stack []*[]token
		cur   = &out
	)
	for i := 0; i < len(flat); i++ {
		tok := flat[i]
		if tok.deleted {
			continue
		}
		switch tok.kind {
		case tokSection, tokInverted:
			tok.children = nil
			*cur = append(*cur, tok)
			stack = append(stack, cur)
			cur = &(*cur)[len(*cur)-1].children
		case tokClose:
			if len(stack) == 0 {
				continue
			}
			cur = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
		default:
			// Squash adjacent text tokens (mustache's squashTokens).
			if tok.kind == tokText && len(*cur) > 0 && (*cur)[len(*cur)-1].kind == tokText {
				(*cur)[len(*cur)-1].value += tok.value
				continue
			}
			*cur = append(*cur, tok)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Renderer
// ---------------------------------------------------------------------------

func renderNodes(b *strings.Builder, nodes []token, stack []any, template string) error {
	for _, node := range nodes {
		switch node.kind {
		case tokText:
			b.WriteString(node.value)
		case tokName:
			value, ok := lookup(node.value, stack)
			if ok && value != nil {
				b.WriteString(escapeHTML(jsToString(value)))
			}
		case tokUnescaped:
			value, ok := lookup(node.value, stack)
			if ok && value != nil {
				b.WriteString(jsToString(value))
			}
		case tokComment, tokPartial, tokDelimiter:
			// Comments and delimiter tags emit nothing; no partials are
			// registered so partials render empty.
		case tokSection:
			value, _ := lookup(node.value, stack)
			if !truthy(value) {
				continue
			}
			if items, ok := value.([]any); ok {
				for _, item := range items {
					if err := renderNodes(b, node.children, push(stack, item), template); err != nil {
						return err
					}
				}
				continue
			}
			switch value.(type) {
			case string, float64, float32, int, int8, int16, int32, int64,
				uint, uint8, uint16, uint32, uint64, json.Number, map[string]any:
				if err := renderNodes(b, node.children, push(stack, value), template); err != nil {
					return err
				}
			default:
				// Booleans and other truthy scalars render once with the
				// unchanged context.
				if err := renderNodes(b, node.children, stack, template); err != nil {
					return err
				}
			}
		case tokInverted:
			value, _ := lookup(node.value, stack)
			if emptyForInverted(value) {
				if err := renderNodes(b, node.children, stack, template); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func push(stack []any, value any) []any {
	next := make([]any, len(stack)+1)
	copy(next, stack)
	next[len(stack)] = value
	return next
}

// lookup mirrors mustache.js Context.lookup: single-segment names walk the
// context stack; dotted names descend from each stack frame until the final
// property is actually present. "." is the implicit iterator.
func lookup(name string, stack []any) (any, bool) {
	if name == "." {
		if len(stack) == 0 {
			return nil, false
		}
		return stack[len(stack)-1], true
	}
	dotted := strings.IndexByte(name, '.') > 0
	for i := len(stack) - 1; i >= 0; i-- {
		view := stack[i]
		if view == nil {
			continue
		}
		if dotted {
			names := strings.Split(name, ".")
			iv := view
			hit := false
			for index, part := range names {
				if iv == nil {
					break
				}
				if index == len(names)-1 {
					hit = hasProperty(iv, part)
				}
				iv = indexValue(iv, part)
			}
			if hit {
				return iv, true
			}
			continue
		}
		if hasProperty(view, name) {
			return indexValue(view, name), true
		}
	}
	return nil, false
}

// hasProperty mirrors mustache's hasProperty: only objects (maps/arrays) are
// checked, plus JS-autoboxed string properties for dotted lookups.
func hasProperty(obj any, prop string) bool {
	switch v := obj.(type) {
	case map[string]any:
		_, ok := v[prop]
		return ok
	case []any:
		return arrayIndex(prop, len(v)) >= 0
	case string:
		return prop == "length"
	}
	return false
}

func arrayIndex(prop string, length int) int {
	n, err := strconv.Atoi(strings.TrimSpace(prop))
	if err != nil || n < 0 || n >= length || strconv.Itoa(n) != strings.TrimSpace(prop) {
		return -1
	}
	return n
}

func indexValue(obj any, prop string) any {
	switch v := obj.(type) {
	case map[string]any:
		return v[prop]
	case []any:
		if i := arrayIndex(prop, len(v)); i >= 0 {
			return v[i]
		}
		return nil
	case string:
		if prop == "length" {
			return float64(len(v))
		}
		return nil
	case json.Number:
		return nil
	}
	return nil
}

func truthy(v any) bool {
	switch value := v.(type) {
	case nil:
		return false
	case bool:
		return value
	case string:
		return value != ""
	case float64:
		return value != 0 && !math.IsNaN(value)
	case float32:
		return value != 0 && !float32IsNaN(value)
	case int:
		return value != 0
	case int8:
		return value != 0
	case int16:
		return value != 0
	case int32:
		return value != 0
	case int64:
		return value != 0
	case uint, uint8, uint16, uint32, uint64:
		return true
	case json.Number:
		f, err := value.Float64()
		return err != nil || f != 0
	case []any:
		// Arrays are truthy in JS even when empty; renderSection iterates zero
		// times. Callers handle arrays separately.
		return true
	default:
		return true
	}
}

func float32IsNaN(f float32) bool { return f != f }

func emptyForInverted(v any) bool {
	if !truthy(v) {
		return true
	}
	if items, ok := v.([]any); ok {
		return len(items) == 0
	}
	return false
}

// jsToString mirrors the JS coercion used when mustache concatenates a value
// into its output buffer (String(value)).
func jsToString(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		if value {
			return "true"
		}
		return "false"
	case float64:
		return jsNumberString(value)
	case float32:
		return jsNumberString(float64(value))
	case int:
		return strconv.FormatInt(int64(value), 10)
	case int8:
		return strconv.FormatInt(int64(value), 10)
	case int16:
		return strconv.FormatInt(int64(value), 10)
	case int32:
		return strconv.FormatInt(int64(value), 10)
	case int64:
		return strconv.FormatInt(value, 10)
	case uint:
		return strconv.FormatUint(uint64(value), 10)
	case uint8:
		return strconv.FormatUint(uint64(value), 10)
	case uint16:
		return strconv.FormatUint(uint64(value), 10)
	case uint32:
		return strconv.FormatUint(uint64(value), 10)
	case uint64:
		return strconv.FormatUint(value, 10)
	case json.Number:
		if i, err := value.Int64(); err == nil {
			return strconv.FormatInt(i, 10)
		}
		if f, err := value.Float64(); err == nil {
			return jsNumberString(f)
		}
		return value.String()
	case []any:
		parts := make([]string, len(value))
		for i, item := range value {
			parts[i] = jsToString(item)
		}
		return strings.Join(parts, ",")
	case map[string]any:
		return "[object Object]"
	default:
		return fmt.Sprint(value)
	}
}

// jsNumberString implements the ECMAScript Number::toString algorithm so
// prompts contain the same numeric formatting as the Node implementation.
func jsNumberString(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "Infinity"
	}
	if math.IsInf(f, -1) {
		return "-Infinity"
	}
	if f == 0 {
		return "0"
	}
	negative := f < 0
	if negative {
		f = -f
	}

	// Shortest round-trip representation, e.g. "1.234e+20".
	raw := strconv.FormatFloat(f, 'e', -1, 64)
	expAt := strings.IndexByte(raw, 'e')
	mantissa, expPart := raw[:expAt], raw[expAt+1:]
	digits := strings.Replace(mantissa, ".", "", 1)
	exp, err := strconv.Atoi(expPart)
	if err != nil {
		return raw
	}
	k := len(digits)
	n := exp + 1

	var out string
	switch {
	case k <= n && n <= 21:
		out = digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		out = digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		out = "0." + strings.Repeat("0", -n) + digits
	default:
		if k == 1 {
			out = digits
		} else {
			out = digits[:1] + "." + digits[1:]
		}
		e := n - 1
		sign := "+"
		if e < 0 {
			sign = "-"
			e = -e
		}
		out += "e" + sign + strconv.Itoa(e)
	}
	if negative {
		out = "-" + out
	}
	return out
}
