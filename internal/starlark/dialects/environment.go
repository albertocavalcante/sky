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
	if slices.Contains(env.Names, "struct") {
		env.StructConstructor = "struct"
	}
	return env, ok
}

func (provider) BazelRuleFactory(dialect string, kind filekind.Kind) bool {
	return dialect == "bazel" && kind == filekind.KindBzl
}
