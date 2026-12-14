package sarifreport

import (
	"io"

	sarif "github.com/albertocavalcante/sarif-go"

	"github.com/albertocavalcante/sky/internal/sarifexport"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// Reporter adapts lint results and source snapshots to SARIF 2.1.0.
// It always writes a report: findings it cannot place precisely keep a coarser
// region, and findings or files it cannot represent at all become tool
// execution notifications that name the file and line.
type Reporter struct {
	Root, Version string
	Rules         []*linter.Rule
}

func (r *Reporter) Report(w io.Writer, result *linter.Result) error {
	report, err := sarifexport.New(r.Root, sarifexport.LFLines)
	if err != nil {
		return err
	}
	tool := sarif.Tool{Name: "skylint", Version: r.Version, InformationURI: "https://github.com/albertocavalcante/sky"}
	for _, rule := range r.Rules {
		tool.Rules = append(tool.Rules, sarif.Rule{ID: rule.Name, Description: rule.Doc, HelpURI: rule.URL})
	}
	for file, content := range result.Sources {
		report.AddSource(file, content)
	}
	for _, f := range result.Findings {
		level := "note"
		switch f.Severity {
		case linter.SeverityError:
			level = "error"
		case linter.SeverityWarning:
			level = "warning"
		}
		finding := sarifexport.Finding{
			File: f.FilePath, RuleID: f.Rule, Message: f.Message, Level: level,
			Line: f.Line, Column: f.Column, EndLine: f.EndLine, EndColumn: f.EndColumn,
		}
		if f.Replacement != nil {
			finding.Fix = &sarifexport.Replacement{Start: f.Replacement.Start, End: f.Replacement.End, Text: f.Replacement.Content}
		}
		report.Add(finding)
	}
	for _, failure := range result.Errors {
		message := failure.Err.Error()
		if failure.Path != "" {
			message = failure.Path + ": " + message
		}
		report.Fail(message)
	}
	return report.Write(w, tool)
}
