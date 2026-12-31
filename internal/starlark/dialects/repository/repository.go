// Package repository holds the rules by which hosts recognize a repository on
// disk. It is data and parsing only, so that small tools can link it without
// the builtin tables of the dialects package.
package repository

import (
	"slices"
	"strings"

	bazelworkspace "github.com/albertocavalcante/bazel-workspace-go"
)

// Markers returns the names of files that mark a repository root in dialect.
// There is no Buck2 entry: a .buckconfig file does not define a cell on its own.
func Markers(dialect string) []string {
	if strings.EqualFold(dialect, "bazel") {
		return slices.Clone(bazelworkspace.RepoRootMarkers)
	}
	return nil
}

// PackageFiles returns the names of files that mark the directory in which a label such as
// ":defs.bzl" starts in dialect. Without one, it is the directory of the loading file.
// That is always so in Buck2: parse_import_with_config in
// app/buck2_interpreter/src/parse_import.rs of facebook/buck2 at
// 4d9a01bed416a28a1c85f1acaf5fbe602f8de819 joins the name to the current directory.
// Hosts of plain Starlark have no rule for labels; Sky reads them as Bazel does.
func PackageFiles(dialect string) []string {
	if strings.EqualFold(dialect, "buck2") {
		return nil
	}
	return slices.Clone(bazelworkspace.PackageFiles)
}

// BazelName returns the name by which the Bazel module rooted at dir refers to
// itself: repo_name of the module() call in MODULE.bazel, or else its name. The
// file is parsed, never run, so a name that is not a string literal is unknown.
// It returns "" for an unknown name.
func BazelName(dir string) string {
	return bazelworkspace.BazelModuleName(dir)
}
