package dialects

import (
	"path/filepath"
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Environment reports the names a dialect predeclares in a kind of file.
func (provider) Environment(dialect string, kind filekind.Kind) (builtins.Environment, bool) {
	env, ok := predeclared.Provider{}.Environment(dialect, kind)
	if !ok {
		return builtins.Environment{}, false
	}
	if slices.Contains(env.Names, "struct") {
		env.StructConstructor = "struct"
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
