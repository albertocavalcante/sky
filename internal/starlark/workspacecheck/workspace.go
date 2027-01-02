package workspacecheck

import (
	"bytes"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/escape"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"github.com/albertocavalcante/sky/internal/workdir"
	"go.starlark.net/syntax"
)

// Bazel repository root marker files, checked in priority order.
var repoRootMarkers = []string{"MODULE.bazel", "WORKSPACE.bazel", "WORKSPACE"}

// Bazel package marker files.
var packageFiles = []string{"BUILD.bazel", "BUILD"}

// Options configures a workspace Checker.
type Options struct {
	// ReadFile reads the contents of path. If nil, defaults to
	// filekind.ReadRegularFile. Callers such as an LSP server can provide an
	// overlay-aware reader for unsaved editor buffers.
	ReadFile func(path string) ([]byte, error)

	// FileExists reports whether path exists although it is not a regular file on
	// disk, such as a new file in an editor. It may be nil.
	FileExists func(path string) bool

	// BuckLoads returns a lookup for the loads in the Buck2 file at the absolute path
	// from, or nil. The lookup returns the absolute path that a load names, which need
	// not exist, or "" if that is not certain. It is the same for all files of a
	// folder. Without BuckLoads, CheckBuckFile finds nothing.
	BuckLoads func(from string) func(module string) string

	// AssumeUnchanged keeps cached results without comparing them with the files on
	// disk, and assumes that the working directory stays the same. It is for a single run over many files.
	AssumeUnchanged bool
}

// Checker performs cross-file and Bzlmod static checks with per-repository and
// per-file caching. A check notices files that changed on disk since they were
// cached. Changes that only ReadFile and FileExists know about need Invalidate or
// Reset. It is safe for concurrent use.
type Checker struct {
	read            func(path string) ([]byte, error)
	isOverlay       func(path string) bool
	buckLoads       func(from string) func(module string) string
	assumeUnchanged bool
	dir             workdir.Dir // if assumeUnchanged

	mu         sync.Mutex
	generation uint64 // changes whenever an in-flight cache fill might be stale
	repoCache  map[string]*repoState
	bzlCache   map[string]*bzlFileInfo
	buckCache  map[string]*buckModule
}

type repoState struct {
	root             string
	ignores          []string
	mod              *moduleInfo
	inDevExcludedDir bool
	inputs           fileStates
}

// New creates a new workspace Checker.
func New(opts Options) *Checker {
	rf := opts.ReadFile
	if rf == nil {
		rf = filekind.ReadRegularFile
	}
	return &Checker{
		read:            rf,
		isOverlay:       opts.FileExists,
		buckLoads:       opts.BuckLoads,
		assumeUnchanged: opts.AssumeUnchanged,
		repoCache:       make(map[string]*repoState),
		bzlCache:        make(map[string]*bzlFileInfo),
		buckCache:       make(map[string]*buckModule),
	}
}

// Reset clears all cached repository, MODULE.bazel, and .bzl metadata.
func (c *Checker) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	clear(c.repoCache)
	clear(c.bzlCache)
	clear(c.buckCache)
}

// Invalidate drops cached metadata for the given file paths. If any path is a
// MODULE.bazel, *.MODULE.bazel, or .bazelignore file, the repository cache is
// also cleared along with load edges derived from repository metadata.
func (c *Checker) Invalidate(paths ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(paths) == 0 {
		return
	}
	c.generation++
	clearRepos := false
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = filepath.Clean(p)
		}
		delete(c.bzlCache, abs)
		delete(c.buckCache, abs)
		base := filepath.Base(abs)
		if base == ".bazelignore" || base == "MODULE.bazel" || strings.HasSuffix(base, "MODULE.bazel") ||
			base == "WORKSPACE" || base == "WORKSPACE.bazel" || base == "BUILD" || base == "BUILD.bazel" {
			clearRepos = true
		}
	}
	if clearRepos {
		clear(c.repoCache)
		// Resolved load edges depend on package boundaries, ignores and aliases.
		clear(c.bzlCache)
	}
}

func (c *Checker) abs(path string) (string, error) {
	if c.assumeUnchanged {
		return c.dir.Abs(path)
	}
	return filepath.Abs(path)
}

// CheckFile runs cross-file and Bzlmod static checks on a single Bazel file.
//
// filename is preserved in diagnostic positions (and may be relative); src is
// the file's content. Files that fail to parse or are not Bazel files that
// support load() statements return no diagnostics.
func (c *Checker) CheckFile(filename string, src []byte) []checker.Diagnostic {
	kind := filekind.FromFilename(filename)
	if !supportsBazelLoads(kind) {
		return nil
	}

	parsed := source.WithoutBOM(src)
	hasBOM := len(parsed) != len(src)

	file, err := parseBazelStarlark(filename, parsed)
	if err != nil || file == nil {
		return nil
	}

	absPath, err := c.abs(filename)
	if err != nil {
		absPath = filepath.Clean(filename)
	}

	return inSourceOrder(c.newCheck().checkParsedFile(absPath, kind, file), hasBOM)
}

