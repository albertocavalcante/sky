package predeclared

import (
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// SkyConfigNames are the names sky binds in its own Starlark config files. They are
// listed here so that checkers need not link the config loader and its interpreter;
// a test in the skyconfig/loader package fails when they fall out of step with it.
var SkyConfigNames = []string{"duration", "getenv", "host_arch", "host_os", "struct"}

// SkyConfig returns the names sky adds to the config file at path. It returns
// false for any other file, by name.
func SkyConfig(path string) (builtins.Environment, bool) {
	if !filekind.IsSkyConfig(path) {
		return builtins.Environment{}, false
	}
	return builtins.Environment{Names: slices.Clone(SkyConfigNames)}, true
}
