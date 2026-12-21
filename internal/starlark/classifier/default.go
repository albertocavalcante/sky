package classifier

import (
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// DefaultClassifier is a filename-based classifier that determines
// the dialect and file kind from file paths.
type DefaultClassifier struct{}

// NewDefaultClassifier creates a new default classifier.
func NewDefaultClassifier() *DefaultClassifier {
	return &DefaultClassifier{}
}

// Classify returns the classification for a file path based on its filename and extension.
// The path may be absolute or workspace-relative.
func (c *DefaultClassifier) Classify(path string) (Classification, error) {
	base := filepath.Base(path)
	kind := filekind.FromFilename(base)
	// BUILD.<suffix> is accepted when a caller names it explicitly, but
	// directory discovery intentionally remains narrower.
	if kind == filekind.KindUnknown && strings.HasPrefix(base, "BUILD.") && len(base) > len("BUILD.") {
		kind = filekind.KindBUILD
	}
	return Classification{Dialect: dialectFor(base, kind), FileKind: kind}, nil
}

// dialectFor picks the dialect for a file already classified by kind.
func dialectFor(base string, kind filekind.Kind) string {
	switch {
	case filepath.Ext(base) == ".plz":
		// Please Build reuses KindBUILD but is not Bazel.
		return "starlark"
	case kind.IsBazel():
		return "bazel"
	case kind.IsBuck():
		return "buck2"
	default:
		return "starlark"
	}
}

// SupportsDialect returns true if this classifier handles the named dialect.
func (c *DefaultClassifier) SupportsDialect(dialect string) bool {
	switch dialect {
	case "bazel", "buck2", "starlark":
		return true
	default:
		return false
	}
}