// inSourceOrder sorts diags, and moves those on the first line past a byte order mark
// that was removed before parsing.
func inSourceOrder(diags []checker.Diagnostic, hasBOM bool) []checker.Diagnostic {
	if hasBOM {
		for i := range diags {
			if diags[i].Pos.Line == 1 && diags[i].Pos.Col > 0 {
				diags[i].Pos.Col++
			}
			if diags[i].End.Line == 1 && diags[i].End.Col > 0 {
				diags[i].End.Col++
			}
		}
	}

	slices.SortFunc(diags, func(a, b checker.Diagnostic) int {
		if a.Pos.Line != b.Pos.Line {
			return int(a.Pos.Line) - int(b.Pos.Line)
		}
		if a.Pos.Col != b.Pos.Col {
			return int(a.Pos.Col) - int(b.Pos.Col)
		}
		if a.Code != b.Code {
			return strings.Compare(a.Code, b.Code)
		}
		return strings.Compare(a.Message, b.Message)
	})
	return diags
}

// Merge appends the diagnostics of this package to those that package checker found
// in the same file. Both report a private load, so it leaves out the checker's
// resolve error for one.
func Merge(single, ws []checker.Diagnostic) []checker.Diagnostic {
	if len(ws) == 0 {
		return single
	}
	type pos struct{ line, col int32 }
	privateLoads := make(map[pos]bool)
	for _, d := range ws {
		if d.Code == CodeLoadPrivateSymbol {
			privateLoads[pos{d.Pos.Line, d.Pos.Col}] = true
		}
	}
	merged := make([]checker.Diagnostic, 0, len(single)+len(ws))
	for _, d := range single {
		if d.Kind == checker.PrivateLoad && privateLoads[pos{d.Pos.Line, d.Pos.Col}] {
			continue
		}
		merged = append(merged, d)
	}
	return append(merged, ws...)
}

// supportsBazelLoads reports whether a file kind is a Bazel file that supports
// load() statements. MODULE.bazel, REPO.bazel, and VENDOR.bazel disallow load()
// in Bazel and are skipped here.
func supportsBazelLoads(kind filekind.Kind) bool {
	switch kind {
	case filekind.KindBUILD, filekind.KindBzl, filekind.KindScl, filekind.KindWORKSPACE, filekind.KindBzlmod:
		return true
	default:
		return false
	}
}

// isOverlayBuildFile reports whether a KindBUILD file is an external-repository
// overlay build file (e.g. zlib.BUILD, BUILD.zlib.bazel) rather than a real
// Bazel package build file (BUILD or BUILD.bazel). Overlay files are evaluated
// inside an external repository, not the host workspace.
func isOverlayBuildFile(path string, kind filekind.Kind) bool {
	if kind != filekind.KindBUILD {
		return false
	}
	base := filepath.Base(path)
	return base != "BUILD" && base != "BUILD.bazel"
}

// parseBazelStarlark parses a Bazel Starlark file, accepting Bazel type
// annotations and set syntax.
func parseBazelStarlark(filename string, src []byte) (*syntax.File, error) {
	opts := &syntax.FileOptions{Set: true}
	af, err := annotation.Parse(opts, filename, src, 0, annotation.Bazel)
	if err == nil {
		return af.File, nil
	}
	// The parser rejects some escapes that Bazel accepts, such as "\303".
	masked, mark := escape.Mask(src, escape.Bazel)
	if bytes.Equal(masked, src) {
		return nil, err
	}
	if af, err = annotation.Parse(opts, filename, masked, 0, annotation.Bazel); err != nil {
		return nil, err
	}
	restoreEscapes(af.File, mark)
	return af.File, nil
}

// restoreEscapes gives strings with a masked escape the value they have in Bazel,
// where "\303\251" is the two bytes of é.
func restoreEscapes(file *syntax.File, mark byte) {
	restore := func(s string) string {
		var out strings.Builder
		for i := 0; i < len(s); i++ {
			if s[i] == mark && i+3 < len(s) {
				if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
					out.WriteByte(byte(n))
					i += 3
					continue
				}
			}
			out.WriteByte(s[i])
		}
		return out.String()
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		if l, ok := n.(*syntax.Literal); ok {
			if s, ok := l.Value.(string); ok && strings.IndexByte(s, mark) >= 0 {
				l.Value = restore(s)
			}
		}
		return true
	})
}

// hasRepoRootMarker reports whether dir contains a Bazel repository root
// marker file (MODULE.bazel, WORKSPACE.bazel, or WORKSPACE).
func (c *check) hasRepoRootMarker(dir string) bool {
	for _, marker := range repoRootMarkers {
		if c.fileExists(filepath.Join(dir, marker)) {
			return true
		}
	}
	return false
}

