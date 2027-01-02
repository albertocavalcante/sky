package workspacecheck

import (
	"path"
	"path/filepath"
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"go.starlark.net/syntax"
)

// preludeFile is the path in a repository of //tools/build_rules:prelude_bazel, whose
// names Bazel adds to every BUILD file of that repository. Bazel has no option for
// another label:
// https://github.com/bazelbuild/bazel/blob/9.0.0/src/main/java/com/google/devtools/build/lib/bazel/rules/BazelRuleClassProvider.java#L227
const preludeFile = "tools/build_rules/prelude_bazel"

// WithoutPreludeNames removes the diagnostics for unbound names that the prelude of
// the repository defines. They are those that package checker found in a Bazel file.
// If the prelude cannot be parsed, its names are not known and all of them go.
func (c *Checker) WithoutPreludeNames(filename string, diags []checker.Diagnostic) []checker.Diagnostic {
	kind := filekind.FromFilename(filename)
	// A file like zlib.BUILD is for another repository.
	if kind != filekind.KindBUILD || isOverlayBuildFile(filename, kind) {
		return diags
	}
	if !slices.ContainsFunc(diags, func(d checker.Diagnostic) bool { return d.Unbound != "" }) {
		return diags // do not look for a prelude
	}
	abs, err := filepath.Abs(filename)
	if err != nil {
		return diags
	}
	run := c.newCheck()
	root := run.findRepoRoot(abs)
	if root == "" {
		return diags
	}
	prelude := filepath.Join(root, filepath.FromSlash(preludeFile))
	// As in Bazel, a prelude that is not in a package does not count.
	if !run.fileExists(prelude) || !run.hasPackageFile(filepath.Dir(prelude)) {
		return diags
	}
	repo := run.getRepoState(root)
	if repo.isIgnored(path.Dir(preludeFile)) {
		return diags
	}
	info := run.getBzlInfo(repo, prelude)
	var kept []checker.Diagnostic
	for _, d := range diags {
		if d.Unbound == "" || info.valid && !info.globals[d.Unbound] {
			kept = append(kept, d)
		}
	}
	return kept
}

// globalNames returns the names that file binds at its top level. Unlike
// extractExports it includes private and loaded names, which a prelude shares too.
func globalNames(file *syntax.File) map[string]bool {
	names := make(map[string]bool)
	add := func(name string) { names[name] = true }
	for _, stmt := range file.Stmts {
		switch s := stmt.(type) {
		case *syntax.DefStmt:
			add(s.Name.Name)
		case *syntax.LoadStmt:
			for _, to := range s.To {
				add(to.Name)
			}
		case *syntax.AssignStmt:
			if s.Op == syntax.EQ {
				eachAssignedIdent(s.LHS, add)
			}
		}
	}
	return names
}
