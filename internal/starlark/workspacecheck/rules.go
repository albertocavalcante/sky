package workspacecheck

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	bazelworkspace "github.com/albertocavalcante/bazel-workspace-go"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"go.starlark.net/syntax"
)

type intraLoadStatus int

const (
	loadSkip intraLoadStatus = iota
	loadExternal
	loadIntraOK
	loadMissingFile
	loadMissingBuild
	loadSubpackageCross
)

type intraLoadResult struct {
	kind           intraLoadStatus
	label          bazelworkspace.Label
	targetFile     string
	targetPkgRel   string
	crossSubpkgRel string
	suggestedLabel string
}

// devExcludedDirs are directory names excluded from bzlmod-dev-dep-leak (C1)
// to prevent false positives on test, example, tooling, and documentation code.
var devExcludedDirs = map[string]bool{
	"tests":             true,
	"test":              true,
	"testing":           true,
	"integration_test":  true,
	"integration_tests": true,
	"javatests":         true,
	"examples":          true,
	"example":           true,
	"e2e":               true,
	"benchmarks":        true,
	"benchmarking":      true,
	"docs":              true,
	"doc":               true,
	"docgen":            true,
	"tools":             true,
	"hack":              true,
	"scripts":           true,
	"dev":               true,
	"hooks":             true,
	"ci":                true,
	"testdata":          true,
	"third_party":       true,
}

