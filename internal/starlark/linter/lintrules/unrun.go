package lintrules

import "github.com/albertocavalcante/sky/internal/starlark/linter"

// Unrun returns a rule that reports nothing for each check, for a command or a
// server that does not run the code of the project. Settings can name the
// checks, and listings show them.
func Unrun(checks []linter.Check) []*linter.Rule {
	rules := make([]*linter.Rule, len(checks))
	for i, check := range checks {
		severity := linter.SeverityWarning
		if check.HasSeverity {
			severity = check.Severity
		}
		doc := check.Doc
		if doc == "" {
			doc = "Project check " + check.Function + " in " + check.File + "."
		}
		rules[i] = &linter.Rule{
			Name:     check.ID,
			Category: linter.CheckCategory,
			Severity: severity,
			Doc:      doc + " skylint runs it, the editor does not.",
			Run:      func(*linter.Pass) (any, error) { return nil, nil },
		}
	}
	return rules
}
