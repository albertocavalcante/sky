package index

import (
	"cmp"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/project"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/resolver"
)

// LoadGraph represents the load dependency graph.
// It tracks which files load which modules and enables
// both forward (file -> modules it loads) and reverse
// (module -> files that load it) lookups.
type LoadGraph struct {
	// Forward maps a file path to the modules it loads.
	Forward map[string][]string

	// Reverse maps a module to the files that load it.
	Reverse map[string][]string

	// reverseByPath indexes internal loads by normalized file path so any
	// accepted spelling of a module finds them.
	reverseByPath map[string][]string

	// loads maps a loading file to the resolved module label and the first
	// direct load statement naming it. Forward only keeps resolved labels, so
	// this preserves where each direct load was written.
	loads map[string]map[string]Load
}

// BuildLoadGraph builds the load graph from indexed files.
// It scans all files in the index and extracts load relationships.
func (idx *Index) BuildLoadGraph() *LoadGraph {
	// Snapshot the sorted files before looking for markers on disk. Rebuilding
	// the graph picks up marker changes even when the source text is unchanged.
	files := idx.Files()
	markers := project.NewMarkers()
	indexed := func(name string) bool {
		_, ok := slices.BinarySearchFunc(files, name, func(f *File, key string) int {
			return cmp.Compare(f.Path, key)
		})
		return ok
	}

	g := &LoadGraph{
		Forward: make(map[string][]string),
		Reverse: make(map[string][]string),

		reverseByPath: make(map[string][]string),
		loads:         make(map[string]map[string]Load),
	}

	// Visit files in path order so the per-module loader lists in Reverse are
	// deterministic.
	for _, f := range files {
		var modules []string
		var pkg string
		if slices.ContainsFunc(f.Loads, func(l Load) bool { return strings.HasPrefix(l.Module, ":") }) {
			pkg = idx.packageDir(f.Path, markers, indexed)
		}
		for _, load := range f.Loads {
			// Resolve relative loads here so that they are not confused with
			// root files; every graph lookup sees only the resolved form.
			module := resolveLoad(f.Path, load.Module, pkg)
			modules = append(modules, module)
			if g.loads[f.Path] == nil {
				g.loads[f.Path] = make(map[string]Load)
			}
			if _, seen := g.loads[f.Path][module]; !seen {
				g.loads[f.Path][module] = load
			}
			key := canonicalLabel(module)
			g.Reverse[key] = append(g.Reverse[key], f.Path)
			if p := moduleToPath(key); p != "" {
				g.reverseByPath[p] = append(g.reverseByPath[p], f.Path)
			}
		}
		if len(modules) > 0 {
			g.Forward[f.Path] = modules
		}
	}

	return g
}

// LoadedBy returns the file paths that load the given module.
// The module can be specified in label format (e.g., "//lib:utils.bzl").
func (g *LoadGraph) LoadedBy(module string) []string {
	if g == nil {
		return nil
	}
	module = normalizeLookup(module)
	key := canonicalLabel(module)

	// A module can be spelled several ways ("//pkg:sub/base.bzl" and
	// "//pkg/sub:base.bzl" name the same file), and loaders may have used any
	// of them, so merge the exact-label and normalized-path indexes.
	var result []string
	seen := make(map[string]bool)
	add := func(files []string) {
		for _, f := range files {
			if !seen[f] {
				seen[f] = true
				result = append(result, f)
			}
		}
	}
	add(g.Reverse[module])
	add(g.Reverse[key])
	if g.reverseByPath != nil {
		if p := moduleToPath(key); p != "" {
			add(g.reverseByPath[p])
		}
	}
	return result
}

// directLoad returns the first load statement in file that loads the resolved
// module label (as listed in Forward), or the zero Load if there is none.
func (g *LoadGraph) directLoad(file, module string) Load {
	return g.loads[normalizeLookup(file)][module]
}

// A nested repository bounds package lookup. Index keys and the returned
// package path are still relative to the outer workspace.
func (idx *Index) packageDir(file string, markers *project.Markers, indexed func(string) bool) string {
	host, err := idx.classifier.Classify(file)
	if err != nil {
		// Match the plain Starlark fallback in Read.
		host.Dialect = ""
	}
	absFile := idx.absolutePath(file)
	var prefix string
	if host.FileKind == filekind.KindBzl && filepath.IsLocal(filepath.FromSlash(file)) {
		owner := markers.Owner(absFile)
		// Keep the filename fallback for absent or conflicting markers.
		if owner.Dialect != "" {
			host.Dialect = owner.Dialect
		}
		// A marker above the workspace can decide the dialect, but it
		// must not extend the search beyond the indexed tree.
		if rel, err := filepath.Rel(idx.root, owner.Dir); err == nil && filepath.IsLocal(rel) {
			prefix = filepath.ToSlash(rel)
		}
	}
	root := filepath.Join(idx.root, prefix)
	abs := resolver.PackageDir(root, absFile, repository.PackageFiles(host.Dialect), func(name string) bool {
		return indexed(path.Join(prefix, name))
	})
	rel, err := filepath.Rel(idx.root, abs)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// resolveLoad resolves the module of a load statement in file. A ":x" label is
// relative to the enclosing package. A module with no "//", ":" or "@" is a
// path relative to the loading file's directory, as the skytest loader reads
// it. Bazel rejects that form, so .bzl files get the same rule. A path that
// leaves the workspace stays a "../" path, which matches no indexed file.
// Other modules are returned unchanged.
func resolveLoad(file, module, pkg string) string {
	switch {
	case strings.HasPrefix(module, ":"):
		return "//" + pkg + module
	case module == "" || path.IsAbs(module) || strings.HasPrefix(module, "@") || strings.Contains(module, ":"):
		return module
	}
	joined := path.Join(path.Dir(file), module)
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return joined
	}
	dir, base := path.Split(joined)
	return "//" + strings.TrimSuffix(dir, "/") + ":" + base
}

