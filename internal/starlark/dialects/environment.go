package dialects

import (
	"path/filepath"
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Environment reports the names a dialect predeclares in a kind of file.
func (p provider) Environment(dialect string, kind filekind.Kind) (builtins.Environment, bool) {
	env, ok := predeclared.Provider{}.Environment(dialect, kind)
	if !ok {
		return builtins.Environment{}, false
	}
	if slices.Contains(env.Names, "struct") {
		env.StructConstructor = "struct"
	}
	if p.BazelRuleFactory(dialect, kind) {
		env.RuleFactory = bazelRuleFactory
	}
	switch dialect {
	case "bazel":
		env.LiteralMethods = bazelMethods
		if kind == filekind.KindBzl {
			env.ProviderFactory = builtins.ProviderFactory{Name: "provider", Fields: "fields", Doc: "doc"}
		}
	case "buck2":
		env.LiteralMethods = buck2Methods
	case "starlark":
		if kind == filekind.KindStarlark {
			env.LiteralMethods = plainMethods
		}
	}
	return env, true
}

// Options that leave explicit public attributes available to the caller.
// In particular, exclude initializer and parent.
// https://bazel.build/versions/8.6.0/rules/lib/globals/bzl#rule
var bazelRuleFactory = builtins.RuleFactory{
	Name: "rule", Implementation: "implementation", Attributes: "attrs", Module: "attr", PrivatePrefix: "_",
	Options: []string{"test", "outputs", "executable", "output_to_genfiles", "fragments", "host_fragments", "toolchains", "doc", "provides", "exec_compatible_with", "analysis_test", "build_setting", "cfg", "exec_groups"},
}

func (provider) BazelRuleFactory(dialect string, kind filekind.Kind) bool {
	return dialect == "bazel" && kind == filekind.KindBzl
}

// TargetRules restricts each catalog to build files. A Buck2 package file
// shares a file kind with BUCK but does not receive the prelude rules.
func (provider) TargetRules(dialect string, kind filekind.Kind, workspace, path string) (builtins.Environment, string) {
	base := filepath.Base(path)
	// A configured filename such as TARGETS may be unknown to the
	// classifier. Only a matching cell configuration can establish it.
	if dialect == "starlark" && kind == filekind.KindUnknown {
		dialect = "buck2"
	}
	switch dialect {
	case "bazel":
		if kind != filekind.KindBUILD || filekind.FromFilename(base) != filekind.KindBUILD {
			return builtins.Environment{}, ""
		}
	case "buck2":
		if base == "PACKAGE" || base == "BUCK_TREE" || (kind != filekind.KindBUCK && filekind.FromFilename(base) != filekind.KindUnknown) {
			return builtins.Environment{}, ""
		}
		cells := buckCells(dialect, workspace, path, importerAliases)
		if cells == nil || !slices.Contains(cells.importerConfig.buildFiles(), base) {
			return builtins.Environment{}, ""
		}
	default:
		return builtins.Environment{}, ""
	}
	return predeclared.TargetRules(dialect), "name"
}