func (c *check) checkParsedFile(absFile string, kind filekind.Kind, file *syntax.File) []checker.Diagnostic {
	var diags []checker.Diagnostic

	// Find repo root (if any).
	repoRoot := bazelworkspace.FindRepoRoot(c, absFile)
	var repo *repoState
	if repoRoot != "" {
		repo = c.getRepoState(repoRoot)
		if rel, ok := bazelworkspace.RelSlash(repoRoot, absFile); ok && repo.ignores.Match(rel) {
			// File is inside .bazelignore — skip all workspace checks.
			return nil
		}
	}

	overlayBuild := isOverlayBuildFile(absFile, kind)

	// Collect top-level load() statements.
	var loads []*syntax.LoadStmt
	for _, stmt := range file.Stmts {
		if ls, ok := stmt.(*syntax.LoadStmt); ok {
			loads = append(loads, ls)
		}
	}
	if len(loads) == 0 {
		return nil
	}

	// Rule C6a: load-private-symbol (always applies to Bazel files, even without
	// a repository root).
	for _, ls := range loads {
		for _, from := range ls.From {
			if strings.HasPrefix(from.Name, "_") {
				start, end := from.Span()
				diags = append(diags, checker.Diagnostic{
					Pos:      start,
					End:      end,
					Severity: checker.SeverityError,
					Code:     CodeLoadPrivateSymbol,
					Message:  fmt.Sprintf("symbol %q is private and cannot be loaded", from.Name),
				})
			}
		}
	}

	// Remaining rules require a repository root and do not apply to external
	// overlay BUILD files (e.g. zlib.BUILD).
	if repo == nil || overlayBuild {
		return diags
	}

	callerPkgDir := bazelworkspace.FindPackageDir(c, repo.root, absFile)
	callerPkg, _ := bazelworkspace.RelSlash(repo.root, callerPkgDir)
	allowDevLeak := repo.mod != nil &&
		repo.mod.Present &&
		repo.mod.Name != "" &&
		!repo.inDevExcludedDir &&
		!isExcludedFromDevDepLeak(repo, absFile, kind)
	canHaveCycle := isStarlarkModuleFile(absFile)
	reportedCycleTargets := make(map[string]bool)
	acyclic := make(map[string]bool) // for findCycle
	imports := make(map[*syntax.Ident]builtins.Signature)

	for _, ls := range loads {
		modStr, ok := ls.Module.Value.(string)
		if !ok {
			continue
		}
		modStart, modEnd := ls.Module.Span()
		res := c.resolveIntraRepoLoad(repo, absFile, modStr)

		switch res.kind {
		case loadSkip:
			continue

		case loadExternal:
			// Rules C3 and C1 apply only to apparent single-@ repo names in
			// Bzlmod-evaluated files (not WORKSPACE/WORKSPACE.bazel, which
			// define their own repository names independently of MODULE.bazel).
			if kind != filekind.KindWORKSPACE && repo.mod != nil && repo.mod.Present && !res.label.Canonical && !res.label.Main && res.label.Repo != "" {
				if alias, mismatched := repo.mod.RenamedTarget(res.label.Repo); mismatched {
					diags = append(diags, checker.Diagnostic{
						Pos:      modStart,
						End:      modEnd,
						Severity: checker.SeverityError,
						Code:     CodeBzlmodRepoNameMismatch,
						Message:  fmt.Sprintf("repository %q is aliased to %q via repo_name in MODULE.bazel (use \"@%s//...\")", res.label.Repo, alias, alias),
					})
				} else if allowDevLeak && repo.mod.IsDevOnlyRepo(res.label.Repo) {
					diags = append(diags, checker.Diagnostic{
						Pos:      modStart,
						End:      modEnd,
						Severity: checker.SeverityWarning,
						Code:     CodeBzlmodDevDepLeak,
						Message:  fmt.Sprintf("non-dev file loads from dev-only repository %q (declared with dev_dependency = True in MODULE.bazel)", res.label.Repo),
					})
				}
			}
			continue

		case loadMissingFile:
			diags = append(diags, checker.Diagnostic{
				Pos:      modStart,
				End:      modEnd,
				Severity: checker.SeverityError,
				Code:     CodeLoadUnresolvedTarget,
				Message:  fmt.Sprintf("cannot resolve load %q: file does not exist", modStr),
			})
			continue

		case loadMissingBuild:
			pkgDisplay := "//" + res.targetPkgRel
			diags = append(diags, checker.Diagnostic{
				Pos:      modStart,
				End:      modEnd,
				Severity: checker.SeverityError,
				Code:     CodeLoadUnresolvedTarget,
				Message:  fmt.Sprintf("cannot resolve load %q: package %q has no BUILD or BUILD.bazel file", modStr, pkgDisplay),
			})
			continue

		case loadSubpackageCross:
			diags = append(diags, checker.Diagnostic{
				Pos:      modStart,
				End:      modEnd,
				Severity: checker.SeverityError,
				Code:     CodeLoadUnresolvedTarget,
				Message:  fmt.Sprintf("load %q crosses subpackage boundary %q (use %q)", modStr, "//"+res.crossSubpkgRel, res.suggestedLabel),
			})
			continue

		case loadIntraOK:
			// Target exists, package has BUILD/BUILD.bazel, no subpackage crossing.
		}

		if !isStarlarkModuleFile(res.targetFile) {
			continue
		}

		// Rule C7: load-cycle.
		if canHaveCycle {
			cleanTarget := filepath.Clean(res.targetFile)
			if !reportedCycleTargets[cleanTarget] {
				if chain := c.findCycle(repo, filepath.Clean(absFile), cleanTarget, acyclic); len(chain) > 0 {
					reportedCycleTargets[cleanTarget] = true
					labels := make([]string, len(chain))
					for i, p := range chain {
						labels[i] = c.formatBazelLabel(repo.root, p)
					}
					diags = append(diags, checker.Diagnostic{
						Pos:      modStart,
						End:      modEnd,
						Severity: checker.SeverityError,
						Code:     CodeLoadCycle,
						Message:  fmt.Sprintf("load cycle detected: %s", strings.Join(labels, " -> ")),
					})
				}
			}
		}

		targetInfo := c.getBzlInfo(repo, res.targetFile)
		if !targetInfo.valid {
			// Target failed to read or parse cleanly; skip C6 and C6b to avoid FPs.
			continue
		}

		// Rule C6b: bzl-load-visibility-violation.
		visible := targetInfo.vis.allows(callerPkg, res.targetPkgRel, repo.mod)
		if !visible {
			callerDisplay := "//" + callerPkg
			diags = append(diags, checker.Diagnostic{
				Pos:      modStart,
				End:      modEnd,
				Severity: checker.SeverityError,
				Code:     CodeBzlLoadVisibilityViolation,
				Message:  fmt.Sprintf("Starlark file %q is not visible for loading from package %q", modStr, callerDisplay),
			})
		}
		if visible {
			for i, from := range ls.From {
				if sig, ok := targetInfo.signatures[from.Name]; ok && isPublicSymbol(from.Name) {
					imports[ls.To[i]] = sig
				}
			}
		}

		// Rule C6: load-missing-symbol.
		for _, from := range ls.From {
			if strings.HasPrefix(from.Name, "_") {
				// Already reported by C6a (load-private-symbol).
				continue
			}
			if targetInfo.exports[from.Name] {
				continue
			}
			start, end := from.Span()
			msg := fmt.Sprintf("file %q does not export symbol %q", modStr, from.Name)
			if hint := nearestSymbol(from.Name, targetInfo.sortedExps); hint != "" {
				msg += fmt.Sprintf(" (did you mean %q?)", hint)
			}
			diags = append(diags, checker.Diagnostic{
				Pos:      start,
				End:      end,
				Severity: checker.SeverityError,
				Code:     CodeLoadMissingSymbol,
				Message:  msg,
			})
		}
	}

	if len(imports) > 0 {
		diags = append(diags, checker.CheckLoadedCalls(file, imports)...)
	}
	return diags
}

