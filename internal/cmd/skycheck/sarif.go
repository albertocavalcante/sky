package skycheck

import (
	"io"
	"slices"

	sarif "github.com/albertocavalcante/sarif-go"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/sarifexport"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/typeinfo"
	"github.com/albertocavalcante/sky/internal/starlark/workspacecheck"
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
			File:      d.Pos.Filename(),
			RuleID:    d.Code,
			Message:   d.Message,
			Level:     level,
			Line:      int(d.Pos.Line),
			Column:    int(d.Pos.Col),
			EndLine:   int(d.End.Line),
			EndColumn: int(d.End.Col),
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
			ID:          "call-arguments",
			Description: "Arguments do not match the called function",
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
			ID:          "duplicate-dict-key",
			Description: "Duplicate literal key in a dictionary expression",
		},
		{
			ID:          "unused",
			Description: "Unused local binding",
		},
		{
			ID:          workspacecheck.CodeLoadPrivateSymbol,
			Description: "Load statement imports a private symbol starting with an underscore",
		},
		{
			ID:          workspacecheck.CodeLoadUnresolvedTarget,
			Description: "Load statement references an intra-repo target that does not exist, lacks a BUILD file, or crosses a subpackage boundary",
		},
		{
			ID:          workspacecheck.CodeLoadMissingSymbol,
			Description: "Load statement imports a symbol that is not exported by the target file",
		},
		{
			ID:          workspacecheck.CodeBzlLoadVisibilityViolation,
			Description: "Load statement violates the target Starlark file's visibility() declaration",
		},
		{
			ID:          workspacecheck.CodeLoadCycle,
			Description: "Load statement participates in a cycle of Starlark loads",
		},
		{
			ID:          workspacecheck.CodeBzlmodRepoNameMismatch,
			Description: "Load statement uses a Bzlmod module's name instead of its aliased repo_name",
		},
		{
			ID:          workspacecheck.CodeBzlmodDevDepLeak,
			Description: "Non-dev file loads from a repository declared only with dev_dependency = True",
		},
	}
	optionalRules := []sarif.Rule{
		{
			ID:          checker.CodeDeprecatedArgument,
			Description: "Call that passes a deprecated argument",
		},
		{
			ID:          "load-not-bzl",
			Description: "load() of a file that Bazel cannot load",
		},
		{
			ID:          "invalid-type",
			Description: "Type annotation that the file's host does not accept",
		},
		{
			ID:          "attr-executable-missing-cfg",
			Description: "Executable attr.label missing mandatory cfg parameter",
		},
		{
			ID:          "attr-invalid-cfg",
			Description: "Bazel attribute with a cfg that Bazel rejects",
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
		{
			ID:          "format-percent-mismatch",
			Description: "Invalid Starlark '%' format string or mismatched operand count",
		},
		{
			ID:          "format-method-mismatch",
			Description: "Invalid Starlark str.format() template or missing arguments",
		},
		{
			ID:          "type-compare-nonstring",
			Description: "Comparison of type() result with a non-string builtin or None",
		},
		{
			ID:          typeinfo.CodeTypeError,
			Description: "Operation that fails for the types of its values",
		},
		{
			ID:          "unhashable-element",
			Description: "Unhashable list or dict literal used as a dict key or set/depset element",
		},
		{
			ID:          "frozen-global-mutation",
			Description: "Mutation of a frozen module-level container after module load",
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

	tool := sarif.Tool{
		Name:           "skycheck",
		Version:        version.String(),
		InformationURI: "https://github.com/albertocavalcante/sky",
		Rules:          rules,
	}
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
