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
// a loop over a string or a depset, and a sum of dictionaries or depsets.
func Merge(diagnostics []checker.Diagnostic, findings []linter.Finding) ([]checker.Diagnostic, []linter.Finding) {
	// Both tools count columns in characters and point to the start of the name.
	type position struct{ line, column int }

	boundTwice := make(map[position]bool)
	for _, d := range diagnostics {
		// Other resolve errors can be at the place of a finding that says
		// something else, such as a private name that is also unused.
		if d.Kind == checker.Reassigned {
			boundTwice[position{int(d.Pos.Line), int(d.Pos.Col)}] = true
		}
	}
	findings = slices.DeleteFunc(slices.Clone(findings), func(f linter.Finding) bool {
		return (f.Rule == "redefined-variable" || f.Rule == "load") && boundTwice[position{f.Line, f.Column}]
	})

	unused := make(map[position]bool)
	type ruleAt struct {
		position
		rule string
	}
	advice := make(map[ruleAt]bool) // for operations that also fail
	for _, f := range findings {
		switch f.Rule {
		case "string-iteration", "dict-concatenation", "depset-iteration", "depset-union":
			advice[ruleAt{position{f.Line, f.Column}, f.Rule}] = true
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
		case d.Kind == checker.NotIterable:
			return advice[ruleAt{at, "string-iteration"}] || advice[ruleAt{at, "depset-iteration"}]
		// The type checker does not give the operator and the types in another way.
		case d.Code == typeinfo.CodeTypeError && strings.HasPrefix(d.Message, `operator "+" not supported for types "dict[`):
			return advice[ruleAt{at, "dict-concatenation"}]
		case d.Code == typeinfo.CodeTypeError && strings.Contains(d.Message, `"depset"`) &&
			(strings.HasPrefix(d.Message, `operator "+`) || strings.HasPrefix(d.Message, `operator "|`)):
			return advice[ruleAt{at, "depset-union"}]
		}
		return false
	})
	return diagnostics, findings
}
