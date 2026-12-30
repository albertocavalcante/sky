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
	"go.starlark.net/syntax"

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
// Types do not depend on the conditions around a value yet. So there is nothing about
// None: files write `x.name if x else None` for an x that is None.
func (f *File) Check(ctx context.Context, filename string, src []byte) ([]checker.Diagnostic, error) {
	bom := len(src) - len(bytes.TrimPrefix(src, []byte("\ufeff")))
	var loc *sourceLocator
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
			if loc == nil {
				loc = newSourceLocator(filename, src)
			}
			at := unit.Span(m.At)
			problems = append(problems, checker.Diagnostic{
				Pos:      loc.at(bom + at.Start),
				End:      loc.at(bom + at.End),
				Severity: checker.SeverityWarning,
				Code:     CodeTypeError,
				Message:  lowerFirst(m.Text),
			})
		}
	}
	return problems, nil
}

// sourceLocator converts arbitrary byte offsets in src to 1-based line and rune
// column positions, matching go.starlark.net/syntax and annotation.PositionAt
// without rescanning from byte 0 on every diagnostic.
type sourceLocator struct {
	filename string
	src      []byte
	starts   []int // byte offset of the start of each 0-based line
}

func newSourceLocator(filename string, src []byte) *sourceLocator {
	starts := make([]int, 1, 1+bytes.Count(src, []byte{'\n'}))
	starts[0] = 0
	for i := 0; i < len(src); i++ {
		switch src[i] {
		case '\n':
			starts = append(starts, i+1)
		case '\r':
			if i+1 < len(src) && src[i+1] == '\n' {
				i++
			}
			starts = append(starts, i+1)
		}
	}
	return &sourceLocator{filename: filename, src: src, starts: starts}
}

func (l *sourceLocator) at(offset int) syntax.Position {
	if offset <= 0 {
		return syntax.MakePosition(&l.filename, 1, 1)
	}
	if offset > len(l.src) {
		offset = len(l.src)
	}
	next, _ := slices.BinarySearch(l.starts, offset+1)
	lineIdx := next - 1
	lineStart := l.starts[lineIdx]
	line := l.src[lineStart:offset]
	col := int32(1)
	ascii := true
	for i := 0; i < len(line); i++ {
		if line[i] >= utf8.RuneSelf || line[i] == '\r' {
			ascii = false
			break
		}
	}
	if ascii {
		col += int32(len(line))
	} else {
		for pos := lineStart; pos < offset; {
			r, size := utf8.DecodeRune(l.src[pos:])
			pos += size
			if r == '\r' && pos < len(l.src) && l.src[pos] == '\n' {
				continue
			}
			col++
		}
	}
	return syntax.MakePosition(&l.filename, int32(lineIdx+1), col)
}

func lowerFirst(s string) string {
	first, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(first)) + s[size:]
}
