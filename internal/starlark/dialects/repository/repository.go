// Package repository holds the rules by which hosts recognize a repository on
// disk. It is data and parsing only, so that small tools can link it without
// the builtin tables of the dialects package.
package repository

import (
	"os"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/source"

	"go.starlark.net/syntax"
)

// Bazel's own list of repository boundary files.
// https://bazel.build/external/overview#repository
var bazelMarkers = []string{"MODULE.bazel", "REPO.bazel", "WORKSPACE.bazel", "WORKSPACE"}

// Markers returns the names of files that mark a repository root in dialect.
// There is no Buck2 entry: a .buckconfig file does not define a cell on its own.
func Markers(dialect string) []string {
	if strings.EqualFold(dialect, "bazel") {
		return slices.Clone(bazelMarkers)
	}
	return nil
}

// Bazel's names for the file that makes a directory a package.
// https://bazel.build/concepts/build-files
var bazelPackageFiles = []string{"BUILD.bazel", "BUILD"}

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
	return slices.Clone(bazelPackageFiles)
}

// BazelName returns the name by which the Bazel module rooted at dir refers to
// itself: repo_name of the module() call in MODULE.bazel, or else its name. The
// file is parsed, never run, so a name that is not a string literal is unknown.
// It returns "" for an unknown name.
func BazelName(dir string) string {
	// A root keeps a symlinked MODULE.bazel from reading outside dir.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer func() { _ = root.Close() }()
	if info, err := root.Stat("MODULE.bazel"); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	src, err := root.ReadFile("MODULE.bazel")
	if err != nil {
		return ""
	}
	file, err := syntax.Parse("MODULE.bazel", source.WithoutBOM(src), 0)
	if err != nil {
		return ""
	}
	for _, stmt := range file.Stmts {
		expr, ok := stmt.(*syntax.ExprStmt)
		if !ok {
			continue
		}
		call, ok := expr.X.(*syntax.CallExpr)
		if !ok {
			continue
		}
		if fn, ok := call.Fn.(*syntax.Ident); ok && fn.Name == "module" {
			return moduleName(call)
		}
	}
	return ""
}

func moduleName(call *syntax.CallExpr) string {
	args := make(map[string]string)
	for _, arg := range call.Args {
		binary, ok := arg.(*syntax.BinaryExpr)
		if !ok || binary.Op != syntax.EQ {
			return "" // **kwargs could set either name
		}
		key, ok := binary.X.(*syntax.Ident)
		if !ok || (key.Name != "name" && key.Name != "repo_name") {
			continue
		}
		literal, ok := binary.Y.(*syntax.Literal)
		if !ok {
			return ""
		}
		value, ok := literal.Value.(string)
		if !ok {
			return ""
		}
		args[key.Name] = value
	}
	if args["repo_name"] != "" {
		return args["repo_name"]
	}
	return args["name"]
}
