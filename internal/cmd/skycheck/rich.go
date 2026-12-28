package skycheck

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/cli/diagnostic"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
)

func richFinding(d checker.Diagnostic) diagnostic.Finding {
	f := diagnostic.Finding{
		Path: d.Pos.Filename(), Code: d.Code, Severity: strings.ToLower(d.Severity.String()), Message: d.Message,
		Primary: diagnostic.Span{Line: int(d.Pos.Line), Column: int(d.Pos.Col), EndLine: int(d.End.Line), EndColumn: int(d.End.Col)},
	}
	if d.Code == "parse-error" && (d.End.Line == 0 && d.End.Col == 0 || d.End == d.Pos) {
		f.ContextOnly = true
	}
	if r := d.Related; r != nil && r.Pos.Filename() == f.Path {
		f.Related = diagnostic.Span{Line: int(r.Pos.Line), Column: int(r.Pos.Col), EndLine: int(r.End.Line), EndColumn: int(r.End.Col)}
		f.Label = r.Label
		if d.Code == "duplicate-dict-key" {
			f.Message = "Duplicate dictionary key"
			f.Help = "Keep one entry for this key and choose its value."
		}
	}
	if s := d.Suggestion; s != nil {
		f.Message = fmt.Sprintf("Unknown name '%s'", s.Expected)
		f.Help = fmt.Sprintf("Did you mean '%s'?", s.Replacement)
	}
	return f
}

func captureLines(view diagnostic.View, src []byte, diags []checker.Diagnostic) diagnostic.Source {
	fields := make([]diagnostic.Finding, len(diags))
	for i, d := range diags {
		fields[i] = richFinding(d)
	}
	return view.Capture(src, fields, true)
}

func outputRich(w io.Writer, view diagnostic.View, result checker.Result, sources map[string]diagnostic.Source, failures int) error {
	byFile := map[string][]checker.Diagnostic{}
	for _, d := range result.Diagnostics {
		path := d.Pos.Filename()
		byFile[path] = append(byFile[path], d)
	}
	count := 0
	for _, file := range slices.Sorted(maps.Keys(byFile)) {
		for _, d := range byFile[file] {
			text := view.Render(richFinding(d), sources[file])
			if count > 0 {
				text = "\n" + text
			}
			if _, err := io.WriteString(w, text); err != nil {
				return err
			}
			count++
		}
	}
	if count == 1 && failures == 0 {
		return nil
	}
	summary := diagnostic.Summary(result.FileCount, result.ErrorCount(), result.WarningCount())
	if failures != 0 {
		summary = fmt.Sprintf("Incomplete check: %s checked, %s", diagnostic.Count(result.FileCount, "file"), diagnostic.Count(failures, "input failure"))
	}
	if count > 0 {
		summary = "\n" + summary
	}
	_, err := fmt.Fprintln(w, summary)
	return err
}
