package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/ext"
)

const (
	// MaxConditionLength bounds the source of a condition.
	MaxConditionLength = 4000
	// costLimit bounds the runtime work of one condition.
	costLimit = 100_000
	maxCached = 1024
)

// fields lists the keys of every variable whose shape the gateway fixes. They
// are always present at evaluation, so a reference to any other key is a typo
// and is refused when the policy is saved. args is free-form.
var fields = map[string][]string{
	"agent":   {"id", "name", "kind", "team", "owner_email", "audience", "max_risk", "framework"},
	"user":    {"id", "email", "roles"},
	"tool":    {"name", "server", "server_id", "risk", "description"},
	"target":  {"id", "name", "kind", "team", "owner_email", "audience", "max_risk", "framework"},
	"request": {"kind", "time", "hour", "trace_id", "ip", "profile_id", "method"},
}

var variables = []string{"agent", "user", "tool", "args", "target", "request"}

// CompileError is a condition that cannot be used, with its position (1-based
// line and column; 0 when unknown).
type CompileError struct {
	Message string `json:"message"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
}

func (e *CompileError) Error() string {
	if e.Line == 0 {
		return e.Message
	}
	return fmt.Sprintf("%d:%d: %s", e.Line, e.Column, e.Message)
}

var environment = sync.OnceValues(func() (*cel.Env, error) {
	opts := []cel.EnvOption{cel.CrossTypeNumericComparisons(true), ext.Strings()}
	for _, name := range variables {
		opts = append(opts, cel.Variable(name, cel.MapType(cel.StringType, cel.DynType)))
	}
	return cel.NewEnv(opts...)
})

var cache = struct {
	sync.Mutex
	programs map[string]cel.Program
}{programs: map[string]cel.Program{}}

// Compile checks a condition and returns nil or a *CompileError.
func Compile(condition string) error {
	_, err := program(condition)
	return err
}

// program compiles a condition, once per source text.
func program(condition string) (cel.Program, error) {
	cache.Lock()
	p, ok := cache.programs[condition]
	cache.Unlock()
	if ok {
		return p, nil
	}
	if strings.TrimSpace(condition) == "" {
		return nil, &CompileError{Message: "condition is empty"}
	}
	if len(condition) > MaxConditionLength {
		return nil, &CompileError{Message: fmt.Sprintf("condition is longer than %d characters", MaxConditionLength)}
	}
	env, err := environment()
	if err != nil {
		return nil, err
	}
	checked, issues := env.Compile(condition)
	if issues != nil && issues.Err() != nil {
		out := &CompileError{Message: issues.Err().Error()}
		if all := issues.Errors(); len(all) > 0 {
			out.Message, out.Line, out.Column = all[0].Message, all[0].Location.Line(), all[0].Location.Column()+1
		}
		return nil, out
	}
	if t := checked.OutputType(); !t.IsExactType(cel.BoolType) && !t.IsExactType(cel.DynType) {
		return nil, &CompileError{Message: "condition must be a boolean expression, got " + t.String(), Line: 1, Column: 1}
	}
	if err := unknownField(checked.NativeRep()); err != nil {
		return nil, err
	}
	p, err = env.Program(checked, cel.CostLimit(costLimit), cel.InterruptCheckFrequency(100))
	if err != nil {
		return nil, &CompileError{Message: err.Error()}
	}
	cache.Lock()
	if len(cache.programs) >= maxCached {
		cache.programs = map[string]cel.Program{}
	}
	cache.programs[condition] = p
	cache.Unlock()
	return p, nil
}

func unknownField(a *ast.AST) error {
	var found *CompileError
	ast.PostOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		if found != nil || e.Kind() != ast.SelectKind {
			return
		}
		s := e.AsSelect()
		if s.Operand().Kind() != ast.IdentKind {
			return
		}
		variable := s.Operand().AsIdent()
		known, fixed := fields[variable]
		if !fixed || slices.Contains(known, s.FieldName()) {
			return
		}
		at := a.SourceInfo().GetStartLocation(e.ID())
		found = &CompileError{
			Message: fmt.Sprintf("unknown field %s.%s (known: %s)", variable, s.FieldName(), strings.Join(known, ", ")),
			Line:    max(at.Line(), 0), Column: max(at.Column()+1, 0),
		}
	}))
	if found != nil {
		return found
	}
	return nil
}

// eval runs one condition.
func eval(p cel.Program, vars map[string]any) (bool, error) {
	out, _, err := p.Eval(vars)
	if err != nil {
		return false, err
	}
	v, ok := out.Value().(bool)
	if !ok {
		return false, errors.New("condition did not return a boolean")
	}
	return v, nil
}

// bind turns an Input into CEL variables: every fixed field present, numbers
// from JSON as int or double.
func bind(in Input) map[string]any {
	maps := map[string]map[string]any{
		"agent": in.Agent, "user": in.User, "tool": in.Tool, "args": in.Args, "target": in.Target, "request": in.Request,
	}
	vars := map[string]any{}
	for name, m := range maps {
		out := map[string]any{}
		for _, key := range fields[name] {
			switch key {
			case "roles":
				out[key] = []any{}
			case "hour":
				out[key] = int64(0)
			default:
				out[key] = ""
			}
		}
		for k, v := range m {
			if v != nil {
				out[k] = plain(v)
			}
		}
		vars[name] = out
	}
	vars["request"].(map[string]any)["kind"] = in.Kind
	return vars
}

func plain(v any) any {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if !strings.ContainsAny(string(t), ".eE") {
			if u, ok := new(big.Int).SetString(string(t), 10); ok && u.IsUint64() {
				return u.Uint64()
			}
		}
		f, err := t.Float64()
		if err != nil {
			return string(t)
		}
		return f
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = plain(x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = plain(x)
		}
		return out
	}
	return v
}
