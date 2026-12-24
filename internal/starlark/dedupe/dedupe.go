// Package dedupe removes problems that skylint and skycheck both report.
package dedupe

import (
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// Diagnostics returns the diagnostics that no finding repeats. Both must be of
// the same file. For an unused name that both tools report, skylint's finding is
// the one to show. The arguments are not changed.
func Diagnostics(diagnostics []checker.Diagnostic, findings []linter.Finding) []checker.Diagnostic {
	type position struct{ line, column int }
	unused := make(map[position]bool)
	for _, f := range findings {
		// Rule "load" reports unused loaded symbols. It also reports repeated
		// loads, but at a later binding than the one the checker calls unused,
		// so those never match below.
		if f.Rule == "unused-variable" || f.Rule == "load" {
			unused[position{f.Line, f.Column}] = true
		}
	}
	// Both tools count columns in characters and point to the start of the name.
	return slices.DeleteFunc(slices.Clone(diagnostics), func(d checker.Diagnostic) bool {
		return d.Code == "unused" && unused[position{int(d.Pos.Line), int(d.Pos.Col)}]
	})
}
