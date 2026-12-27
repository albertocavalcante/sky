package dialects

import (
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
