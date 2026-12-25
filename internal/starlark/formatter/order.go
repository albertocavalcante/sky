package formatter

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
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
	// The formatter indents docstrings again, so whitespace in strings that are
	// statements does not count.
	if !sametree.Equal(before, after, sametree.Options{IgnoreStringStatementSpace: true}) {
		return fmt.Errorf("%w: %s: formatting changes the program", ErrInvalidFormattedOutput, path)
	}
	return nil
}

// programTree returns the statements of src.
func programTree(src []byte, path string) ([]syntax.Stmt, error) {
	// These rules keep each type in front of its statement, so a moved one counts.
	f, err := annotation.Parse(&syntax.FileOptions{}, path, src, 0, annotation.Buck2)
	if err != nil {
		return nil, err
	}
	return f.Stmts, nil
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
