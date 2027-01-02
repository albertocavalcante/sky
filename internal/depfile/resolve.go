// Package depfile identifies the one BUILD file that can own a source edit.
package depfile

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	workspace "github.com/albertocavalcante/bazel-workspace-go"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Failures that distinguish a refused selection from an invalid workspace.
var (
	ErrIgnored   = errors.New("package excluded by .bazelignore")
	ErrNested    = errors.New("package belongs to a nested repository")
	ErrPolicy    = errors.New("cannot establish exclusions from REPO.bazel")
	ErrAmbiguous = errors.New("both BUILD.bazel and BUILD exist")
	ErrMissing   = errors.New("package has no BUILD file")
	errUnsafe    = errors.New("expected a regular workspace file without symlinks")
)

// Resolve returns a slash-separated path relative to root. pkg is empty for
// the root package. Editors supply their open contents after checking the path.
func Resolve(root, pkg string) (string, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	return resolve(r, pkg)
}

// Read checks ownership and reads through the same root handle.
func Read(root, pkg string) (string, []byte, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = r.Close() }()
	name, err := resolve(r, pkg)
	if err != nil {
		return "", nil, err
	}
	data, err := read(r, name)
	return name, data, err
}

// Limit both disk files and editor input to a single bounded snapshot.
const Limit = 4 << 20

func read(r *os.Root, name string) ([]byte, error) {
	f, err := filekind.OpenRegularFileIn(r, filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, Limit+1))
	if len(data) > Limit {
		return nil, errors.New("workspace file exceeds 4 MiB")
	}
	return data, err
}

// Lstat alone can accept another spelling on case-insensitive volumes.
// Check each component so a label cannot bypass a case-sensitive ignore.
func exactName(r *os.Root, name string) bool {
	entries, err := fs.ReadDir(r.FS(), path.Dir(name))
	return err == nil && slices.ContainsFunc(entries, func(entry fs.DirEntry) bool { return entry.Name() == path.Base(name) })
}

func exists(r *os.Root, name string) (bool, error) {
	info, err := r.Lstat(filepath.FromSlash(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || !exactName(r, name) {
		return false, errUnsafe
	}
	return true, nil
}

func markers(r *os.Root, dir string) (bool, error) {
	found := false
	for _, name := range []string{"MODULE.bazel", "REPO.bazel", "WORKSPACE.bazel", "WORKSPACE"} {
		ok, err := exists(r, path.Join(dir, name))
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		found = true
		if dir != "" {
			return true, nil
		}
		if name == "REPO.bazel" {
			src, err := read(r, name)
			if err != nil {
				return false, err
			}
			for line := range bytes.Lines(src) {
				line = bytes.Trim(line, " \t\r\n")
				if len(line) > 0 && line[0] != '#' || bytes.ContainsRune(line, '\r') {
					return false, ErrPolicy
				}
			}
		}
	}
	return found, nil
}

func resolve(r *os.Root, pkg string) (string, error) {
	if pkg != "" && (!fs.ValidPath(pkg) || pkg == "." || strings.ContainsAny(pkg, "\\:") || !filepath.IsLocal(filepath.FromSlash(pkg))) {
		return "", errUnsafe
	}
	ok, err := markers(r, "")
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("no Bazel repository marker at workspace root")
	}
	ignored, err := exists(r, ".bazelignore")
	if err != nil {
		return "", err
	}
	if ignored {
		data, err := read(r, ".bazelignore")
		if err != nil {
			return "", err
		}
		if !utf8.Valid(data) {
			return "", errors.New("invalid .bazelignore encoding")
		}
		rules, err := workspace.ParseIgnore(data)
		if err != nil {
			return "", err
		}
		if rules.Match(pkg) {
			return "", ErrIgnored
		}
	}
	dir := ""
	if pkg != "" {
		for part := range strings.SplitSeq(pkg, "/") {
			dir = path.Join(dir, part)
			info, err := r.Lstat(filepath.FromSlash(dir))
			if errors.Is(err, fs.ErrNotExist) {
				return "", ErrMissing
			}
			if err != nil {
				return "", err
			}
			if !info.IsDir() || !exactName(r, dir) {
				return "", errUnsafe
			}
			nested, err := markers(r, dir)
			if err != nil {
				return "", err
			}
			if nested {
				return "", ErrNested
			}
		}
	}
	var file string
	for _, base := range []string{"BUILD.bazel", "BUILD"} {
		name := path.Join(pkg, base)
		ok, err := exists(r, name)
		if err != nil {
			return "", err
		}
		if ok {
			if file != "" {
				return "", ErrAmbiguous
			}
			file = name
		}
	}
	if file == "" {
		return "", ErrMissing
	}
	return file, nil
}
