package checker

import (
	"maps"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// OptionsFor returns the default options extended with the environment p
// reports for a dialect and file kind. When p is nil or does not know the
// environment, the file is checked as plain Starlark, so undefined names are
// still reported as errors.
func OptionsFor(p builtins.EnvironmentProvider, dialect string, kind filekind.Kind) Options {
	opts := DefaultOptions()
	if p == nil {
		return opts
	}
	env, known := p.Environment(dialect, kind)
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
	if env.TopLevelControl {
		opts := syntax.FileOptions{Set: true}
		if o.FileOptions != nil {
			opts = *o.FileOptions
		}
		opts.TopLevelControl = true
		o.FileOptions = &opts
	}
	return o
}
