package dialects

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	bazel "github.com/albertocavalcante/bazel-cst-go"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
	"github.com/albertocavalcante/sky/internal/starlark/resolver"
	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// Read-only copies of Bazel's static marker and build-file lists to avoid
// per-call defensive clones inside label resolution helpers.
var (
	bazelBuildFiles  = repository.PackageFiles("bazel")
	bazelRepoMarkers = repository.Markers("bazel")
)

// Labels are read from the files on disk. Nothing runs Bazel or evaluates a
// package, so only the main repository is known.
// https://bazel.build/concepts/labels

// bazelTargetFiles is TargetFiles for Bazel. A label of an existing source file
// gives that file and no call. Other labels give the build files of the package
// and the name of the target. A string without "//" or ":" is only read as a
// file, and only in a build file, because most such strings are not labels.
func bazelTargetFiles(workspace, from, literal string) ([]string, string, string) {
	inBuildFile := slices.Contains(bazelBuildFiles, filepath.Base(from))
	bare := !strings.HasPrefix(literal, "@") && !strings.HasPrefix(literal, "//") && !strings.HasPrefix(literal, ":")
	if bare {
		if !inBuildFile {
			return nil, "", ""
		}
		literal = ":" + literal
	}
	label, ok := bazel.ParseLabel(literal)
	if !ok {
		return nil, "", ""
	}
	repoRoot := resolver.RepositoryRoot(from, bazelRepoMarkers, nil)
	root := repoRoot
	if root == "" {
		root = workspace
	}
	if label.Repo != "" && (label.IsCanonicalRepo || label.Repo != ownRepositoryName(root)) {
		return nil, "", ""
	}

	pkg, target := label.Package, label.Target
	if label.IsImplicitTarget {
		if pkg == "" {
			return nil, "", ""
		}
		target = path.Base(pkg)
	}
	if !labelPath(target) || pkg != "" && !labelPath(pkg) {
		return nil, "", ""
	}

	var dir string
	switch {
	case !label.IsRelative:
		dir = filepath.Join(root, filepath.FromSlash(pkg))
		// A marker above the opened folder may belong to something else.
		if !atOrInside(workspace, root) && !isPackage(dir, from) {
			root = workspace
			dir = filepath.Join(root, filepath.FromSlash(pkg))
		}
	case inBuildFile:
		dir = filepath.Dir(from)
	default:
		dir = resolver.PackageDir(root, from, bazelBuildFiles, nil)
	}
	// If root came from RepositoryRoot(from, ...) and dir is from's own directory,
	// RepositoryRoot already proved no ancestor strictly below root holds a repo marker.
	skipAncestors := repoRoot != "" && root == repoRoot && dir == filepath.Dir(from)
	if !isPackage(dir, from) || !exactCase(root, dir) || crossesBoundary(root, dir, target, skipAncestors) {
		return nil, "", ""
	}

	file := filepath.Join(dir, filepath.FromSlash(target))
	// exactCase(root, dir) already checked root..dir, and isRegular(file) checks
	// file's own basename, so only intermediate subdirs inside target remain.
	isSource := isRegular(file) && (!strings.Contains(target, "/") || exactCase(dir, filepath.Dir(file)))
	// A rule shadows a source file of its name.
	if isSource && !declaresRule(dir, target) {
		return []string{file}, "", ""
	}
	if bare && !isSource {
		return nil, "", ""
	}
	paths := make([]string, len(bazelBuildFiles))
	for i, name := range bazelBuildFiles {
		paths[i] = filepath.Join(dir, name)
	}
	return paths, "name", target
}

// bazelMappedLoads resolves loads that name the main repository by its own
// name, such as "@me//pkg:defs.bzl". Other forms are not mapped.
func bazelMappedLoads(workspace, from string) func(string) string {
	root := resolver.RepositoryRoot(from, bazelRepoMarkers, nil)
	if root == "" {
		root = workspace
	}
	// Read once: one lookup serves all the loads of a request.
	own := ownRepositoryName(root)
	if own == "" {
		return nil
	}
	return func(module string) string {
		label, ok := bazel.ParseLabel(module)
		if !ok || label.IsCanonicalRepo || label.IsImplicitTarget || label.Repo != own ||
			!labelPath(label.Target) || label.Package != "" && !labelPath(label.Package) {
			return ""
		}
		dir := filepath.Join(root, filepath.FromSlash(label.Package))
		if crossesBoundary(root, dir, label.Target, false) {
			return ""
		}
		return filepath.Join(dir, filepath.FromSlash(label.Target))
	}
}

// labelPath reports whether s is a relative path that stays below its start on
// every operating system.
func labelPath(s string) bool {
	return s != "." && path.Clean(s) == s && filepath.IsLocal(filepath.FromSlash(s)) &&
		!strings.ContainsAny(s, "\\:\x00")
}

func atOrInside(dir, file string) bool {
	rel, err := filepath.Rel(dir, file)
	return err == nil && filepath.IsLocal(rel)
}

