package workspacecheck

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"go.starlark.net/syntax"
)

type visibilityKind int

const (
	// visPublic means no visibility() call was present or visibility("public")
	// was declared (or a dynamic/unrecognized visibility() expression was used,
	// so we conservatively skip visibility checking).
	visPublic visibilityKind = iota
	// visRestricted means a static visibility() spec restricts which packages may
	// load this file.
	visRestricted
)

type visibilitySpec struct {
	kind     visibilityKind
	patterns []string
}

type bzlFileInfo struct {
	valid      bool
	exports    map[string]bool
	globals    map[string]bool // for a prelude only
	sortedExps []string
	signatures map[string]builtins.Signature
	vis        visibilitySpec
	// intraLoads holds resolved absolute paths of intra-repo .bzl/.scl files
	// loaded by this file, sorted deterministically without duplicates.
	intraLoads []string

	repo   *repoState // that intraLoads were resolved in
	inputs fileStates
}

// getBzlInfo loads, parses, and caches exported symbols, visibility, and
// outgoing intra-repo loads for absTarget within repo.
func (c *check) getBzlInfo(repo *repoState, absTarget string) *bzlFileInfo {
	clean := filepath.Clean(absTarget)
	if info, ok := c.bzl[clean]; ok {
		return info
	}

	c.mu.Lock()
	info := c.bzlCache[clean]
	generation := c.generation
	c.mu.Unlock()
	if info != nil && info.repo == repo && c.upToDate(info.inputs) {
		c.bzl[clean] = info
		return info
	}

	inputs := c.record(func() { info = c.inspectBzlFile(repo, clean) })
	info.repo, info.inputs = repo, inputs
	c.bzl[clean] = info
	settled := c.settled(inputs)

	c.mu.Lock()
	// The caller may already hold an obsolete repository snapshot even
	// when no invalidation occurred during this particular file read.
	if settled && generation == c.generation && c.repoCache[repo.root] == repo {
		c.bzlCache[clean] = info
	}
	c.mu.Unlock()
	return info
}

func (c *check) inspectBzlFile(repo *repoState, absTarget string) *bzlFileInfo {
	src, err := c.readFile(absTarget)
	if err != nil {
		return &bzlFileInfo{valid: false}
	}
	file, err := parseBazelStarlark(absTarget, source.WithoutBOM(src))
	if err != nil || file == nil {
		return &bzlFileInfo{valid: false}
	}

	exports := extractExports(file)
	vis := extractVisibility(file)

	var edges []string
	edgeSeen := make(map[string]bool)
	for _, stmt := range file.Stmts {
		loadStmt, ok := stmt.(*syntax.LoadStmt)
		if !ok {
			continue
		}
		modStr, ok := loadStmt.Module.Value.(string)
		if !ok {
			continue
		}
		res := c.resolveIntraRepoLoad(repo, absTarget, modStr)
		if res.kind != loadIntraOK {
			continue
		}
		if !isStarlarkModuleFile(res.targetFile) {
			continue
		}
		t := filepath.Clean(res.targetFile)
		if !edgeSeen[t] {
			edgeSeen[t] = true
			edges = append(edges, t)
		}
	}
	slices.Sort(edges)

	var globals map[string]bool
	if absTarget == filepath.Join(repo.root, filepath.FromSlash(preludeFile)) {
		globals = globalNames(file)
	}

	return &bzlFileInfo{
		valid:      true,
		exports:    exports,
		globals:    globals,
		sortedExps: slices.Sorted(maps.Keys(exports)),
		vis:        vis,
		signatures: checker.FunctionSignatures(file),
		intraLoads: edges,
	}
}

// extractExports returns the set of public symbols exported by a Bazel .bzl or
// .scl file.
//
// Verified against Bazel 9.4.0:
//   - Top-level `def foo(...)` exports `foo` (unless starting with `_`).
//   - Top-level assignments (`x = ...`, `a, b = ...`) export each assigned
//     identifier (unless starting with `_`).
//   - `load()` statements do NOT re-export symbols — neither `load(":a.bzl", "x")`
//     nor `load(":a.bzl", x = "x")` nor `load(":a.bzl", y = "x")` exports the
//     loaded symbol. Re-exporting requires an explicit top-level assignment such
//     as `load(":a.bzl", _x = "x"); x = _x`.
func extractExports(file *syntax.File) map[string]bool {
	exports := make(map[string]bool)
	for _, stmt := range file.Stmts {
		switch s := stmt.(type) {
		case *syntax.DefStmt:
			if s.Name != nil && isPublicSymbol(s.Name.Name) {
				exports[s.Name.Name] = true
			}
		case *syntax.AssignStmt:
			if s.Op == syntax.EQ {
				eachAssignedIdent(s.LHS, func(name string) {
					if isPublicSymbol(name) {
						exports[name] = true
					}
				})
			}
		}
	}
	return exports
}

// eachAssignedIdent calls visit for each name that an assignment to expr binds.
func eachAssignedIdent(expr syntax.Expr, visit func(name string)) {
	switch e := expr.(type) {
	case *syntax.Ident:
		visit(e.Name)
	case *syntax.TupleExpr:
		for _, elem := range e.List {
			eachAssignedIdent(elem, visit)
		}
	case *syntax.ListExpr:
		for _, elem := range e.List {
			eachAssignedIdent(elem, visit)
		}
	case *syntax.ParenExpr:
		eachAssignedIdent(e.X, visit)
	}
}

