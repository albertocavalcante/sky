package linter

import (
	"bytes"
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/lexical"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// KeepsProgram reports whether after can replace before in a file: it must
// parse, and have no fewer comments and statements. A fix can remove a load
// statement, so these do not count here.
//
// go.starlark.net refuses some text that the buildtools parser accepts, such as
// a line with only a comma. It decides if it can parse before.
func KeepsProgram(path string, before, after []byte) bool {
	old, ok := outlineOf(path, before, nil)
	if !ok {
		return false
	}
	fixed, ok := outlineOf(path, after, &old)
	return ok && fixed.keeps(old)
}

// outline counts what a fix must not lose.
type outline struct {
	strict                      bool // go.starlark.net parses the file
	comments, statements, loads int
}

func (o outline) keeps(old outline) bool {
	return o.comments >= old.comments && o.statements >= old.statements
}

// outlineOf counts with the parser that was used for old, if there is one. It
// fails if that parser refuses src.
func outlineOf(path string, src []byte, old *outline) (outline, bool) {
	var o outline
	src = source.WithoutBOM(src)
	comments, _ := lexical.Scan(src)
	o.comments = len(comments)
	if old == nil || old.strict {
		file, err := annotation.Parse(&syntax.FileOptions{}, path, src, 0, annotation.Buck2)
		if err == nil {
			o.strict = true
			syntax.Walk(file.File, func(n syntax.Node) bool {
				switch n.(type) {
				case *syntax.LoadStmt:
					o.loads++
				case syntax.Stmt:
					o.statements++
				}
				return true
			})
			return o, true
		}
		if old != nil {
			return o, false
		}
	}
	file, err := parsecompat.Parse(build.TypeDefault, path, src)
	if err != nil {
		return o, false
	}
	count := func(stmts []build.Expr) {
		for _, stmt := range stmts {
			switch stmt.(type) {
			case *build.LoadStmt:
				o.loads++
			case *build.CommentBlock:
			default:
				o.statements++
			}
		}
	}
	count(file.Stmt)
	build.Walk(file, func(e build.Expr, _ []build.Expr) {
		switch e := e.(type) {
		case *build.DefStmt:
			count(e.Body)
		case *build.ForStmt:
			count(e.Body)
		case *build.IfStmt:
			count(e.True)
			count(e.False)
		}
	})
	return o, true
}

// applySafely is ApplyFixes for the fixes of a file at path. If their result
// does not keep the program, it leaves out the fixes that break it alone. If
// the others break it together, it applies only the first.
func applySafely(path string, content []byte, fixes []*Replacement) (result []byte, applied, skipped int) {
	accepted, applied, skipped := acceptFixes(content, fixes)
	if applied == 0 {
		return content, 0, skipped
	}
	total := applied + skipped
	old, ok := outlineOf(path, content, nil)
	if !ok {
		return content, 0, total
	}
	if result, ok := applyChecked(path, content, accepted, old); ok {
		return result, applied, skipped
	}
	var safe []*Replacement
	for _, fix := range fixes {
		// ApplyFixes ignores a fix that changes nothing or has bad offsets.
		alone, n, _ := acceptFixes(content, []*Replacement{fix})
		if n == 0 {
			continue
		}
		if _, ok := fixAlone(path, content, alone[0], old); ok {
			safe = append(safe, fix)
		}
	}
	accepted, applied, _ = acceptFixes(content, safe)
	if result, ok := applyChecked(path, content, accepted, old); ok {
		return result, applied, total - applied
	}
	return applyFix(content, slices.MinFunc(safe, compareFixes)), 1, total - 1
}

// applyChecked applies accepted fixes, and reports whether the result keeps the
// program. Load statements may only go where a fix alone removes them.
func applyChecked(path string, content []byte, accepted []*Replacement, old outline) ([]byte, bool) {
	result := applyAll(content, accepted)
	if len(accepted) == 0 {
		return result, true
	}
	if len(accepted) == 1 {
		_, ok := fixAlone(path, content, accepted[0], old)
		return result, ok
	}
	fixed, ok := outlineOf(path, result, &old)
	if !ok || !fixed.keeps(old) {
		return nil, false
	}
	loads := old.loads
	for _, fix := range accepted {
		loads += loadLines(fix.Content) - loadLines(string(content[fix.Start:fix.End]))
	}
	if fixed.loads == loads {
		return result, true
	}
	// The text can mislead, so parse the result of each fix that may change the
	// number of loads. This is slow for many fixes.
	loads = old.loads
	for _, fix := range accepted {
		if bytes.Contains(content[fix.Start:fix.End], []byte("load")) || strings.Contains(fix.Content, "load") {
			alone, ok := fixAlone(path, content, fix, old)
			if !ok {
				return nil, false
			}
			loads += alone.loads - old.loads
		}
	}
	return result, fixed.loads >= loads
}

// loadLines counts the lines of text that start a load statement.
func loadLines(text string) int {
	count := 0
	for line := range strings.SplitSeq(text, "\n") {
		if hasLoadLinePrefix(line) {
			count++
		}
	}
	return count
}

func hasLoadLinePrefix(line string) bool {
	rest, ok := strings.CutPrefix(line, "load")
	if !ok {
		return false
	}
	i := 0
	for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
		i++
	}
	return i < len(rest) && rest[i] == '('
}

// fixAlone returns the outline after one fix, and whether the fix keeps the
// program. It may remove as many load statements as its text says.
func fixAlone(path string, content []byte, fix *Replacement, old outline) (outline, bool) {
	fixed, ok := outlineOf(path, applyFix(content, fix), &old)
	removed := bytes.Count(content[fix.Start:fix.End], []byte("load")) - strings.Count(fix.Content, "load")
	return fixed, ok && fixed.keeps(old) && fixed.loads >= old.loads-max(0, removed)
}
