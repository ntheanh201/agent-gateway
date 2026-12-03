package tasks_test

import (
	"math"
	"testing"

	"mcp-relay/api/internal/tasks"
)

// Vectors generated from mustache@4.2.0 (the exact dependency of the Node API)
// by running mustache.render(template, data) for each case.
func TestRenderMustacheJSCompatibility(t *testing.T) {
	tests := []struct {
		name     string
		template string
		data     any
		want     string
	}{
		{
			name:     "spec acceptance vector",
			template: "Summarise {{topic}} for {{user.name}} — {{{raw}}}",
			data: map[string]any{
				"topic": "Q1 & Q2",
				"user":  map[string]any{"name": "Alice <admin>"},
				"raw":   "<b>x</b>",
			},
			want: "Summarise Q1 &amp; Q2 for Alice &lt;admin&gt; — <b>x</b>",
		},
		{
			name:     "missing variable",
			template: "Hi {{missing}}!",
			data:     map[string]any{},
			want:     "Hi !",
		},
		{
			name:     "escaping map",
			template: `{{{x}}}|{{&x}}|{{x}}`,
			data:     map[string]any{"x": "<a href=\"b\">'q'`=`/</a>"},
			want:     `<a href="b">'q'` + "`" + `=` + "`" + `/</a>|<a href="b">'q'` + "`" + `=` + "`" + `/</a>|&lt;a href&#x3D;&quot;b&quot;&gt;&#39;q&#39;&#x60;&#x3D;&#x60;&#x2F;&lt;&#x2F;a&gt;`,
		},
		{
			name:     "array of scalars with implicit iterator",
			template: "{{#items}}[{{.}}]{{/items}}",
			data:     map[string]any{"items": []any{"a", "b", float64(3)}},
			want:     "[a][b][3]",
		},
		{
			name:     "object section",
			template: "{{#obj}}{{a}}-{{b}}{{/obj}}",
			data:     map[string]any{"obj": map[string]any{"a": float64(1), "b": "z"}},
			want:     "1-z",
		},
		{
			name:     "inverted sections",
			template: "{{^empty}}none{{/empty}}|{{^missing}}miss{{/missing}}|{{^f}}f{{/f}}",
			data:     map[string]any{"empty": []any{}, "f": false},
			want:     "none|miss|f",
		},
		{
			name:     "standalone section lines",
			template: "{{#list}}\n  - {{name}}\n{{/list}}",
			data: map[string]any{"list": []any{
				map[string]any{"name": "a"},
				map[string]any{"name": "b"},
			}},
			want: "  - a\n  - b\n",
		},
		{
			name:     "comment line is stripped",
			template: "a\n{{! comment }}\nb",
			data:     map[string]any{},
			want:     "a\nb",
		},
		{
			name:     "partials render empty",
			template: "{{>partial}}",
			data:     map[string]any{},
			want:     "",
		},
		{
			name:     "numbers booleans and null",
			template: "{{n}} {{b}} {{z}} {{big}} {{fl}}",
			data: map[string]any{
				"n":   float64(3),
				"b":   true,
				"z":   nil,
				"big": 1e21,
				"fl":  0.1,
			},
			want: "3 true  1e+21 0.1",
		},
		{
			name:     "dotted deep lookup",
			template: "{{a.b.c}}",
			data:     map[string]any{"a": map[string]any{"b": map[string]any{"c": "deep"}}},
			want:     "deep",
		},
		{
			name:     "section over array of objects",
			template: "{{#arr}}{{x}}{{/arr}}",
			data: map[string]any{"arr": []any{
				map[string]any{"x": float64(1)},
				map[string]any{"x": float64(2)},
			}},
			want: "12",
		},
		{
			name:     "parent context lookup",
			template: "{{outer}}{{#inner}}{{outer}}{{/inner}}",
			data:     map[string]any{"outer": "O", "inner": map[string]any{}},
			want:     "OO",
		},
		{
			name:     "truthy scalars",
			template: "{{#truth}}yes{{/truth}}{{#zero}}z{{/zero}}{{#s}}s{{/s}}",
			data:     map[string]any{"truth": true, "zero": float64(0), "s": "str"},
			want:     "yess",
		},
		{
			name:     "array value stringification",
			template: "{{arr}}",
			data:     map[string]any{"arr": []any{float64(1), float64(2)}},
			want:     "1,2",
		},
		{
			name:     "object value stringification",
			template: "{{obj}}",
			data:     map[string]any{"obj": map[string]any{"a": float64(1)}},
			want:     "[object Object]",
		},
		{
			name:     "standalone whitespace stripping",
			template: "  {{#s}}  \n  X\n  {{/s}}  ",
			data:     map[string]any{"s": true},
			want:     "  X\n",
		},
		{
			name:     "section opens and closes around text",
			template: "a{{#s}}\n{{/s}}b",
			data:     map[string]any{"s": true},
			want:     "a\nb",
		},
		{
			name:     "string section context",
			template: "{{#s}}{{.}}{{/s}}",
			data:     map[string]any{"s": "str"},
			want:     "str",
		},
		{
			name:     "number section context",
			template: "{{#n}}{{.}}{{/n}}",
			data:     map[string]any{"n": float64(5)},
			want:     "5",
		},
		{
			name:     "nested arrays",
			template: "{{#arr}}{{#.}}{{.}}{{/.}}{{/arr}}",
			data:     map[string]any{"arr": []any{[]any{float64(1), float64(2)}}},
			want:     "12",
		},
		{
			name:     "dotted lookup walks the context stack",
			template: "{{#obj}}{{a.b}}{{/obj}}",
			data:     map[string]any{"a": map[string]any{"b": "root"}, "obj": map[string]any{}},
			want:     "root",
		},
		{
			name:     "dotted name with spaces is not trimmed",
			template: "{{a . b}}",
			data:     map[string]any{"a": map[string]any{"b": "AB"}},
			want:     "",
		},
		{
			name:     "empty key name",
			template: "{{}}",
			data:     map[string]any{},
			want:     "",
		},
		{
			name:     "set delimiters",
			template: "{{=<% %>=}}<%x%>",
			data:     map[string]any{"x": "X"},
			want:     "X",
		},
		{
			name:     "crlf standalone lines",
			template: "{{#s}}\r\nA\r\n{{/s}}\r\n",
			data:     map[string]any{"s": true},
			want:     "A\r\n",
		},
		{
			name:     "whitespace inside tags is ignored at the edges",
			template: "{{ # s }}yes{{ / s }}",
			data:     map[string]any{"s": true},
			want:     "yes",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tasks.Render(tc.template, tc.data)
			if err != nil {
				t.Fatalf("Render error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Render(%q)\n got: %q\nwant: %q", tc.template, got, tc.want)
			}
		})
	}
}

