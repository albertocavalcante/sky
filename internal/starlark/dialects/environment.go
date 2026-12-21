package dialects

import (
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Environment reports the names a dialect predeclares in a kind of file.
func (provider) Environment(dialect string, kind filekind.Kind) (builtins.Environment, bool) {
	return predeclared.Provider{}.Environment(dialect, kind)
}

func (provider) BazelRuleFactory(dialect string, kind filekind.Kind) bool {
	return dialect == "bazel" && kind == filekind.KindBzl
}
