package filekind

import (
	"path/filepath"
	"slices"
)

// The files that Sky's own tools run, by name. They are listed here so that a tool
// that only needs the names links neither the test runner nor the config loader with
// its interpreter. Tests in the packages tester and skyconfig/loader fail when the
// lists fall out of step with them.
var (
	// SkytestPatterns are the default test file patterns of skytest.
	SkytestPatterns = []string{"*_test.star", "test_*.star"}
	// SkyConfigFiles are the names of the config files that are Starlark.
	SkyConfigFiles = []string{"config.sky", "sky.star"}
)

// skytestFixtures is the file skytest loads fixtures from, with the same
// predeclared names as the tests themselves.
const skytestFixtures = "conftest.star"

// IsSkytest reports whether skytest runs the file at path by default. A test may
// still load other files, but their names do not say so.
func IsSkytest(path string) bool {
	base := filepath.Base(path)
	return base == skytestFixtures || slices.ContainsFunc(SkytestPatterns, func(pattern string) bool {
		matched, _ := filepath.Match(pattern, base)
		return matched
	})
}

// IsSkyConfig reports whether the file at path is a Starlark config of Sky, by name.
func IsSkyConfig(path string) bool {
	return slices.Contains(SkyConfigFiles, filepath.Base(path))
}
