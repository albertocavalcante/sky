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
	Root string
	Git  bool // Root is a Git repository
}

// Around returns the Git repository that contains dir, or dir itself outside
// one. dir must be absolute and without symbolic links.
func Around(dir string) Boundary {
	for d := dir; ; {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return Boundary{Root: d, Git: true}
		}
		parent := filepath.Dir(d)
		if parent == d {
			return Boundary{Root: dir}
		}
		d = parent
	}
}

// Check returns an error when path is outside the boundary, or is Git's own
// data: a hook runs, and .git/config can hold credentials. path must be absolute
// and without symbolic links. A link that is made after Check is not noticed.
func (b Boundary) Check(path string) error {
	rel, err := filepath.Rel(b.Root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("%s is outside %s", path, b.Root)
	}
	dir := b.Root
	for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		// A file system can accept other spellings of .git: HFS+ ignores zero-width
		// characters, and Windows has short names and drops trailing dots.
		if strings.EqualFold(part, ".git") || sameFile(filepath.Join(dir, part), filepath.Join(dir, ".git")) {
			return fmt.Errorf("%s is Git's own data", path)
		}
		dir = filepath.Join(dir, part)
	}
	return nil
}

func sameFile(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}
