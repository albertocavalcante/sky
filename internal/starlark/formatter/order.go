package formatter

import (
	"bytes"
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

// mergeWorkspaceLoads combines adjacent one-line loads of the same module
// after layout. Never move a binding past a statement in a WORKSPACE file:
// that statement may create the repository the next load refers to.
// Return nil if there is nothing to join or the result cannot be verified.
func mergeWorkspaceLoads(src []byte, path string) []byte {
	if bytes.Count(src, []byte("load(")) < 2 || bytes.Contains(src, []byte("disable=same-origin-load")) {
		return nil
	}
	stmts, err := programTree(src, path)
	if err != nil {
		return nil
	}
	var out bytes.Buffer
	var previous *syntax.LoadStmt
	var names map[string]bool
	var line int32
	var next int
	want := make([]syntax.Stmt, 0, len(stmts))
	for text := range bytes.Lines(src) {
		line++
		var load *syntax.LoadStmt
		for next < len(stmts) {
			stmt := stmts[next]
			start, _ := stmt.Span()
			if start.Line > line {
				break
			}
			next++
			want = append(want, stmt)
			load, _ = stmt.(*syntax.LoadStmt)
		}
		if load != nil && load.Load.Col == 1 && load.Rparen.Line == line &&
			bytes.HasSuffix(text, []byte(")\n")) && !bytes.ContainsRune(text, '#') {
			join := previous != nil && previous.Module.Raw == load.Module.Raw
			if !join {
				names = make(map[string]bool)
			}
			for _, local := range load.To {
				// Sorting aliases after plain bindings could reverse a rebinding.
				if names[local.Name] {
					return nil
				}
				names[local.Name] = true
			}
			if join {
				rest, ok := bytes.CutPrefix(text, []byte("load("+load.Module.Raw))
				if ok && bytes.HasPrefix(rest, []byte(", ")) {
					out.Truncate(out.Len() - len(")\n"))
					out.Write(rest)
					previous.From = append(previous.From, load.From...)
					previous.To = append(previous.To, load.To...)
					want = want[:len(want)-1]
					continue
				}
			}
			previous = load
		} else {
			previous = nil
		}
		out.Write(text)
	}
	if len(want) == len(stmts) {
		return nil
	}
	got, err := programTree(out.Bytes(), path)
	if err != nil || !sametree.Equal(want, got, sametree.Options{}) {
		return nil
	}
	return out.Bytes()
}
