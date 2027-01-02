package starcheck

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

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

func isASCIIIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		digit := c >= '0' && c <= '9'
		if !letter && (i == 0 || !digit) {
			return false
		}
	}
	return true
}

// editValue is ctx.edit for a file with the content.
func editValue(content []byte) *node {
	return &node{typ: "edit", attrs: starlark.StringDict{
		"replace": starlark.NewBuiltin("replace", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var at starlark.Value
			var text string
			if err := starlark.UnpackArgs(b.Name(), args, kwargs, "node", &at, "text", &text); err != nil {
				return nil, err
			}
			// Only a value: it stands between punctuation, so the text cannot
			// run into a word of the file and an operator in it cannot bind to
			// what is around.
			target, ok := at.(*node)
			if !ok || target.typ != "value" {
				return nil, fmt.Errorf("replace: cannot replace a %s, only a value", at.Type())
			}
			if !expression(text) {
				return nil, fmt.Errorf("replace: %q is not one expression without comments", text)
			}
			// The value may have parentheses in the file, which stay: each pass
			// would add a pair.
			if inParentheses(text) {
				return nil, fmt.Errorf("replace: write %q without the parentheses around it", text)
			}
			start, end := target.at.Span()
			return suggest(content, linter.Replacement{Content: text, Start: start.Byte, End: end.Byte}, target.at), nil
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
			if !expression("f("+name+" = 0)") || !isASCIIIdentifier(name) {
				return nil, fmt.Errorf("set_arg: bad argument name %q", name)
			}
			if !expression(value) {
				return nil, fmt.Errorf("set_arg: %q is not one expression without comments; write a string as repr(s)", value)
			}
			edit, ok := setArg(content, call, name, value)
			if !ok {
				return starlark.None, nil
			}
			return suggest(content, edit, call), nil
		}),
	}}
}

// expression parses source that is one expression and nothing else, so that it
// can stand where an expression does. The parser is the strict one of
// go.starlark.net: buildtools takes text such as "[1,,2]".
func expression(source string) bool {
	// A hidden character in a change could not be seen in a preview.
	if strings.ContainsFunc(source, func(r rune) bool { return r != '\n' && r != '\t' && hidden(r) }) || strings.TrimSpace(source) != source {
		return false
	}
	expr, err := (&syntax.FileOptions{}).ParseExpr("value", source, syntax.RetainComments)
	if err != nil {
		return false
	}
	commented := false
	syntax.Walk(expr, func(n syntax.Node) bool {
		if n != nil && n.Comments() != nil {
			commented = true
		}
		return true
	})
	if commented {
		return false
	}
	// The strict parser ignores what follows the expression on a later line or
	// in a comment; the span of buildtools shows that there is nothing.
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

// inParentheses reports whether all of an expression is in parentheses that it
// does not need. Those of a tuple make it one value, so they are needed.
func inParentheses(source string) bool {
	expr, err := (&syntax.FileOptions{}).ParseExpr("value", source, 0)
	paren, ok := expr.(*syntax.ParenExpr)
	if err != nil || !ok {
		return false
	}
	_, tuple := paren.X.(*syntax.TupleExpr)
	return !tuple
}

// suggest is the fix of the edit for a change of the node, or None if the edit
// is not safe to make. No other fix may change the node in the same pass, so two
// checks cannot both add one argument.
func suggest(content []byte, edit linter.Replacement, changed build.Expr) starlark.Value {
	start, end := changed.Span()
	edit.ScopeStart, edit.ScopeEnd = start.Byte, end.Byte
	// buildtools does not end a line at a lone carriage return and Starlark
	// does, so what a span covers is not what runs.
	if bytes.Count(content, []byte("\r")) != bytes.Count(content, []byte("\r\n")) {
		return starlark.None
	}
	if edit.Start < 0 || edit.End < edit.Start || edit.End > len(content) {
		return starlark.None
	}
	// A comment in what is written over would be lost.
	replaced := content[edit.Start:edit.End]
	if bytes.ContainsRune(replaced, '#') && !strings.HasPrefix(edit.Content, ","+string(replaced)) {
		return starlark.None
	}
	return &fixValue{edit}
}

// setArg is the edit that gives the call the keyword argument. There is none if
// the call has no such keyword and a positional argument, *args or **kwargs may
// already bind the name.
func setArg(content []byte, call *build.CallExpr, name, value string) (linter.Replacement, bool) {
	positional := false
	for _, arg := range call.List {
		assign, ok := arg.(*build.AssignExpr)
		if !ok {
			positional = true
			continue
		}
		if key, ok := assign.LHS.(*build.Ident); ok && key.Name == name {
			start, end := assign.RHS.Span()
			return linter.Replacement{Content: value, Start: start.Byte, End: end.Byte}, true
		}
	}
	if positional {
		return linter.Replacement{}, false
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
