package skycheck

import (
	"io"
	"slices"

	sarif "github.com/albertocavalcante/sarif-go"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/sarifexport"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/version"
)

// outputSARIF writes a complete report or returns an error before writing.
// Diagnostics with unmappable columns retain a coarser location; an
// unrepresentable finding rejects the report rather than hiding an alert.
func outputSARIF(w, stderr io.Writer, root string, result checker.Result, contents map[string][]byte, failures []string, reasons []classifier.Reason) int {
	report, err := sarifexport.New(root, sarifexport.UniversalLines)
	if err != nil {
		cli.Writef(stderr, "skycheck: %v\n", err)
		return exitError
	}
	report.RequireCompleteFindings()
	for file, content := range contents {
		report.AddSource(file, content)
	}
	for _, d := range result.Diagnostics {
		level := d.Severity.String()
		if level == "info" {
			level = "note"
		}
		report.Add(sarifexport.Finding{
			File: d.Pos.Filename(), RuleID: d.Code, Message: d.Message, Level: level,
			Line: int(d.Pos.Line), Column: int(d.Pos.Col), EndLine: int(d.End.Line), EndColumn: int(d.End.Col),
		})
	}
	for _, failure := range failures {
		report.Fail(failure)
	}
	report.Note(classifier.ConflictNote(reasons, report.Name))
	rules := []sarif.Rule{
		{
			ID:          "parse-error",
			Description: "Starlark syntax error",
		},
		{
			ID:          "undefined",
			Description: "Reference to an undefined name",
		},
		{
			ID:          "resolve-error",
			Description: "Starlark name-resolution error",
		},
		{
			ID:          "rejected-syntax",
			Description: "Syntax that the file's host rejects",
		},
		{
			ID:          "unknown-name",
			Description: "Reference to a name that is not defined, loaded or a known builtin of the file's host",
		},
		{
			ID:          "unused",
			Description: "Unused local binding",
		},
	}
	optionalRules := []sarif.Rule{
		{
			ID:          "invalid-type",
			Description: "Type annotation that the file's host does not accept",
		},
		{
			ID:          "attr-executable-missing-cfg",
			Description: "Executable attr.label missing mandatory cfg parameter",
		},
		{
			ID:          "duplicate-label-in-list",
			Description: "Duplicate label in a Bazel label_list attribute",
		},
		{
			ID:          "rule-attr-accessor-mismatch",
			Description: "Rule attribute accessed through an incompatible ctx accessor",
		},
		{
			ID:          "rule-unknown-attr",
			Description: "Access to an undeclared Bazel rule or repository_rule attribute",
		},
		{
			ID:          "run-executable-is-target",
			Description: "ctx.actions.run executable passed a Target from ctx.attr instead of a File or FilesToRunProvider",
		},
		{
			ID:          "ctx-repo-ctx-confusion",
			Description: "Build rule ctx and repository_ctx APIs mixed",
		},
		{
			ID:          "provider-unknown-field",
			Description: "Unknown field on a closed-schema Bazel provider",
		},
		{
			ID:          "callback-signature-mismatch",
			Description: "Bazel callback implementation has an incompatible parameter signature",
		},
	}
	for _, rule := range optionalRules {
		if slices.ContainsFunc(result.Diagnostics, func(d checker.Diagnostic) bool { return d.Code == rule.ID }) {
			rules = append(rules, rule)
		}
	}
	for i := range rules {
		rules[i].HelpURI = "https://albertocavalcante.github.io/sky/tools/skycheck/"
	}
	tool := sarif.Tool{Name: "skycheck", Version: version.String(), InformationURI: "https://github.com/albertocavalcante/sky", Rules: rules}
	if err := report.Write(w, tool); err != nil {
		cli.Writef(stderr, "skycheck: SARIF: %v\n", err)
		return exitError
	}
	if len(failures) > 0 || result.HasErrors() {
		return exitError
	}
	if result.WarningCount() > 0 {
		return exitWarning
	}
	return exitOK
}
