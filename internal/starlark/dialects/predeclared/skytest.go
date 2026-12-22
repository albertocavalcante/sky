package predeclared

import (
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// SkytestNames are the names skytest binds in every file it runs. They are listed
// here so that checkers need not link the test runner; a test in the tester package
// fails when they fall out of step with it.
var SkytestNames = []string{"assert", "json", "struct"}

// Skytest returns the names skytest adds to the file at path, which apply on
// top of the environment of the file's dialect and kind. It returns false for
// a file that skytest does not run by default.
func Skytest(path string) (builtins.Environment, bool) {
	if !filekind.IsSkytest(path) {
		return builtins.Environment{}, false
	}
	return builtins.Environment{Names: slices.Clone(SkytestNames)}, true
}
