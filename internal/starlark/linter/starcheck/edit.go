package starcheck

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"

	"github.com/bazel-contrib/buildtools/v10/build"
	"go.starlark.net/starlark"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// fixValue is a change that a check suggests with a finding. It is one edit of
// the file of the check.
type fixValue struct{ edit linter.Replacement }

var _ starlark.Value = (*fixValue)(nil)

func (f *fixValue) String() string        { return "<fix>" }
func (f *fixValue) Type() string          { return "fix" }
func (f *fixValue) Freeze()               {}
func (f *fixValue) Truth() starlark.Bool  { return true }
func (f *fixValue) Hash() (uint32, error) { return 0, errors.New("unhashable type: fix") }

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// editValue is ctx.edit for a file with the content.
func editValue(content []byte) *node {
	return &node{typ: "edit", attrs: starlark.StringDict{
		"replace": starlark.NewBuiltin("replace", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var at starlark.Value
			var text string
			if err := starlark.UnpackArgs(b.Name(), args, kwargs, "node", &at, "text", &text); err != nil {
				return nil, err
			}
			target, ok := at.(*node)
			if !ok || target.at == nil {
				return nil, fmt.Errorf("replace: cannot replace a %s", at.Type())
			}
			start, end := target.at.Span()
			return &fixValue{linter.Replacement{Content: text, Start: start.Byte, End: end.Byte}}, nil
		}),
		"set_arg": starlark.NewBuiltin("set_arg", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var at starlark.Value
			var name, value string
			if err := starlark.UnpackArgs(b.Name(), args, kwargs, "call", &at, "name", &name, "value", &value); err != nil {
				return nil, err
			}
			target, ok := at.(*node)
			var call *build.CallExpr
			if ok {
				call, ok = target.at.(*build.CallExpr)
			}
			if !ok || target.typ != "call" {
				return nil, fmt.Errorf("set_arg: cannot set an argument of a %s", at.Type())
			}
			if !identifier.MatchString(name) {
				return nil, fmt.Errorf("set_arg: bad argument name %q", name)
			}
			if !isExpression(value) {
				return nil, fmt.Errorf("set_arg: %q is not one expression; write a string as repr(s)", value)
			}
			edit, ok := setArg(content, call, name, value)
			if !ok {
				return starlark.None, nil
			}
			return &fixValue{edit}, nil
		}),
	}}
}

// isExpression reports whether source is one expression and nothing else, so
// that it can be written as the value of an argument.
func isExpression(source string) bool {
	const prefix = "x = "
	file, err := build.ParseDefault("value", []byte(prefix+source))
	if err != nil || len(file.Stmt) != 1 {
		return false
	}
	assign, ok := file.Stmt[0].(*build.AssignExpr)
	if !ok || assign.Op != "=" {
		return false
	}
	if tuple, ok := assign.RHS.(*build.TupleExpr); ok && tuple.NoBrackets {
		return false
	}
	start, end := assign.RHS.Span()
	return start.Byte == len(prefix) && end.Byte == len(prefix)+len(source)
}

// setArg is the edit that gives the call the keyword argument. There is none if
// a positional argument, *args or **kwargs may already bind the name.
func setArg(content []byte, call *build.CallExpr, name, value string) (linter.Replacement, bool) {
	for _, arg := range call.List {
		assign, ok := arg.(*build.AssignExpr)
		if !ok {
			return linter.Replacement{}, false
		}
		if key, ok := assign.LHS.(*build.Ident); ok && key.Name == name {
			start, end := assign.RHS.Span()
			return linter.Replacement{Content: value, Start: start.Byte, End: end.Byte}, true
		}
	}
	argument := name + " = " + value
	closing := call.End.Pos.Byte
	if closing < 0 || closing >= len(content) || content[closing] != ')' {
		return linter.Replacement{}, false
	}
	if len(call.List) == 0 {
		return linter.Replacement{Content: argument, Start: closing, End: closing}, true
	}
	_, last := call.List[len(call.List)-1].Span()
	if last.Byte > closing {
		return linter.Replacement{}, false
	}
	between := content[last.Byte:closing]
	comma := hasComma(between)
	line := bytes.LastIndexByte(content[:closing], '\n') + 1
	if line <= last.Byte || len(bytes.TrimSpace(content[line:closing])) != 0 {
		// ")" follows code on its line.
		if comma {
			return linter.Replacement{Content: " " + argument, Start: closing, End: closing}, true
		}
		return linter.Replacement{Content: ", " + argument, Start: last.Byte, End: last.Byte}, true
	}
	// ")" has its own line: the argument gets a line before it, indented as the
	// one that the last argument starts on.
	first, _ := call.List[len(call.List)-1].Span()
	from := bytes.LastIndexByte(content[:first.Byte], '\n') + 1
	indent := content[from : from+len(content[from:])-len(bytes.TrimLeft(content[from:], " \t"))]
	newline := "\n"
	if line >= 2 && content[line-2] == '\r' {
		newline = "\r\n"
	}
	added := string(indent) + argument + "," + newline
	if comma {
		return linter.Replacement{Content: added, Start: line, End: line}, true
	}
	return linter.Replacement{Content: "," + string(content[last.Byte:line]) + added, Start: last.Byte, End: line}, true
}

// hasComma reports whether the source after an argument, which has only space,
// commas and comments, has a comma outside the comments.
func hasComma(source []byte) bool {
	for _, line := range bytes.Split(source, []byte("\n")) {
		code, _, _ := bytes.Cut(line, []byte("#"))
		if bytes.ContainsRune(code, ',') {
			return true
		}
	}
	return false
}