// canonicalLabel normalizes a module reference to the "//pkg:name" form.
// File paths ("lib/utils.bzl") and slash labels ("//lib/utils.bzl") map to
// "//lib:utils.bzl". External labels and labels already containing a colon
// are returned unchanged (apart from a missing "//" prefix on pkg:name).
func canonicalLabel(module string) string {
	module = stripMainRepository(module)
	if strings.HasPrefix(module, "@") {
		return module
	}
	m := strings.TrimPrefix(module, "//")
	m = strings.TrimPrefix(m, "./")
	if strings.Contains(m, ":") {
		return "//" + m
	}
	dir, base := path.Split(m)
	return "//" + strings.TrimSuffix(dir, "/") + ":" + base
}

// LoadEdge describes the first encountered load statement introducing a module.
type LoadEdge struct {
	// Module is the resolved label. Load.Module is the text of the statement.
	Module string
	Load   Load
}

// AllLoadEdges returns transitive loads and their introducing statements in
// depth-first order. Each module is reported once, so cycles end.
func (g *LoadGraph) AllLoadEdges(file string) []LoadEdge {
	if g == nil {
		return nil
	}
	visited := make(map[string]bool)
	var result []LoadEdge
	var visit func(string)
	visit = func(file string) {
		for _, module := range g.Forward[file] {
			key := moduleToPath(module)
			if key == "" {
				key = module
			}
			if visited[key] {
				continue
			}
			visited[key] = true
			result = append(result, LoadEdge{Module: module, Load: g.directLoad(file, module)})
			visit(moduleToPath(module))
		}
	}
	visit(normalizeLookup(file))
	return result
}

// stripMainRepository removes the explicit main-repository marker while
// leaving named external repositories untouched.
func stripMainRepository(module string) string {
	if strings.HasPrefix(module, "@@//") {
		return module[2:]
	}
	if strings.HasPrefix(module, "@//") {
		return module[1:]
	}
	return module
}

// moduleToPath converts a module label to a file path.
// Examples:
//   - "//lib:utils.bzl" -> "lib/utils.bzl"
//   - "//pkg/sub:file.star" -> "pkg/sub/file.star"
//   - "//:utils.bzl" -> "utils.bzl"
//   - "@repo//lib:utils.bzl" -> "" (external repos not supported)
func moduleToPath(module string) string {
	module = stripMainRepository(module)
	// Skip external repository references
	if len(module) > 0 && module[0] == '@' {
		return ""
	}

	module = strings.TrimPrefix(module, "./")

	// Remove leading //
	if len(module) >= 2 && module[:2] == "//" {
		module = module[2:]
	}

	// Replace : with / (handling root package case where path before : is empty)
	for i := 0; i < len(module); i++ {
		if module[i] == ':' {
			if i == 0 {
				// Root package case: //:file.bzl -> file.bzl
				return module[1:]
			}
			return module[:i] + "/" + module[i+1:]
		}
	}

	return module
}

// DetectCycles detects cycles in the load graph.
// Returns a list of cycle paths, empty if no cycles are found.
// Each cycle is represented as a slice of file/module paths forming the cycle.
//
// Planned: the cycle detection of docs/SKYQUERY_SPEC.md, phase 2 (#540).
func (g *LoadGraph) DetectCycles() [][]string {
	if g == nil {
		return nil
	}

	var cycles [][]string
	visited := make(map[string]int) // 0: unvisited, 1: in-progress, 2: done
	var path []string

	var dfs func(file string)
	dfs = func(file string) {
		if visited[file] == 2 {
			return
		}
		if visited[file] == 1 {
			// Found a cycle - extract it from the path
			cycleStart := -1
			for i, p := range path {
				if p == file {
					cycleStart = i
					break
				}
			}
			if cycleStart >= 0 {
				cycle := make([]string, len(path)-cycleStart+1)
				copy(cycle, path[cycleStart:])
				cycle[len(cycle)-1] = file // Close the cycle
				cycles = append(cycles, cycle)
			}
			return
		}

		visited[file] = 1
		path = append(path, file)

		for _, module := range g.Forward[file] {
			// Convert module to file path for recursive check
			filePath := moduleToPath(module)
			if filePath != "" {
				dfs(filePath)
			}
		}

		path = path[:len(path)-1]
		visited[file] = 2
	}

	// Start DFS from all files in the graph, in path order so the reported
	// cycles and their rotation are deterministic.
	for _, file := range slices.Sorted(maps.Keys(g.Forward)) {
		if visited[file] == 0 {
			dfs(file)
		}
	}

	return cycles
}
