package checker

import (
	"fmt"
	"strings"

	"go.starlark.net/syntax"
)

// loadsOfOtherFiles reports load statements that name a file Bazel cannot load:
// the label of a module must end in .bzl or .scl (BzlLoadFunction in
// bazelbuild/bazel). Statements in rejected are already reported.
func loadsOfOtherFiles(f *syntax.File, rejected map[syntax.Position]bool) []Diagnostic {
	var diagnostics []Diagnostic
	syntax.Walk(f, func(n syntax.Node) bool {
		load, ok := n.(*syntax.LoadStmt)
		if !ok {
			return true
		}
		module := load.ModuleName()
		if rejected[load.Load] || strings.HasSuffix(module, ".bzl") || strings.HasSuffix(module, ".scl") {
			return false
		}
		start, end := load.Module.Span()
		diagnostics = append(diagnostics, Diagnostic{
			Pos: start, End: end, Severity: SeverityError, Code: "load-not-bzl",
			Message: fmt.Sprintf("cannot load %q: Bazel loads only .bzl and .scl files", module),
		})
		return false
	})
	return diagnostics
}
