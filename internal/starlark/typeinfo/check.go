package typeinfo

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/albertocavalcante/starlark-hir-go/infer"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
)

// CodeTypeError is the code of an operation that fails for the types of its values.
const CodeTypeError = "type-error"

// Parse reads the source of a file in the environment env. The result is nil if the
// source has syntax errors.
func Parse(src []byte, env builtins.Environment) *File {
	tree := parser.ParseFile(bytes.TrimPrefix(src, []byte("\ufeff")))
	file, ok := ast.AsFile(tree.Root())
	if !ok || len(tree.Diagnostics()) > 0 {
		return nil
	}
	return New(file, hir.New(file, "", hirhost.Of(env)), env)
}

// AddCheck adds the problems of Check to those that a checker found in the same
// source. It adds nothing to a syntax error, and f can be nil then. The only error is
// that of ctx.
func (f *File) AddCheck(ctx context.Context, filename string, src []byte, found []checker.Diagnostic) ([]checker.Diagnostic, error) {
	if f == nil || slices.ContainsFunc(found, func(d checker.Diagnostic) bool { return d.Code == "parse-error" }) {
		return found, nil
	}
	problems, err := f.Check(ctx, filename, src)
	if len(problems) == 0 {
		return found, err
	}
	all := slices.Concat(found, problems)
	slices.SortStableFunc(all, func(a, b checker.Diagnostic) int {
		if a.Pos.Line != b.Pos.Line {
			return int(a.Pos.Line) - int(b.Pos.Line)
		}
		return int(a.Pos.Col) - int(b.Pos.Col)
	})
	return all, nil
}

// Check returns the operations that fail for the types of their values. src is the
// source of the file, without syntax errors. The only error is that of ctx.
//
// Types do not depend on the conditions around a value yet. So no operation on None is
// reported: files write `x.name if x else None` for an x that is None. A None that does
// not fit an annotation is.
func (f *File) Check(ctx context.Context, filename string, src []byte) ([]checker.Diagnostic, error) {
	bom := len(src) - len(bytes.TrimPrefix(src, []byte("\ufeff")))
	var problems []checker.Diagnostic
	for unit := range f.code.Units() {
		messages, err := f.infer.Check(ctx, unit)
		if err != nil {
			return nil, err
		}
		for _, m := range messages {
			// The type of the string "None" is Literal["None"].
			text := strings.ReplaceAll(m.Text, `["None"]`, "")
			if m.Kind != infer.WrongType && strings.Contains(text, `"None"`) {
				continue
			}
			at := unit.Span(m.At)
			problems = append(problems, checker.Diagnostic{
				Pos:      annotation.PositionAt(filename, src, bom+at.Start),
				End:      annotation.PositionAt(filename, src, bom+at.End),
				Severity: checker.SeverityWarning,
				Code:     CodeTypeError,
				Kind:     kindOf(m.Kind),
				Message:  lowerFirst(m.Text),
			})
		}
	}
	return problems, nil
}

func kindOf(k infer.Kind) checker.Kind {
	if k == infer.NotIterable {
		return checker.NotIterable
	}
	return checker.OtherKind
}

func lowerFirst(s string) string {
	first, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(first)) + s[size:]
}
