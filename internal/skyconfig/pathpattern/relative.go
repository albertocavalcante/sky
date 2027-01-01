package pathpattern

import (
	"path/filepath"
	"strings"
)

// Relative returns the parts of path below the absolute directory rootDir.
// It prefers the lexical path. If that appears to be outside rootDir, it
// resolves aliases of both directories and tries again, returning nil on
// failure. The file itself need not exist. This is not a containment check.
func Relative(rootDir, path string) []string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	if parts := below(rootDir, abs); parts != nil {
		return parts
	}
	root, rootErr := filepath.EvalSymlinks(rootDir)
	dir, dirErr := filepath.EvalSymlinks(filepath.Dir(abs))
	if rootErr != nil || dirErr != nil {
		return nil
	}
	return below(root, filepath.Join(dir, filepath.Base(abs)))
}

// below returns the parts of path relative to dir, or nil if it is not below it.
func below(dir, path string) []string {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil
	}
	return strings.Split(filepath.ToSlash(rel), "/")
}
