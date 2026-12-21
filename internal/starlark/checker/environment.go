package checker

import (
	"maps"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialect"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// OptionsFor returns the default options extended with the environment p
// reports for a dialect and file kind. When p is nil or does not know the
// environment, the file is checked as plain Starlark, so undefined names are
// still reported as errors.
func OptionsFor(p builtins.EnvironmentProvider, dialectName string, kind filekind.Kind) Options {
	opts := DefaultOptions()
	switch dialectName {
	case "starlark":
		opts = opts.WithDialect(dialect.Standard())
	case "bazel":
		opts = opts.WithDialect(dialect.Bazel())
	case "buck2":
		opts = opts.WithDialect(dialect.Buck2())
	}
	if p == nil {
		return opts
	}
	env, known := p.Environment(dialectName, kind)
	if !known {
		return opts
	}
	return opts.WithEnvironment(env)
}

// WithEnvironment returns a copy of the options whose predeclared names
// include the environment's names. The copy is as open as the more open of
// the options and the environment.
func (o Options) WithEnvironment(env builtins.Environment) Options {
	predeclared := make(map[string]bool, len(o.Predeclared)+len(env.Names))
	maps.Copy(predeclared, o.Predeclared)
	for _, name := range env.Names {
		predeclared[name] = true
	}
	o.Predeclared = predeclared
	o.Openness = max(o.Openness, env.Openness)
	if env.TopLevelControl || env.GlobalReassign || env.LoadBindsGlobally {
		opts := syntax.FileOptions{Set: true}
		if o.FileOptions != nil {
			opts = *o.FileOptions
		}
		opts.TopLevelControl = opts.TopLevelControl || env.TopLevelControl
		opts.GlobalReassign = opts.GlobalReassign || env.GlobalReassign
		opts.LoadBindsGlobally = opts.LoadBindsGlobally || env.LoadBindsGlobally
		o.FileOptions = &opts
	}
	return o
}

// WithDialect applies the resolver feature that the current Starlark runtime
// supports. Annotation and f-string features are intentionally not mapped:
// the runtime cannot resolve annotations or parse f-strings.
func (o Options) WithDialect(d dialect.Dialect) Options {
	opts := syntax.FileOptions{Set: true}
	if o.FileOptions != nil {
		opts = *o.FileOptions
	}
	opts.While = d.Features.EnableWhile
	o.FileOptions = &opts
	return o
}
