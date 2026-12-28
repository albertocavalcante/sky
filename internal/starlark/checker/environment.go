package checker

import (
	"maps"
	"strings"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// OptionsFor returns the default options extended with the environment p
// reports for a dialect and file kind. When p is nil or does not know the
// environment, the file is checked as plain Starlark, so undefined names are
// still reported as errors.
func OptionsFor(p builtins.EnvironmentProvider, dialectName string, kind filekind.Kind) Options {
	opts := DefaultOptions()
	if dialectName != "" {
		opts.Dialect = dialectName
	} else if kind.IsBazel() {
		opts.Dialect = "bazel"
	}
	switch dialectName {
	case "starlark", "bazel", "buck2":
		opts.FileOptions = &syntax.FileOptions{Set: true}
	}
	if p == nil {
		return opts
	}
	env, known := p.Environment(dialectName, kind)
	if !known {
		return opts
	}
	if dialectName == "bazel" {
		switch kind {
		case filekind.KindBzl, filekind.KindBzlmod:
			opts.BazelContracts = BazelContractsBzl
		case filekind.KindBUILD:
			opts.BazelContracts = BazelContractsBUILD
		}
	}
	opts.Files = env.Describe(dialectName, kind)
	return opts.WithEnvironment(env)
}

// ForGuessedHost returns a copy of the options for a file whose host is only a
// guess, such as a .bzl file in a project with the markers of Bazel and of
// Buck2: what only one of them rejects is not reported. Hosts give functions of
// the same name other parameters, so calls of predeclared functions are not
// checked either.
func (o Options) ForGuessedHost() Options {
	o.Signatures = nil
	o.GuessedHost = true
	return o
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
	if len(env.Signatures) != 0 || len(o.Signatures) != 0 && len(env.Names) != 0 {
		signatures := make(map[string]builtins.Signature, len(o.Signatures)+len(env.Signatures))
		maps.Copy(signatures, o.Signatures)
		// An overlay may replace a known host function with a different one.
		// A function of a module, such as attr.string, goes with the module.
		replaced := make(map[string]bool, len(env.Names))
		for _, name := range env.Names {
			replaced[name] = true
		}
		for name := range signatures {
			if root, _, _ := strings.Cut(name, "."); replaced[root] {
				delete(signatures, name)
			}
		}
		maps.Copy(signatures, env.Signatures)
		o.Signatures = signatures
	}
	o.Openness = max(o.Openness, env.Openness)
	o.Escapes = max(o.Escapes, env.Escapes)
	o.RebindGlobals = o.RebindGlobals || env.RebindGlobals
	o.FStrings = o.FStrings || env.FStrings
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
