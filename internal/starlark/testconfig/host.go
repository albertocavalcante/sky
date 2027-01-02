package testconfig

import (
	"path/filepath"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/project"
)

// BazelHost reports whether a test file belongs to Bazel. Its name does not tell, so the
// nearest directory with a marker, such as MODULE.bazel or .buckconfig, decides. It is
// false without a marker, or if that directory has those of two hosts.
func BazelHost(testFile string) bool {
	path, err := filepath.Abs(testFile)
	return err == nil && project.NewMarkers().Owner(path).Dialect == "bazel"
}
