package starcheck

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"go.starlark.net/starlark"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// maxFindings bounds what one check reports for one file.
const maxFindings = 1000

func rule(root string, check Check, function *starlark.Function, options Options) *linter.Rule {
	severity := linter.SeverityWarning
	if check.HasSeverity {
		severity = check.Severity
	}
	rule := &linter.Rule{
		Name:     check.ID,
		Category: Category,
		Severity: severity,
		Doc:      check.Doc,
	}
	if rule.Doc == "" {
		rule.Doc = fmt.Sprintf("Project check %s in %s.", check.Function, check.File)
	}
	rule.Run = func(p *linter.Pass) (any, error) {
		ctx := p.Context
		if ctx == nil {
			ctx = context.Background()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		reported := 0
		report := func(at *node, message string) error {
			if reported == maxFindings {
				return fmt.Errorf("more than %d findings in one file", maxFindings)
			}
			reported++
			finding := linter.Finding{
				Rule: rule.Name, Category: rule.Category, Severity: rule.Severity, Message: message,
				Line: 1, Column: 1,
			}
			if at.at != nil {
				start, end := at.at.Span()
				finding.Line, finding.Column = start.Line, start.LineRune
				finding.EndLine, finding.EndColumn = end.Line, end.LineRune
			}
			p.Report(finding)
			return nil
		}
		thread, stop := newThread(ctx, check.ID, options)
		defer stop()
		args := starlark.Tuple{contextValue(report), fileValue(p, relative(root, p.FilePath))}
		result, err := starlark.Call(thread, function, args, nil)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, withBacktrace(err)
		}
		// Findings that a check returns instead of reporting would be lost.
		if result != starlark.None {
			return nil, fmt.Errorf("%s returned a %s; report findings with ctx.report", check.Function, result.Type())
		}
		return nil, nil
	}
	return rule
}

// relative is the path below root with slashes, or the path itself for a file
// outside it.
func relative(root, path string) string {
	absolute, err := filepath.Abs(path)
	if err == nil {
		var from string
		if from, err = filepath.Rel(root, absolute); err == nil && filepath.IsLocal(from) {
			return filepath.ToSlash(from)
		}
	}
	return filepath.ToSlash(path)
}

func contextValue(report func(*node, string) error) starlark.Value {
	return &node{typ: "ctx", attrs: starlark.StringDict{
		"report": starlark.NewBuiltin("report", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var at starlark.Value
			var message string
			if err := starlark.UnpackArgs(b.Name(), args, kwargs, "node", &at, "message", &message); err != nil {
				return nil, err
			}
			target, ok := at.(*node)
			if !ok || target.typ == "ctx" {
				return nil, fmt.Errorf("report: cannot report at a %s", at.Type())
			}
			// A finding is one line in most formats.
			message = strings.Join(strings.Fields(message), " ")
			if message == "" {
				return nil, errors.New("report: the message is empty")
			}
			return starlark.None, report(target, message)
		}),
	}}
}
