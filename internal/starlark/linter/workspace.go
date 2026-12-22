package linter

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// workspaceLocator caches exact directory lookups for one lint operation.
type workspaceLocator struct{ roots map[string]string }

func newWorkspaceLocator() *workspaceLocator {
	return &workspaceLocator{roots: make(map[string]string)}
}

// withinRoot uses path components, not a string prefix, for the boundary.
func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func hasRegularMarker(dir string, names ...string) bool {
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// markerInRoot checks metadata through a root-confined handle so a
// symlinked ancestor cannot lead the scan outside the permitted workspace.
func markerInRoot(root *os.Root, base, dir string, names ...string) bool {
	for _, name := range names {
		rel, err := filepath.Rel(base, filepath.Join(dir, name))
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		info, err := root.Lstat(rel)
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// locate finds the nearest workspace marker, optionally bounded by limit.
// Only marker metadata is inspected while walking ancestors.
func (l *workspaceLocator) locate(file, limit string) (root, pkg, label string) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", "", ""
	}
	if limit != "" {
		limit, err = filepath.Abs(limit)
		if err != nil || !withinRoot(limit, abs) {
			return "", "", ""
		}
	}
	dir := filepath.Dir(abs)
	var boundary *os.Root
	if limit != "" {
		boundary, err = os.OpenRoot(limit)
		if err != nil {
			return "", "", ""
		}
		defer func() { _ = boundary.Close() }()
	}
	cacheKey := dir + "\x00" + limit
	if cached, ok := l.roots[cacheKey]; ok {
		root = cached
	} else {
		if boundary != nil {
			relative, relErr := filepath.Rel(limit, dir)
			if relErr != nil || (relative != "." && !filepath.IsLocal(relative)) {
				return "", "", ""
			}
			for current := relative; ; current = filepath.Dir(current) {
				d := filepath.Join(limit, current)
				if markerInRoot(boundary, limit, d, "MODULE.bazel", "WORKSPACE.bazel", "WORKSPACE") {
					root = d
					break
				}
				if current == "." {
					break
				}
			}
		} else {
			for d := dir; ; d = filepath.Dir(d) {
				if hasRegularMarker(d, "MODULE.bazel", "WORKSPACE.bazel", "WORKSPACE") {
					root = d
					break
				}
				if filepath.Dir(d) == d {
					break
				}
			}
		}
		l.roots[cacheKey] = root
	}
	if root == "" {
		return "", "", ""
	}
	pkgDir := root
	var packageRoot *os.Root
	if boundary == nil {
		packageRoot, err = os.OpenRoot(root)
	}
	if boundary != nil {
		rel, relErr := filepath.Rel(limit, root)
		if relErr != nil || (rel != "." && !filepath.IsLocal(rel)) {
			return "", "", ""
		}
		packageRoot, err = boundary.OpenRoot(rel)
	}
	if err != nil {
		return "", "", ""
	}
	defer func() { _ = packageRoot.Close() }()
	relDir, err := filepath.Rel(root, dir)
	if err != nil || !withinRoot(root, dir) {
		return "", "", ""
	}
	for rel := relDir; ; rel = filepath.Dir(rel) {
		d := filepath.Join(root, rel)
		if markerInRoot(packageRoot, root, d, "BUILD.bazel", "BUILD") {
			pkgDir = d
			break
		}
		if rel == "." {
			break
		}
	}
	pkg, err = filepath.Rel(root, pkgDir)
	if err != nil {
		return "", "", ""
	}
	if pkg == "." {
		pkg = ""
	}
	label, err = filepath.Rel(pkgDir, abs)
	if err != nil || !filepath.IsLocal(label) {
		return "", "", ""
	}
	return root, filepath.ToSlash(pkg), filepath.ToSlash(label)
}

// workspaceReader opens only regular files below root, limits source size and
// prevents symlinks from escaping the root. A nil root disables disk reads.
func workspaceReader(root *os.Root) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		name = filepath.FromSlash(name)
		if root == nil || !filepath.IsLocal(name) || name == "." {
			return nil, os.ErrPermission
		}
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", name)
		}
		const maxDependencyBytes = 8 << 20
		if st.Size() > maxDependencyBytes {
			return nil, fmt.Errorf("%s exceeds dependency size limit", name)
		}
		data, err := io.ReadAll(io.LimitReader(f, maxDependencyBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxDependencyBytes {
			return nil, fmt.Errorf("%s exceeds dependency size limit", name)
		}
		return source.WithoutBOM(data), nil
	}
}