// dirHasEntry reports whether dir contains an entry with exact name without
// sorting or allocating os.DirEntry wrappers.
func dirHasEntry(dir, name string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	for {
		names, err := f.Readdirnames(64)
		if slices.Contains(names, name) {
			return true
		}
		if err != nil {
			return false
		}
	}
}

// isRegular reports whether file is a regular file with exactly this base
// name. Some file systems ignore case, so that "build" would find BUILD.
func isRegular(file string) bool {
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return dirHasEntry(filepath.Dir(file), filepath.Base(file))
}

// exactCase reports whether the directory entries from root down to file are
// spelled as in file. Bazel names are case-sensitive. What is not on disk, such
// as the folder of an unsaved file, has no other spelling.
func exactCase(root, file string) bool {
	for current := file; current != root && atOrInside(root, current); current = filepath.Dir(current) {
		if _, err := os.Lstat(current); os.IsNotExist(err) {
			continue
		}
		if !dirHasEntry(filepath.Dir(current), filepath.Base(current)) {
			return false
		}
	}
	return true
}

// declaresRule reports whether the saved build file of the package in dir has a
// top-level call with this literal name. The file is parsed, never run.
func declaresRule(dir, name string) bool {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	for _, buildFile := range bazelBuildFiles {
		info, err := root.Stat(buildFile)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > 4<<20 {
			return false
		}
		src, err := root.ReadFile(buildFile)
		if err != nil {
			return false
		}
		// Without escapes, a Starlark string literal equal to name must appear
		// verbatim in the source bytes.
		if !bytes.Contains(src, []byte(name)) && bytes.IndexByte(src, '\\') < 0 {
			return false
		}
		file, err := syntax.Parse(buildFile, source.WithoutBOM(src), 0)
		if err != nil {
			return false
		}
		return slices.ContainsFunc(file.Stmts, func(stmt syntax.Stmt) bool {
			expr, ok := stmt.(*syntax.ExprStmt)
			if !ok {
				return false
			}
			call, ok := expr.X.(*syntax.CallExpr)
			return ok && keywordString(call, "name") == name
		})
	}
	return false
}

// keywordString returns the literal string of a keyword argument, or "".
func keywordString(call *syntax.CallExpr, keyword string) string {
	for _, arg := range call.Args {
		binary, ok := arg.(*syntax.BinaryExpr)
		if !ok || binary.Op != syntax.EQ {
			continue
		}
		if key, ok := binary.X.(*syntax.Ident); !ok || key.Name != keyword {
			continue
		}
		if literal, ok := binary.Y.(*syntax.Literal); ok {
			value, _ := literal.Value.(string)
			return value
		}
	}
	return ""
}

// isPackage reports whether dir holds a build file. The importing file counts
// even before it is saved.
func isPackage(dir, from string) bool {
	return slices.ContainsFunc(bazelBuildFiles, func(name string) bool {
		file := filepath.Join(dir, name)
		return file == from || isRegular(file)
	})
}

// crossesBoundary reports whether the label of target in the package dir leaves
// its repository or package: a directory down to dir that is another
// repository, or one below dir that is a repository or a package of its own.
func crossesBoundary(root, dir, target string, skipAncestors bool) bool {
	isRepository := func(dir string) bool {
		return slices.ContainsFunc(bazelRepoMarkers, func(name string) bool { return isRegular(filepath.Join(dir, name)) })
	}
	if !skipAncestors {
		for current := dir; current != root && atOrInside(root, current); current = filepath.Dir(current) {
			if isRepository(current) {
				return true
			}
		}
	}
	if !strings.Contains(target, "/") {
		return false
	}
	current := dir
	rest := target
	for {
		part, after, ok := strings.Cut(rest, "/")
		if !ok {
			return false
		}
		current = filepath.Join(current, part)
		if isRepository(current) || isPackage(current, "") {
			return true
		}
		rest = after
	}
}

// ownRepositoryName returns the name by which the repository at root refers to
// itself, or "" if unknown. With MODULE.bazel it is the name of the module.
// Without one it is the name of workspace() in WORKSPACE.bazel or WORKSPACE.
func ownRepositoryName(root string) string {
	if _, err := os.Lstat(filepath.Join(root, "MODULE.bazel")); err == nil {
		return repository.BazelName(root)
	}
	// A root keeps a symlinked file from reading outside the repository.
	dir, err := os.OpenRoot(root)
	if err != nil {
		return ""
	}
	defer func() { _ = dir.Close() }()
	for _, name := range []string{"WORKSPACE.bazel", "WORKSPACE"} {
		info, err := dir.Stat(name)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		src, err := dir.ReadFile(name)
		if err != nil {
			return ""
		}
		return workspaceName(src)
	}
	return ""
}

// workspaceName parses, but never runs, a WORKSPACE file.
func workspaceName(src []byte) string {
	file, err := syntax.Parse("WORKSPACE", source.WithoutBOM(src), 0)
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
		if fn, ok := call.Fn.(*syntax.Ident); !ok || fn.Name != "workspace" {
			continue
		}
		return keywordString(call, "name")
	}
	return ""
}
