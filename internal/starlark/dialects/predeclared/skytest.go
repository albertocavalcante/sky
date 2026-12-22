package predeclared

import (
	"path/filepath"
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// SkytestNames are the names skytest binds in every file it runs, and
// SkytestPatterns its default test file patterns. They are listed here so
// that checkers need not link the test runner; a test in the tester package
// fails when they fall out of step with it.
var (
	SkytestNames    = []string{"assert", "json", "struct"}
	SkytestPatterns = []string{"*_test.star", "test_*.star"}
)

// skytestFixtures is the file skytest loads fixtures from, with the same
// names as the tests themselves.
const skytestFixtures = "conftest.star"

// Skytest returns the names skytest adds to the file at path, which apply on
// top of the environment of the file's dialect and kind. It returns false for
// a file that skytest does not run by default. Such a file may still be
// loaded by a test, but its name does not say so.
func Skytest(path string) (builtins.Environment, bool) {
	base := filepath.Base(path)
	runs := base == skytestFixtures || slices.ContainsFunc(SkytestPatterns, func(pattern string) bool {
		matched, _ := filepath.Match(pattern, base)
		return matched
	})
	if !runs {
		return builtins.Environment{}, false
	}
	return builtins.Environment{Names: slices.Clone(SkytestNames)}, true
}
