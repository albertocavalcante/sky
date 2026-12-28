// Package starcheck runs lint checks that a project writes in Starlark. It runs
// code of the project, so only a command that the user told to do so may import
// it, never the language server.
//
// A check reads one file and can only report findings. Its modules are read
// from the directory of the project. Each module and each call has a budget of
// execution steps, but neither the budget nor cancellation interrupts a single
// built-in, such as all(range(1 << 62)), and memory is not bounded. Only
// stopping the process does, so this is for projects that the user trusts.
package starcheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// Category is the category of every rule made from a check.
const Category = "custom"

const (
	// maxSteps is the budget of one module and of one call of a check.
	maxSteps       = 10_000_000
	maxModules     = 100
	maxModuleBytes = 256 << 10
)

// Check declares one rule that a function of a Starlark file implements.
type Check struct {
	// ID is the rule name, as namespace/name.
	ID string
	// File is the module of the function, relative to the root, with slashes.
	File string
	// Function is the name of the function, which takes ctx and file.
	Function string
	// Doc describes the rule.
	Doc string
	// Severity replaces the default, a warning, if HasSeverity is set.
	Severity    linter.Severity
	HasSeverity bool
}

// Options configures Rules.
type Options struct {
	// Print receives what the checks print. Nil discards it.
	Print func(string)
}

// Rules loads the modules of the checks from below root and returns a rule for
// each check, in the same order. ctx cancels the loading; a rule is cancelled
// by the context of its pass.
func Rules(ctx context.Context, root string, checks []Check, options Options) ([]*linter.Rule, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// A finding and file.path are relative to the root, however it is written.
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("the directory of the checks: %w", err)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("opening the directory of the checks: %w", err)
	}
	defer func() { _ = dir.Close() }()
	l := &loader{dir: dir, options: options, modules: map[string]*module{}}

	rules := make([]*linter.Rule, len(checks))
	for i, check := range checks {
		name := path.Clean(check.File)
		if !fs.ValidPath(name) || strings.Contains(name, `\`) {
			return nil, fmt.Errorf("check %s: file %q must be a path below the directory of the checks, with slashes", check.ID, check.File)
		}
		globals, err := l.load(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("check %s: %w", check.ID, err)
		}
		function, ok := globals[check.Function].(*starlark.Function)
		if !ok {
			return nil, fmt.Errorf("check %s: %s has no function %q", check.ID, check.File, check.Function)
		}
		// Any other signature would fail only on a file that the check reads.
		if function.NumParams() != 2 || function.NumKwonlyParams() != 0 || function.HasVarargs() || function.HasKwargs() {
			return nil, fmt.Errorf("check %s: %s must take exactly ctx and file", check.ID, check.Function)
		}
		rules[i] = rule(root, check, function, options)
	}
	return rules, nil
}

type loader struct {
	dir     *os.Root
	options Options
	modules map[string]*module
}

// module is nil while it loads, which is how a cycle shows.
type module struct {
	globals starlark.StringDict
	err     error
}

func (l *loader) load(ctx context.Context, name string) (starlark.StringDict, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if done, seen := l.modules[name]; seen {
		if done == nil {
			return nil, fmt.Errorf("%s loads itself", name)
		}
		return done.globals, done.err
	}
	if len(l.modules) == maxModules {
		return nil, fmt.Errorf("more than %d modules", maxModules)
	}
	l.modules[name] = nil
	globals, err := l.exec(ctx, name)
	l.modules[name] = &module{globals, err}
	return globals, err
}

func (l *loader) exec(ctx context.Context, name string) (starlark.StringDict, error) {
	source, err := l.read(name)
	if err != nil {
		return nil, err
	}
	thread, stop := newThread(ctx, name, l.options)
	defer stop()
	thread.Load = func(_ *starlark.Thread, loaded string) (starlark.StringDict, error) {
		if path.IsAbs(loaded) || strings.ContainsAny(loaded, `:@\`) {
			return nil, fmt.Errorf("load %q: use a path relative to %s", loaded, name)
		}
		return l.load(ctx, path.Join(path.Dir(name), loaded))
	}
	globals, err := starlark.ExecFileOptions(&syntax.FileOptions{Set: true}, thread, name, source, nil)
	// The thread is cancelled from another goroutine, which may be late.
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, withBacktrace(err)
	}
	globals.Freeze()
	return globals, nil
}

// read returns a module. The root refuses a path or a link that leaves it.
func (l *loader) read(name string) ([]byte, error) {
	file, err := filekind.OpenRegularFileIn(l.dir, name)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", name, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxModuleBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxModuleBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", name, maxModuleBytes)
	}
	return data, nil
}

func newThread(ctx context.Context, name string, options Options) (*starlark.Thread, func()) {
	thread := &starlark.Thread{
		Name: name,
		Print: func(_ *starlark.Thread, message string) {
			if options.Print != nil {
				options.Print(message)
			}
		},
	}
	thread.SetMaxExecutionSteps(maxSteps)
	stop := context.AfterFunc(ctx, func() { thread.Cancel("canceled") })
	return thread, func() { stop() }
}

// withBacktrace says where in the Starlark code an error happened.
func withBacktrace(err error) error {
	var eval *starlark.EvalError
	if errors.As(err, &eval) {
		return errors.New(eval.Backtrace())
	}
	return err
}
