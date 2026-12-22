package formatter

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bazelbuild/buildtools/build"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/sametree"
)

// verifyProgram checks that out is the same program as src. It is for files in
// which only the layout may change.
func verifyProgram(src, out []byte, path string, kind filekind.Kind) error {
	before, err := programTree(src, path)
	if err != nil {
		// The file has syntax that go.starlark.net does not know, so only the
		// order of its statements is checked, and not as strictly.
		if err := verifyNotBindings(src, out, path); err != nil {
			return err
		}
		if !sameStatementOrder(src, out, path, kind) {
			return fmt.Errorf("%w: %s: formatting changes the order of the statements", ErrInvalidFormattedOutput, path)
		}
		return nil
	}
	after, err := programTree(out, path)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
	}
	if before != after {
		return fmt.Errorf("%w: %s: formatting changes the program", ErrInvalidFormattedOutput, path)
	}
	return nil
}

// programTree returns the syntax tree of src as text. The formatter indents
// docstrings again, so their indentation does not count.
func programTree(src []byte, path string) (string, error) {
	f, err := annotation.Parse(&syntax.FileOptions{}, path, src, 0)
	if err != nil {
		return "", err
	}
	for _, doc := range sametree.Docstrings(f.File) {
		lines := strings.Split(doc.Value.(string), "\n")
		for i, line := range lines {
			lines[i] = strings.TrimSpace(line)
		}
		doc.Value = strings.Join(lines, "\n")
	}
	return sametree.Dump(f.Stmts), nil
}

// sameStatementOrder reports whether the top-level statements of src and out
// have the same names in the same order. It is true if buildtools cannot read
// the files.
func sameStatementOrder(src, out []byte, path string, kind filekind.Kind) bool {
	before, err := parse(src, path, kind)
	if err != nil {
		return true
	}
	after, err := parse(out, path, kind)
	return err != nil || slices.Equal(statementNames(before), statementNames(after))
}

func statementNames(f *build.File) []string {
	var statements []string
	for _, stmt := range f.Stmt {
		if _, ok := stmt.(*build.CommentBlock); ok {
			continue
		}
		var names []string
		if load, ok := stmt.(*build.LoadStmt); ok {
			names = append(names, "load", load.Module.Value)
		}
		build.Walk(stmt, func(e build.Expr, _ []build.Expr) {
			if name, ok := e.(*build.Ident); ok {
				names = append(names, name.Name)
			}
		})
		statements = append(statements, strings.Join(names, " "))
	}
	return statements
}
