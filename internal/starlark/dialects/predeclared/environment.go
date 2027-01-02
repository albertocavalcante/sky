// Package predeclared lists the names each dialect binds before a file runs,
// per kind of file. It holds checking data without documentation, so tools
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
		return builtins.Environment{StandardRange: kind == filekind.KindStarlark}, true
	case "bazel":
		env, ok = bazelEnvironments[kind]
		env.StandardRange = kind == filekind.KindBzl || kind == filekind.KindBUILD
		env.Names = slices.Concat(env.Names, bazelNativeRules[kind])
		if kind == filekind.KindWORKSPACE {
			// WORKSPACE files could call every native rule.
			env.Names = append(env.Names, bazelNativeRules[filekind.KindBUILD]...)
		}
		env.Syntax = bazelSyntax[kind]
		env.Signatures = bazelSignatures(env.Names)
		if slices.Contains(env.Names, "depset") {
			// https://bazel.build/rules/lib/globals/bzl#depset
			env.Signatures["depset"] = builtins.Signature{Name: "depset", Params: []builtins.Param{
				{Name: "direct"}, {Name: "order"}, {Variadic: true}, {Name: "transitive"},
			}}
			// tools/boundary-probe.sh checks this with Bazel.
			env.OpaqueConstructors = []string{"depset"}
		}
		// Lexer.java, line 571 of 9.3.2; also in 7.7.3 and 8.9.0.
		env.Syntax.ReservesAssert = true
		// Bazel accepts octal escapes \200-\377 unless stringLiteralsAreAsciiOnly
		// is set, which only .scl files do: Lexer.java:389-394 and
		// BzlCompileFunction.java:211 of bazelbuild/bazel at 9.4.0.
		if kind != filekind.KindScl {
			env.Escapes = builtins.BazelEscapes
		}
		env.MissingCore = slices.Clone(bazelMissingCore)
	case "buck2":
		env, ok = buck2Environments[kind]
		// Token::Reserved in starlark-rust/starlark_syntax/src/lexer.rs of
		// facebook/buck2 at 4d9a01bed416a28a1c85f1acaf5fbe602f8de819.
		env.Syntax.ReservesAssert = true
		env.TypeNames = slices.Clone(buck2Types)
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

// TargetRules keeps the binding policy of the build file but limits the
// names to rules. Other globals may also accept a name argument.
func TargetRules(dialect string) builtins.Environment {
	var env builtins.Environment
	switch dialect {
	case "bazel":
		env = bazelEnvironments[filekind.KindBUILD]
		env.Names = slices.Clone(bazelNativeRules[filekind.KindBUILD])
	case "buck2":
		env = buck2Environments[filekind.KindBUCK]
		env.Names = slices.Clone(buck2PreludeNames)
	}
	return env
}
