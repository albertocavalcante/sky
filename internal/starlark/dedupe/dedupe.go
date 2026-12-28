// Package dedupe removes problems that skylint and skycheck both report.
package dedupe

import (
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/typeinfo"
)

// Merge returns the diagnostics and findings to show together, without repeats.
// Both must be of the same file. The arguments are not changed.
//
// Skylint's finding stays for an unused name. Skycheck's error stays for a name
// that is bound twice, because the host rejects the file. Skylint's advice stays for
// a loop over a string and a sum of dictionaries.
func Merge(diagnostics []checker.Diagnostic, findings []linter.Finding) ([]checker.Diagnostic, []linter.Finding) {
	// Both tools count columns in characters and point to the start of the name.
	type position struct{ line, column int }

	boundTwice := make(map[position]bool)
	for _, d := range diagnostics {
		// Other resolve errors can be at the place of a finding that says
		// something else, such as a private name that is also unused.
		if d.Code == "resolve-error" && strings.HasPrefix(d.Message, "cannot reassign ") {
			boundTwice[position{int(d.Pos.Line), int(d.Pos.Col)}] = true
		}
	}
	findings = slices.DeleteFunc(slices.Clone(findings), func(f linter.Finding) bool {
		return (f.Rule == "redefined-variable" || f.Rule == "load") && boundTwice[position{f.Line, f.Column}]
	})

	unused := make(map[position]bool)
	advice := make(map[position]string) // the rule, for operations that also fail
	for _, f := range findings {
		if f.Rule == "string-iteration" || f.Rule == "dict-concatenation" {
			advice[position{f.Line, f.Column}] = f.Rule
		}
		// Rule "load" also reports repeated loads, but at a later binding than
		// the one the checker calls unused.
		if f.Rule == "unused-variable" || f.Rule == "load" {
			unused[position{f.Line, f.Column}] = true
		}
	}
	diagnostics = slices.DeleteFunc(slices.Clone(diagnostics), func(d checker.Diagnostic) bool {
		at := position{int(d.Pos.Line), int(d.Pos.Col)}
		switch {
		case d.Code == "unused":
			return unused[at]
		case d.Code == typeinfo.CodeTypeError && strings.HasSuffix(d.Message, " is not iterable"):
			return advice[at] == "string-iteration"
		case d.Code == typeinfo.CodeTypeError && strings.HasPrefix(d.Message, `operator "+" not supported for types "dict[`):
			return advice[at] == "dict-concatenation"
		}
		return false
	})
	return diagnostics, findings
}