// findRepoRoot locates the nearest directory at or above absFile that contains
// MODULE.bazel, WORKSPACE.bazel, or WORKSPACE. Returns "" if none is found.
func (c *check) findRepoRoot(absFile string) string {
	if !filepath.IsAbs(absFile) {
		return ""
	}
	for dir := filepath.Dir(absFile); ; dir = filepath.Dir(dir) {
		if c.hasRepoRootMarker(dir) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
	}
}

// isNestedInDevExcludedDir reports whether repoRoot is a nested sub-workspace
// inside an enclosing Bazel workspace under a dev-excluded directory (such as
// e2e/ or examples/).
func (c *check) isNestedInDevExcludedDir(repoRoot string) bool {
	cleanRoot := filepath.Clean(repoRoot)
	if !filepath.IsAbs(cleanRoot) {
		return false
	}
	for dir := filepath.Dir(cleanRoot); ; dir = filepath.Dir(dir) {
		if dir == cleanRoot {
			return false
		}
		if c.hasRepoRootMarker(dir) {
			if rel, ok := relSlash(dir, cleanRoot); ok && rel != "" {
				for part := range strings.SplitSeq(rel, "/") {
					if devExcludedDirs[part] {
						return true
					}
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
	}
}

// getRepoState returns (and caches) repository metadata for repoRoot.
func (c *check) getRepoState(repoRoot string) *repoState {
	c.mu.Lock()
	cached := c.repoCache[repoRoot]
	generation := c.generation
	c.mu.Unlock()
	if cached != nil && c.upToDate(cached.inputs) {
		return cached
	}

	st := &repoState{root: repoRoot}
	st.inputs = c.record(func() {
		st.ignores = c.loadBazelIgnore(repoRoot)
		st.mod = c.loadModuleInfo(repoRoot)
		st.inDevExcludedDir = c.isNestedInDevExcludedDir(repoRoot)
	})
	settled := c.settled(st.inputs)

	c.mu.Lock()
	defer c.mu.Unlock()
	// Overlay callbacks must run outside mu. A superseded read may finish
	// for its original caller, but must never seed a later check.
	if !settled || generation != c.generation {
		return st
	}
	// Another check may have read the same files. Share its result, because
	// cached libraries belong to one repoState.
	if existing := c.repoCache[repoRoot]; existing != nil && existing.inputs.same(st.inputs) {
		return existing
	}
	c.repoCache[repoRoot] = st
	return st
}

// loadBazelIgnore reads and parses <repoRoot>/.bazelignore if present.
func (c *check) loadBazelIgnore(repoRoot string) []string {
	ignorePath := filepath.Join(repoRoot, ".bazelignore")
	if !c.fileExists(ignorePath) {
		return nil
	}
	data, err := c.readFile(ignorePath)
	if err != nil {
		return nil
	}
	var prefixes []string
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// Normalize to clean slash-separated relative prefix without leading/trailing "/".
		p := filepath.ToSlash(filepath.Clean(strings.Trim(trimmed, "/")))
		if p == "" || p == "." || strings.HasPrefix(p, "..") {
			continue
		}
		prefixes = append(prefixes, p)
	}
	return prefixes
}

// isIgnored reports whether a repo-relative slash-separated path falls inside
// any .bazelignore directory prefix.
func (r *repoState) isIgnored(relSlash string) bool {
	if len(r.ignores) == 0 || relSlash == "" || relSlash == "." {
		return false
	}
	relSlash = strings.Trim(relSlash, "/")
	for _, prefix := range r.ignores {
		if relSlash == prefix || strings.HasPrefix(relSlash, prefix+"/") {
			return true
		}
	}
	return false
}

// hasPackageFile reports whether dir contains a BUILD or BUILD.bazel regular file.
func (c *check) hasPackageFile(dir string) bool {
	for _, name := range packageFiles {
		if c.fileExists(filepath.Join(dir, name)) {
			return true
		}
	}
	return false
}

// findEnclosingPackageDir returns the nearest directory at or above absFile,
// bounded by repoRoot, that holds BUILD or BUILD.bazel. If none is found, it
// returns filepath.Dir(absFile).
func (c *check) findEnclosingPackageDir(repoRoot, absFile string) string {
	dir := filepath.Dir(absFile)
	rel, err := filepath.Rel(repoRoot, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return dir
	}
	for current := rel; ; current = filepath.Dir(current) {
		d := filepath.Join(repoRoot, current)
		if c.hasPackageFile(d) {
			return d
		}
		if current == "." {
			break
		}
	}
	return dir
}

// relSlash returns the clean slash-separated path of absPath relative to root,
// or ("", false) if absPath is not at or below root.
func relSlash(root, absPath string) (string, bool) {
	rel, err := filepath.Rel(root, absPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	s := filepath.ToSlash(rel)
	if s == "." {
		return "", true
	}
	return s, true
}
