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
	opts.Files = describe(dialectName, kind, env)
	return opts.WithEnvironment(env)
}

// describe names the files of a dialect and kind in a message.
func describe(dialectName string, kind filekind.Kind, env builtins.Environment) string {
	where := "the " + dialectName + " dialect"
	switch {
	case env.Syntax.Files != "":
		return env.Syntax.Files + " of " + where
	case kind.IsTopLevel():
		return kind.String() + " files of " + where
	}
	return where
}

// WithEnvironment returns a copy of the options whose predeclared names
// include the environment's names. The copy is as open as the more open of
// the options and the environment. Core names the host does not bind are
// removed, and the environment's syntax rules, if any, replace the options'.
func (o Options) WithEnvironment(env builtins.Environment) Options {
	if len(env.MissingCore) > 0 {
		o.Universal = maps.Clone(o.Universal)
		for _, name := range env.MissingCore {
			delete(o.Universal, name)
		}
	}
	if env.Syntax != (builtins.SyntaxRules{}) {
		o.Syntax = env.Syntax
	}
	predeclared := make(map[string]bool, len(o.Predeclared)+len(env.Names))
	maps.Copy(predeclared, o.Predeclared)
	for _, name := range env.Names {
		predeclared[name] = true
	}
	o.Predeclared = predeclared
	o.Openness = max(o.Openness, env.Openness)
	o.Buck2Escapes = o.Buck2Escapes || env.Buck2Escapes
	o.RebindGlobals = o.RebindGlobals || env.RebindGlobals
	o.Types = max(o.Types, env.Types)
	if len(env.Namespaces) > 0 {
		namespaces := maps.Clone(env.Namespaces)
		for name, namespace := range o.Namespaces {
			if namespaces[name] == nil {
				namespaces[name] = namespace
			}
		}
		o.Namespaces = namespaces
	}
	if env.Syntax.NoControl || env.TopLevelControl || env.While || env.GlobalReassign || env.LoadBindsGlobally {
		opts := syntax.FileOptions{Set: true}
		if o.FileOptions != nil {
			opts = *o.FileOptions
		}
		// rejectedSyntax reports these statements, so the resolver must not.
		opts.TopLevelControl = opts.TopLevelControl || env.TopLevelControl || env.Syntax.NoControl
		opts.While = opts.While || env.While
		opts.GlobalReassign = opts.GlobalReassign || env.GlobalReassign
		opts.LoadBindsGlobally = opts.LoadBindsGlobally || env.LoadBindsGlobally
		o.FileOptions = &opts
	}
	return o
}

// WithDialect applies the resolver feature that the current Starlark runtime
// supports. F-string features are intentionally not mapped: the runtime cannot
// parse them. Type annotations depend on the kind of file, so they are a part of
// its environment.
func (o Options) WithDialect(d dialect.Dialect) Options {
	opts := syntax.FileOptions{Set: true}
	if o.FileOptions != nil {
		opts = *o.FileOptions
	}
	opts.While = d.Features.EnableWhile
	o.FileOptions = &opts
	return o
}
