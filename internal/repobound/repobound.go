// Package repobound limits where files named by a repository's own content, such
// as its config or its symbolic links, may lead. A path that the user typed
// needs no such limit.
package repobound

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Boundary is a directory, without symbolic links in its path.
type Boundary struct {
	root string
}

// Around returns the Git repository that contains dir, or dir itself outside
// one. dir must be absolute and without symbolic links.
func Around(dir string) Boundary {
	for d := dir; ; {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return Boundary{d}
		}
		parent := filepath.Dir(d)
		if parent == d {
			return Boundary{dir}
		}
		d = parent
	}
}

// Check returns an error when path is outside the boundary, or is Git's own
// data: a hook runs, and .git/config can hold credentials. path must be absolute
// and without symbolic links. Check reads nothing, so it does not notice a link
// that is made later.
func (b Boundary) Check(path string) error {
	rel, err := filepath.Rel(b.root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("%s is outside %s", path, b.root)
	}
	for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if strings.EqualFold(part, ".git") {
			return fmt.Errorf("%s is Git's own data", path)
		}
	}
	return nil
}