func TestRenderNumberFormatting(t *testing.T) {
	tests := []struct {
		value float64
		want  string
	}{
		{3, "3"},
		{-0.0, "0"},
		{0.000001, "0.000001"},
		{1e-7, "1e-7"},
		{1e21, "1e+21"},
		{1234567890123456, "1234567890123456"},
		{123456789012345680000, "123456789012345680000"},
		{-42.5, "-42.5"},
	}
	for _, tc := range tests {
		data := map[string]any{"n": tc.value}
		got, err := tasks.Render("{{n}}", data)
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		if got != tc.want {
			t.Fatalf("Render(%v) = %q, want %q", tc.value, got, tc.want)
		}
	}
	// Negative zero must render as 0, like String(-0) in JavaScript.
	negZero := math.Copysign(0, -1)
	got, _ := tasks.Render("{{n}}", map[string]any{"n": negZero})
	if got != "0" {
		t.Fatalf("negative zero rendered %q", got)
	}
}

func TestRenderErrors(t *testing.T) {
	if _, err := tasks.Render("{{x", map[string]any{"x": "X"}); err == nil {
		t.Fatal("expected unclosed tag error")
	}
	if _, err := tasks.Render("{{#s}}x{{/t}}", map[string]any{"s": true}); err == nil {
		t.Fatal("expected unclosed section error")
	}
	if _, err := tasks.Render("{{#s}}x", map[string]any{"s": true}); err == nil {
		t.Fatal("expected unclosed section error")
	}
	if _, err := tasks.Render("x{{/s}}", map[string]any{}); err == nil {
		t.Fatal("expected unopened section error")
	}
}

func TestRenderDoesNotEscapeUnescapedValues(t *testing.T) {
	got, err := tasks.Render("{{{v}}}", map[string]any{"v": `<a href="/x?a=1&b=2">`})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != `<a href="/x?a=1&b=2">` {
		t.Fatalf("unexpected output %q", got)
	}
}

func TestRenderRootNonObject(t *testing.T) {
	got, err := tasks.Render("{{.}}", "hello")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "hello" {
		t.Fatalf("got %q", got)
	}
	// Arrays can still be iterated with a section on the root array.
	got, err = tasks.Render("{{#.}}{{.}}{{/.}}", []any{"a", "b"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "ab" {
		t.Fatalf("got %q", got)
	}
}
