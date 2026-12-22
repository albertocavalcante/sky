package predeclared

import (
	"strings"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
)

// TypesHint names the dialects that a user can choose for the file and that
// accept type annotations, which are an extension and not in the Starlark spec,
// or returns "". It names none for the build and package files of Buck2: they have
// no types there, and no other tool reads them.
func TypesHint(p builtins.EnvironmentProvider, path string) string {
	if choice.Buck2BuildFile(path) {
		return ""
	}
	var names []string
	for _, name := range choice.Names() {
		cl, err := choice.New(name, skyconfig.DialectConfig{}, "", nil)
		if err != nil {
			continue
		}
		class, err := cl.Classify(path)
		if err != nil {
			continue
		}
		if env, ok := p.Environment(class.Dialect, class.FileKind); ok && env.Types != builtins.NoTypes {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return " (" + strings.Join(names, " and ") + " allow them: use --dialect or the [dialect] config)"
}