func isPublicSymbol(name string) bool {
	return name != "" && !strings.HasPrefix(name, "_")
}

// extractVisibility extracts a static top-level visibility(...) specification
// from a .bzl/.scl file. Dynamic, non-literal, multiple, or unrecognized
// visibility() calls return visPublic so checking is skipped without false
// positives.
func extractVisibility(file *syntax.File) visibilitySpec {
	var found *syntax.CallExpr
	for _, stmt := range file.Stmts {
		es, ok := stmt.(*syntax.ExprStmt)
		if !ok {
			continue
		}
		call, ok := es.X.(*syntax.CallExpr)
		if !ok {
			continue
		}
		fn, ok := call.Fn.(*syntax.Ident)
		if !ok || fn.Name != "visibility" {
			continue
		}
		if found != nil {
			// Multiple visibility() calls are invalid in Bazel; skip conservatively.
			return visibilitySpec{kind: visPublic}
		}
		found = call
	}
	if found == nil {
		return visibilitySpec{kind: visPublic}
	}
	if len(found.Args) != 1 {
		return visibilitySpec{kind: visPublic}
	}

	var patterns []string
	switch arg := found.Args[0].(type) {
	case *syntax.Literal:
		s, ok := arg.Value.(string)
		if !ok {
			return visibilitySpec{kind: visPublic}
		}
		patterns = []string{s}
	case *syntax.ListExpr:
		patterns = make([]string, 0, len(arg.List))
		for _, elem := range arg.List {
			lit, ok := elem.(*syntax.Literal)
			if !ok {
				return visibilitySpec{kind: visPublic}
			}
			s, ok := lit.Value.(string)
			if !ok {
				return visibilitySpec{kind: visPublic}
			}
			patterns = append(patterns, s)
		}
	default:
		return visibilitySpec{kind: visPublic}
	}

	// Validate every pattern is statically understood before restricting.
	for _, pat := range patterns {
		if pat == "public" {
			return visibilitySpec{kind: visPublic}
		}
		if pat == "private" {
			continue
		}
		if !isRecognizedVisibilityPattern(pat) {
			return visibilitySpec{kind: visPublic}
		}
	}
	return visibilitySpec{kind: visRestricted, patterns: patterns}
}

func isRecognizedVisibilityPattern(pat string) bool {
	if strings.HasPrefix(pat, "//") {
		return true
	}
	if strings.HasPrefix(pat, "@") {
		rest := strings.TrimPrefix(pat, "@")
		rest = strings.TrimPrefix(rest, "@")
		return strings.Contains(rest, "//")
	}
	return false
}

// allows reports whether callerPkg (slash-separated package path relative to
// repo root, "" for root package) is permitted to load a file belonging to
// targetPkg under this visibility spec.
//
// Verified against Bazel 9.4.0:
//   - Same package (callerPkg == targetPkg) is ALWAYS allowed, even under
//     visibility("private"), visibility([]), or visibility(["//other"]).
//   - "private" does NOT allow subpackages (pkg/sub cannot load //pkg:lib.bzl).
//   - "//other" matches exact package "other" only (NOT "other/sub").
//   - "//other/..." matches "other" and all subpackages "other/...".
//   - "//" matches root package "" only.
//   - "//..." matches all packages in the repository.
//   - "@//..." and "@<self>//..." match packages in the current repository.
func (v visibilitySpec) allows(callerPkg, targetPkg string, mod *moduleInfo) bool {
	if v.kind == visPublic {
		return true
	}
	if callerPkg == targetPkg {
		return true
	}
	for _, pat := range v.patterns {
		if pat == "public" {
			return true
		}
		if pat == "private" {
			continue
		}
		norm, ok := normalizeIntraRepoVisPattern(pat, mod)
		if !ok {
			continue
		}
		if matchPackagePattern(norm, callerPkg) {
			return true
		}
	}
	return false
}

func normalizeIntraRepoVisPattern(pat string, mod *moduleInfo) (string, bool) {
	if rest, ok := strings.CutPrefix(pat, "//"); ok {
		return rest, true
	}
	if after, ok := strings.CutPrefix(pat, "@"); ok {
		after = strings.TrimPrefix(after, "@")
		repo, rest, ok := strings.Cut(after, "//")
		if !ok {
			return "", false
		}
		if repo == "" || mod.isSelfRepo(repo) {
			return rest, true
		}
		return "", false
	}
	return "", false
}

func matchPackagePattern(spec, callerPkg string) bool {
	if spec == "..." {
		return true
	}
	if prefix, ok := strings.CutSuffix(spec, "/..."); ok {
		if prefix == "" {
			return true
		}
		return callerPkg == prefix || strings.HasPrefix(callerPkg, prefix+"/")
	}
	return callerPkg == spec
}

func isStarlarkModuleFile(path string) bool {
	return strings.HasSuffix(path, ".bzl") || strings.HasSuffix(path, ".scl")
}

// formatBazelLabel formats an absolute file path inside repoRoot as a readable
// Bazel label (e.g. "//pkg:file.bzl" or "//:file.bzl").
func (c *check) formatBazelLabel(repoRoot, absFile string) string {
	pkgDir := c.findEnclosingPackageDir(repoRoot, absFile)
	pkgRel, ok := relSlash(repoRoot, pkgDir)
	if !ok {
		return absFile
	}
	fileRel, err := filepath.Rel(pkgDir, absFile)
	if err != nil {
		return absFile
	}
	return "//" + pkgRel + ":" + filepath.ToSlash(fileRel)
}
