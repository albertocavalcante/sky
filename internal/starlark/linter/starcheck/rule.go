package starcheck

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"go.starlark.net/starlark"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// maxFindings bounds what one check reports for one file.
const maxFindings = 1000

func rule(root string, check linter.Check, function *starlark.Function, options Options) *linter.Rule {
	severity := linter.SeverityWarning
	if check.HasSeverity {
		severity = check.Severity
	}
	rule := &linter.Rule{
		Name:     check.ID,
		Category: linter.CheckCategory,
		Severity: severity,
		Doc:      oneLine(check.Doc),
	}
	if rule.Doc == "" {
		rule.Doc = oneLine(fmt.Sprintf("Project check %s in %s.", check.Function, check.File))
	}
	run := func(p *linter.Pass) (any, error) {
		ctx := p.Context
		if ctx == nil {
			ctx = context.Background()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		reported := 0
		report := func(at *node, message string, fix *fixValue) error {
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
			if fix != nil && options.Fixes {
				finding.Replacement = &fix.edit
			}
			p.Report(finding)
			return nil
		}
		paths := linter.Shared(p, func() checkPaths { return checkPaths{} })
		path, known := paths[root]
		if !known {
			resolved := linter.RunShared(p, func() resolvedDirs { return resolvedDirs{} })
			path = relative(root, p.FilePath, resolved)
			paths[root] = path
		}
		inOrder := options
		if options.Print != nil {
			inOrder.Print = func(message string) { p.InOrder(func() { options.Print(message) }) }
		}
		thread, stop := newThread(ctx, check.ID, inOrder)
		defer stop()
		args := starlark.Tuple{contextValue(p.Content, report), fileValue(p, path)}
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
	rule.Run = func(p *linter.Pass) (any, error) {
		result, err := run(p)
		return result, inert(err)
	}
	return rule
}

// oneLine is text without line breaks or other control characters, which a
// terminal would obey.
func oneLine(text string) string {
	// First the controls that are not space, so that none is left between
	// spaces, or in a text that is otherwise empty.
	text = strings.Map(func(r rune) rune {
		if hidden(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text)
	return commands.Replace(strings.Join(strings.Fields(text), " "))
}

// checkPaths has the file.path of the file of a Pass, for each root.
type checkPaths map[string]string

// resolvedDirs has what each directory is without symbolic links, or "" if that
// cannot be told. The checks of a run share it.
type resolvedDirs map[string]string

// evalSymlinks is replaced by tests.
var evalSymlinks = filepath.EvalSymlinks

func (d resolvedDirs) resolve(dir string) string {
	real, known := d[dir]
	if !known {
		// An error leaves "".
		real, _ = evalSymlinks(dir)
		d[dir] = real
	}
	return real
}

// relative is the path below root with slashes, or the path itself for a file
// outside it.
func relative(root, path string, resolved resolvedDirs) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	if from, ok := below(root, absolute); ok {
		return from
	}
	// The two may reach the same directory through different links.
	realRoot, realDir := resolved.resolve(root), resolved.resolve(filepath.Dir(absolute))
	if realRoot != "" && realDir != "" {
		if from, ok := below(realRoot, filepath.Join(realDir, filepath.Base(absolute))); ok {
			return from
		}
	}
	return filepath.ToSlash(path)
}

func below(root, path string) (string, bool) {
	from, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(from) {
		return "", false
	}
	return filepath.ToSlash(from), true
}

func contextValue(content []byte, report func(*node, string, *fixValue) error) starlark.Value {
	return &node{typ: "ctx", attrs: starlark.StringDict{
		"edit": editValue(content),
		"report": starlark.NewBuiltin("report", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var at starlark.Value
			var message string
			var suggested starlark.Value = starlark.None
			if err := starlark.UnpackArgs(b.Name(), args, kwargs, "node", &at, "message", &message, "fix?", &suggested); err != nil {
				return nil, err
			}
			target, ok := at.(*node)
			if !ok || target.typ == "ctx" || target.typ == "edit" {
				return nil, fmt.Errorf("report: cannot report at a %s", at.Type())
			}
			// A finding is one line in most formats.
			message = oneLine(message)
			if message == "" {
				return nil, errors.New("report: the message is empty")
			}
			fix, ok := suggested.(*fixValue)
			if !ok && suggested != starlark.None {
				return nil, fmt.Errorf("report: fix is a %s, not a fix from ctx.edit", suggested.Type())
			}
			return starlark.None, report(target, message, fix)
		}),
	}}
}
