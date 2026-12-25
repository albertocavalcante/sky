// Package resolver provides interfaces for resolving Starlark load() statements.
package resolver

import (
	"os"
	"path/filepath"
	"strings"
)

// ModuleID uniquely identifies a module for caching and deduplication.
type ModuleID string

// Resolution contains the result of resolving a load statement.
type Resolution struct {
	// ModuleID is the canonical identifier for this module.
	// Used for caching and detecting duplicate loads.
	ModuleID ModuleID

	// Candidates contains file paths that could satisfy this load,
	// in priority order (first is preferred).
	Candidates []string

	// External is true if this is an external/remote dependency
	// (e.g., from a Bazel external repository).
	External bool

	// Error is non-nil if resolution failed.
	Error error
}

// OK returns true if the resolution succeeded.
func (r Resolution) OK() bool {
	return r.Error == nil && len(r.Candidates) > 0
}

// LoadResolver resolves load() statements to file paths.
//
// Planned: one load resolver for all tools and dialects (#540).
type LoadResolver interface {
	// ResolveLoad resolves a load string from a source file.
	//
	// fromFile is the absolute path of the file containing the load() statement.
	// loadString is the first argument to load(), e.g., "//foo:bar.bzl" or ":lib.bzl".
	//
	// Returns a Resolution containing candidate file paths.
	ResolveLoad(fromFile, loadString string) Resolution

	// WorkspaceRoot returns the workspace root path, if known.
	// Returns empty string if the workspace root cannot be determined.
	WorkspaceRoot() string
}

// ResolverFunc is a function type that implements LoadResolver.
type ResolverFunc struct {
	ResolveFn         func(fromFile, loadString string) Resolution
	WorkspaceRootPath string
}

// ResolveLoad implements the LoadResolver interface.
func (f ResolverFunc) ResolveLoad(fromFile, loadString string) Resolution {
	if f.ResolveFn != nil {
		return f.ResolveFn(fromFile, loadString)
	}
	return Resolution{Error: ErrNoResolver}
}

// WorkspaceRoot implements the LoadResolver interface.
func (f ResolverFunc) WorkspaceRoot() string {
	return f.WorkspaceRootPath
}

// Common errors for resolution.
var (
	// ErrNoResolver indicates no resolver is configured.
	ErrNoResolver = &resolverError{msg: "no resolver configured"}

	// ErrModuleNotFound indicates the module could not be found.
	ErrModuleNotFound = &resolverError{msg: "module not found"}

	// ErrInvalidLoadString indicates the load string is malformed.
	ErrInvalidLoadString = &resolverError{msg: "invalid load string"}
)

type resolverError struct {
	msg string
}

func (e *resolverError) Error() string {
	return e.msg
}

// RepositoryRoot returns the nearest directory at or above file that holds a
// marker file or that isRoot, which may be nil, accepts. It returns "" when
// there is none or when file is not an absolute path.
func RepositoryRoot(file string, markers []string, isRoot func(dir string) bool) string {
	if !filepath.IsAbs(file) {
		return ""
	}
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		if isRoot != nil && isRoot(dir) {
			return dir
		}
		for _, name := range markers {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
				return dir
			}
		}
		if dir == filepath.Dir(dir) {
			return ""
		}
	}
}

// PackageDir finds the nearest directory at or above file, bounded by root, that
// holds a file with one of names. Without one it is the directory of file.
// indexed reports whether a workspace-relative file is present in memory.
func PackageDir(root, file string, names []string, indexed func(string) bool) string {
	root = filepath.Clean(root)
	dir := filepath.Dir(file)
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return dir
	}
	for current := rel; ; current = filepath.Dir(current) {
		d := filepath.Join(root, current)
		for _, name := range names {
			candidate := filepath.Join(d, name)
			r := filepath.Join(current, name)
			if indexed != nil && indexed(filepath.ToSlash(r)) {
				return d
			}
			if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
				return d
			}
		}
		if current == "." {
			break
		}
	}
	return dir
}