// resolveIntraRepoLoad classifies and resolves a load() module string from
// absFrom within repo.
func (c *check) resolveIntraRepoLoad(repo *repoState, absFrom, modStr string) intraLoadResult {
	if !bazelworkspace.IsLabel(modStr) {
		return intraLoadResult{kind: loadSkip}
	}
	lbl, err := bazelworkspace.ParseLabel(modStr)
	if err != nil {
		return intraLoadResult{kind: loadSkip}
	}

	if lbl.Repo != "" && !lbl.Main {
		if !repo.mod.IsSelfRepo(lbl.Repo) {
			return intraLoadResult{kind: loadExternal, label: lbl}
		}
	}

	var targetPkgDir string
	var targetPkgRel string
	if lbl.Relative {
		targetPkgDir = bazelworkspace.FindPackageDir(c, repo.root, absFrom)
		rel, ok := bazelworkspace.RelSlash(repo.root, targetPkgDir)
		if !ok {
			return intraLoadResult{kind: loadSkip}
		}
		targetPkgRel = rel
	} else {
		targetPkgRel = lbl.Package
		targetPkgDir = filepath.Join(repo.root, filepath.FromSlash(lbl.Package))
	}

	targetFile := filepath.Join(targetPkgDir, filepath.FromSlash(lbl.File))

	// Skip targets that fall inside .bazelignore.
	if targetRel, ok := bazelworkspace.RelSlash(repo.root, targetFile); ok && repo.ignores.Match(targetRel) {
		return intraLoadResult{kind: loadSkip}
	}
	if targetPkgRel != "" && repo.ignores.Match(targetPkgRel) {
		return intraLoadResult{kind: loadSkip}
	}

	// Check 1: target file must exist as a regular file.
	if !c.fileExists(targetFile) {
		return intraLoadResult{
			kind:         loadMissingFile,
			label:        lbl,
			targetFile:   targetFile,
			targetPkgRel: targetPkgRel,
		}
	}

	// Check 2: target package directory must have a BUILD or BUILD.bazel file.
	if !bazelworkspace.HasMarker(c, targetPkgDir, bazelworkspace.PackageFiles) {
		return intraLoadResult{
			kind:         loadMissingBuild,
			label:        lbl,
			targetFile:   targetFile,
			targetPkgRel: targetPkgRel,
		}
	}

	// Check 3: target must not cross a nested subpackage boundary.
	// Walk from filepath.Dir(targetFile) up to (excluding) targetPkgDir so the
	// deepest owning subpackage is discovered first.
	cleanPkgDir := filepath.Clean(targetPkgDir)
	for dir := filepath.Clean(filepath.Dir(targetFile)); dir != cleanPkgDir; dir = filepath.Dir(dir) {
		if bazelworkspace.HasMarker(c, dir, bazelworkspace.PackageFiles) {
			subPkgRel, _ := bazelworkspace.RelSlash(repo.root, dir)
			fileInSub, err := filepath.Rel(dir, targetFile)
			suggested := "//" + subPkgRel + ":" + filepath.ToSlash(fileInSub)
			if err != nil {
				suggested = "//" + subPkgRel + ":" + filepath.Base(targetFile)
			}
			return intraLoadResult{
				kind:           loadSubpackageCross,
				label:          lbl,
				targetFile:     targetFile,
				targetPkgRel:   targetPkgRel,
				crossSubpkgRel: subPkgRel,
				suggestedLabel: suggested,
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}

	return intraLoadResult{
		kind:         loadIntraOK,
		label:        lbl,
		targetFile:   targetFile,
		targetPkgRel: targetPkgRel,
	}
}

// maxCycleSearchNodes bounds BFS traversal on pathological graphs.
const maxCycleSearchNodes = 4096

// findCycle searches for a shortest directed path from firstTarget back to
// startFile in the intra-repo load graph. If found, returns the full cycle
// [startFile, firstTarget, ..., startFile]; otherwise nil.
//
// acyclic holds files that cannot reach startFile. A search skips them, and adds
// all the files it saw if it ends without a cycle, so that the loads of one file
// do not each walk the libraries they share. A search that stops at the limit or
// at a cycle has not looked at everything behind those files and adds none.
// Skipped files do not count towards the limit, so a later search looks further.
func (c *check) findCycle(repo *repoState, startFile, firstTarget string, acyclic map[string]bool) []string {
	if firstTarget == startFile {
		return []string{startFile, startFile}
	}
	if acyclic[firstTarget] {
		return nil
	}

	queue := []string{firstTarget}
	visited := map[string]bool{firstTarget: true}
	parent := map[string]string{firstTarget: startFile}

	for len(queue) > 0 && len(visited) <= maxCycleSearchNodes {
		cur := queue[0]
		queue = queue[1:]

		info := c.getBzlInfo(repo, cur)
		if !info.valid {
			continue
		}
		for _, next := range info.intraLoads {
			if next == startFile {
				// Reconstruct startFile -> firstTarget -> ... -> cur -> startFile.
				var rev []string
				rev = append(rev, startFile)
				for p := cur; p != startFile; p = parent[p] {
					rev = append(rev, p)
				}
				rev = append(rev, startFile)
				slices.Reverse(rev)
				return rev
			}
			if !visited[next] && !acyclic[next] {
				visited[next] = true
				parent[next] = cur
				queue = append(queue, next)
			}
		}
	}
	if len(queue) == 0 {
		maps.Copy(acyclic, visited)
	}
	return nil
}

// isExcludedFromDevDepLeak implements the strict FP guardrails for C1
// (bzlmod-dev-dep-leak).
//
// In Bazel Bzlmod, BUILD/BUILD.bazel files are only evaluated if a consumer
// explicitly depends on a target in that package, so loading dev tools (such as
// buildifier, gazelle, or stardoc) from BUILD files is idiomatic. C1 is
// therefore scoped strictly to .bzl and .scl files.
func isExcludedFromDevDepLeak(repo *repoState, absFile string, kind filekind.Kind) bool {
	if kind != filekind.KindBzl && kind != filekind.KindScl {
		return true
	}
	base := filepath.Base(absFile)
	if isExcludedDevDepBasename(base) {
		return true
	}
	rel, ok := bazelworkspace.RelSlash(repo.root, absFile)
	if !ok || repo.mod.IsDevOnlyExtension(rel) {
		return true
	}
	parts := strings.Split(rel, "/")
	// Exclude if any directory component in the repo-relative path matches the
	// dev/test/tooling exclusion list.
	for _, dir := range parts[:len(parts)-1] {
		if devExcludedDirs[dir] {
			return true
		}
	}
	return false
}

func isExcludedDevDepBasename(base string) bool {
	stem := strings.TrimSuffix(strings.TrimSuffix(base, ".bzl"), ".scl")
	if stem == "deps" {
		return true
	}
	for _, suffix := range []string{
		"_test",
		"_tests",
		"_test_suite",
		"_dev",
		"_dev_deps",
		"_dev_setup",
	} {
		if strings.HasSuffix(stem, suffix) {
			return true
		}
	}
	for _, prefix := range []string{
		"internal_dev_",
		"non_module_dev_",
		"repositories",
		"stardoc",
		"docgen",
	} {
		if strings.HasPrefix(stem, prefix) {
			return true
		}
	}
	return false
}

// nearestSymbol returns the closest candidate to name (ignoring case and
// underscores) if within half of name's length in edits. Candidates should be
// sorted for deterministic tie-breaking.
func nearestSymbol(name string, candidates []string) string {
	fold := func(s string) []rune {
		return []rune(strings.ToLower(strings.ReplaceAll(s, "_", "")))
	}
	x := fold(name)
	if len(x) == 0 {
		return ""
	}
	best, bestD := "", (len(x)+1)/2
	for _, c := range candidates {
		if c == "" || c == name {
			continue
		}
		cand := fold(c)
		if len(cand) == 0 {
			continue
		}
		d := editDistance(x, cand)
		if d >= 2 && x[0] != cand[0] {
			continue
		}
		if d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

func editDistance(a, b []rune) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			next := min(row[j]+1, row[j-1]+1, prev+cost)
			prev = row[j]
			row[j] = next
		}
	}
	return row[len(b)]
}
