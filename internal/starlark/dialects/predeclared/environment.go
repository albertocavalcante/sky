// Package predeclared lists the names each dialect binds before a file runs,
// per kind of file. It holds names only, without documentation, so tools
// that check names do not link the builtin documentation data.
package predeclared

import (
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

//go:generate go run gen_native_rules.go
// buck2_names.go needs a Buck2 binary: see gen_buck2_names.go.

// Provider reports the environments of the bundled dialects.
type Provider struct{}

var _ builtins.EnvironmentProvider = Provider{}

// Environment reports the names a dialect predeclares in a kind of file.
// Plain Starlark predeclares nothing beyond the core universe. Other
// dialects, and kinds a dialect does not have, are unknown: callers then
// check the file as plain Starlark.
func (Provider) Environment(dialect string, kind filekind.Kind) (builtins.Environment, bool) {
	var env builtins.Environment
	var ok bool
	switch dialect {
	case "starlark":
		return builtins.Environment{}, true
	case "bazel":
		env, ok = bazelEnvironments[kind]
		env.Names = slices.Concat(env.Names, bazelNativeRules[kind])
		if kind == filekind.KindWORKSPACE {
			// WORKSPACE files could call every native rule.
			env.Names = append(env.Names, bazelNativeRules[filekind.KindBUILD]...)
		}
		env.Syntax = bazelSyntax[kind]
		env.MissingCore = slices.Clone(bazelMissingCore)
	case "buck2":
		env, ok = buck2Environments[kind]
		if kind == filekind.KindBUCK {
			env.Names = slices.Concat(env.Names, buck2PreludeNames)
		} else {
			env.Names = slices.Clone(env.Names)
		}
	}
	if !ok {
		return builtins.Environment{}, false
	}
	return env, true
}
