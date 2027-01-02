package tester

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/resolver"
	"github.com/albertocavalcante/sky/internal/starlark/source"

	"go.starlark.net/starlark"
)

// LoadOptions says where load labels point. What marks a repository root and
// how a repository names itself depend on the host, so the caller supplies both.
type LoadOptions struct {
	// Markers are the names of files that mark a repository root.
	Markers []string

	// PackageFiles are the names of files that mark a package, where a label such
	// as ":lib.bzl" starts. Without them, that is the directory of the loading file.
	PackageFiles []string

	// Repos maps a repository name, as written after "@", to its directory.
	// Nothing is ever downloaded.
	Repos map[string]string

	// RepoName returns the name a repository gives itself, or "". Optional.
	RepoName func(root string) string
}

// loadPaths finds the files that load statements name. The runner and the
// watcher share it, so that they always agree. It remembers the roots it has
// found, so it must not outlive one run.
//
// The directories of a run are the repository of the test file, the mapped
// repositories and the repository of the importing file. A load may read only
// from them, after resolving symlinks. Only a relative load from a file outside
// every repository is not restricted, because it has no root to compare with.
type loadPaths struct {
	opts  LoadOptions
	main  string            // repository of the test file, or ""
	repos map[string]string // absolute directory of each mapped repository
	roots map[string]string // repository root by directory of the importer
	names map[string]string // own name by repository root
	real  map[string]string // resolved repository directories

	known map[string]os.FileInfo // real directories of the run
	canon map[string]string      // result of canonicalDir
}

func newLoadPaths(opts LoadOptions, testFile string) *loadPaths {
	p := &loadPaths{
		opts:  opts,
		repos: make(map[string]string, len(opts.Repos)),
		roots: make(map[string]string),
		names: make(map[string]string),
		real:  make(map[string]string),
		known: make(map[string]os.FileInfo),
		canon: make(map[string]string),
	}
	for _, name := range slices.Sorted(maps.Keys(opts.Repos)) {
		if abs, err := filepath.Abs(opts.Repos[name]); err == nil {
			p.repos[name] = abs
			p.know(abs)
		}
	}
	if abs, err := filepath.Abs(testFile); err == nil {
		p.main = p.root(abs)
		p.know(p.main)
	}
	return p
}

// root returns the repository that holds file: the nearest directory above it
// that is mapped or has a marker, or "".
func (p *loadPaths) root(file string) string {
	dir := filepath.Dir(file)
	if root, ok := p.roots[dir]; ok {
		return root
	}
	root := resolver.RepositoryRoot(file, p.opts.Markers, func(dir string) bool {
		dir = p.canonicalDir(dir)
		for _, repo := range p.repos {
			if dir == p.realDir(repo) {
				return true
			}
		}
		return false
	})
	p.roots[dir] = root
	return root
}

// realDir returns dir with symlinks resolved, or dir if that fails.
func (p *loadPaths) realDir(dir string) string {
	real, ok := p.real[dir]
	if !ok {
		var err error
		if real, err = filepath.EvalSymlinks(dir); err != nil {
			real = dir
		}
		p.real[dir] = real
	}
	return real
}

// know adds a directory of the run.
func (p *loadPaths) know(dir string) {
	if dir == "" {
		return
	}
	real := p.realDir(dir)
	if _, ok := p.known[real]; ok {
		return
	}
	info, err := os.Stat(real)
	if err != nil {
		return
	}
	for name, other := range p.known {
		if os.SameFile(info, other) {
			p.real[dir] = name // one spelling for each directory
			return
		}
	}
	p.known[real] = info
	clear(p.canon)
}

// canonicalDir returns the directory dir with the spelling of the known
// directory that holds it. A file system that ignores case or Unicode
// normalization accepts others, and paths are compared as text everywhere else.
func (p *loadPaths) canonicalDir(dir string) string {
	if canon, ok := p.canon[dir]; ok {
		return canon
	}
	canon := dir
	if _, ok := p.known[dir]; !ok {
		if parent := filepath.Dir(dir); parent != dir {
			canon = filepath.Join(p.canonicalDir(parent), filepath.Base(dir))
		}
		if info, err := os.Stat(dir); err == nil {
			for name, other := range p.known {
				if os.SameFile(info, other) {
					canon = name
				}
			}
		}
	}
	p.canon[dir] = canon
	return canon
}

// underTest reports whether the file at the real path counts in coverage. The
// innermost directory of the run that holds it decides: the repository of the
// test counts, and a mapped one only if selected has one of its names.
func (p *loadPaths) underTest(path string, selected []string) bool {
	main := ""
	if p.main != "" {
		main = p.realDir(p.main)
	}
	inner, counts := "", true
	if main != "" && isWithin(main, path) {
		inner = main
	}
	for name, dir := range p.repos {
		dir = p.realDir(dir)
		if len(dir) < len(inner) || !isWithin(dir, path) {
			continue
		}
		if len(dir) > len(inner) {
			inner, counts = dir, false
		}
		counts = counts || slices.Contains(selected, name)
	}
	return counts
}

// locate returns the path that module names in a load from importer, which must
// be absolute. The file need not exist and may be out of bounds: see confine.
func (p *loadPaths) locate(importer, module string) (string, error) {
	if !resolver.IsLabel(module) {
		if module == "" || filepath.IsAbs(module) {
			return "", fmt.Errorf("unsupported load path %q", module)
		}
		return filepath.Join(filepath.Dir(importer), module), nil
	}
	label, err := resolver.ParseLabel(module)
	if err != nil {
		return "", err
	}
	file := filepath.FromSlash(label.File)
	if label.Relative {
		root := p.root(importer)
		if root == "" {
			return filepath.Join(filepath.Dir(importer), file), nil
		}
		return filepath.Join(resolver.PackageDir(root, importer, p.opts.PackageFiles, nil), file), nil
	}
	root, err := p.repository(label, importer)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, filepath.FromSlash(label.Package), file), nil
}

// repository returns the root directory that a label starts from.
func (p *loadPaths) repository(label resolver.Label, importer string) (string, error) {
	root := p.root(importer)
	switch {
	case label.Main:
		root = p.main
	case label.Repo != "":
		if dir, ok := p.repos[label.Repo]; ok {
			return dir, nil
		}
		if root != "" && !label.Canonical && p.ownName(root) == label.Repo {
			return root, nil
		}
		return "", fmt.Errorf("repository %q has no local directory; map it with -repo %s=DIR or test.repos", label.Repo, label.Repo)
	}
	if root == "" {
		return "", fmt.Errorf(
			"no repository root above %s (looked for %s)",
			filepath.Dir(importer),
			strings.Join(p.opts.Markers, ", "),
		)
	}
	return root, nil
}

func (p *loadPaths) ownName(root string) string {
	name, ok := p.names[root]
	if !ok && p.opts.RepoName != nil {
		name = p.opts.RepoName(root)
		p.names[root] = name
	}
	return name
}

// confine resolves the symlinks of target, the result of locate for module. It
// returns the real path with the repository directory that holds it, which is
// "" for an unrestricted load.
func (p *loadPaths) confine(importer, module, target string) (real, within string, err error) {
	real, err = filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// The original error names only the first path element that is missing.
			err = fmt.Errorf("%s: %w", target, fs.ErrNotExist)
		}
		return "", "", err
	}
	p.know(p.root(importer))
	real = filepath.Join(p.canonicalDir(filepath.Dir(real)), filepath.Base(real))
	bounds := p.bounds(importer, module)
	if bounds == nil {
		return real, "", nil
	}
	for _, dir := range bounds {
		dir = p.realDir(dir)
		if isWithin(dir, real) {
			return real, dir, nil
		}
	}
	return "", "", fmt.Errorf("%s is outside %s; to allow it, map its repository with -repo NAME=DIR or test.repos", real, strings.Join(bounds, ", "))
}

// bounds returns the directories that a load may read, or nil for no limit.
func (p *loadPaths) bounds(importer, module string) []string {
	home := p.root(importer)
	if home == "" && !strings.HasPrefix(module, "//") && !strings.HasPrefix(module, "@") {
		return nil
	}
	dirs := []string{}
	for _, dir := range p.repos {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)
	for _, dir := range []string{p.main, home} {
		if dir != "" && !slices.Contains(dirs, dir) {
			dirs = slices.Insert(dirs, 0, dir)
		}
	}
	return dirs
}

// mayBecome reports whether a load that fails now could work after a change to
// the file at target alone, because the path itself is within bounds.
func (p *loadPaths) mayBecome(importer, module, target string) bool {
	bounds := p.bounds(importer, module)
	return bounds == nil || slices.ContainsFunc(bounds, func(dir string) bool {
		return isWithin(dir, target) || isWithin(p.realDir(dir), target)
	})
}

func isWithin(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// readModule reads the regular file at the real path returned by confine. It
// opens the file through its repository directory, so that a link swapped in
// after the check cannot lead outside.
func readModule(real, within string) ([]byte, os.FileInfo, error) {
	stat, read := os.Stat, os.ReadFile
	name := real
	if within != "" {
		root, err := os.OpenRoot(within)
		if err != nil {
			return nil, nil, err
		}
		defer func() { _ = root.Close() }()
		stat, read = root.Stat, root.ReadFile
		if name, err = filepath.Rel(within, real); err != nil {
			return nil, nil, err
		}
	}
	info, err := stat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a regular file", real)
	}
	src, err := read(name)
	if err != nil {
		return nil, nil, err
	}
	return source.WithoutBOM(src), info, nil
}

// loadedModule is a file that a load statement has started to run.
type loadedModule struct {
	path    string
	info    os.FileInfo
	done    bool
	globals starlark.StringDict
	err     error
}

// moduleCache holds one module per file. A file system can accept several
// spellings of one name, for example in a different case, so a new path is also
// compared with the files already loaded.
type moduleCache struct {
	byPath map[string]*loadedModule
	bySize map[int64][]*loadedModule
}

func newModuleCache() *moduleCache {
	return &moduleCache{
		byPath: make(map[string]*loadedModule),
		bySize: make(map[int64][]*loadedModule),
	}
}

// find returns the module of a real path, or adds one. found is false when the
// caller has to run it.
func (c *moduleCache) find(path string, info os.FileInfo) (m *loadedModule, found bool) {
	for _, m := range c.bySize[info.Size()] {
		if sameFile(m, path, info) {
			c.byPath[path] = m
			return m, true
		}
	}
	m = &loadedModule{path: path, info: info}
	c.byPath[path] = m
	c.bySize[info.Size()] = append(c.bySize[info.Size()], m)
	return m, false
}

// sameFile reports whether path is another spelling of m.path. Hard links are
// different files, because their loads resolve from different places.
func sameFile(m *loadedModule, path string, info os.FileInfo) bool {
	if !os.SameFile(m.info, info) {
		return false
	}
	dirA, baseA := filepath.Split(m.path)
	dirB, baseB := filepath.Split(path)
	infoA, errA := os.Stat(dirA)
	infoB, errB := os.Stat(dirB)
	if errA != nil || errB != nil || !os.SameFile(infoA, infoB) {
		return false
	}
	if baseA == baseB {
		return true
	}
	// Two names that are both listed are two links to one file.
	entries, err := os.ReadDir(dirA)
	if err != nil {
		return false
	}
	listed := func(name string) bool {
		return slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == name })
	}
	return !listed(baseA) || !listed(baseB)
}

// NewModuleLoader builds a per-run, confined module loader. execute must use
// the provided checked bytes; the importing path comes from the active frame.
// Calls belong to a single execution goroutine.
func NewModuleLoader(opts LoadOptions, testFile string, execute func(*starlark.Thread, string, []byte) (starlark.StringDict, error)) func(*starlark.Thread, string) (starlark.StringDict, error) {
	return newModuleLoader(newLoadPaths(opts, testFile), func(thread *starlark.Thread) string {
		return thread.CallFrame(0).Pos.Filename()
	}, execute)
}

func newModuleLoader(paths *loadPaths, importerOf func(*starlark.Thread) string, execute func(*starlark.Thread, string, []byte) (starlark.StringDict, error)) func(*starlark.Thread, string) (starlark.StringDict, error) {
	cache := newModuleCache()
	var running []string // files being loaded, outermost first
	return func(parent *starlark.Thread, module string) (starlark.StringDict, error) {
		if parent.CallStackDepth() == 0 {
			return nil, fmt.Errorf("load %q has no importing file", module)
		}
		importer, err := filepath.Abs(importerOf(parent))
		if err != nil {
			return nil, err
		}
		target, err := paths.locate(importer, module)
		if err != nil {
			return nil, err
		}
		real, within, err := paths.confine(importer, module, target)
		if err != nil {
			return nil, err
		}
		m := cache.byPath[real]
		if m == nil {
			src, info, err := readModule(real, within)
			if err != nil {
				return nil, err
			}
			var found bool
			if m, found = cache.find(real, info); !found {
				running = append(running, real)
				// Reuse the importing thread so its timeout and output also apply to
				// nested module initialization. Execution remains synchronous.
				m.globals, m.err = execute(parent, real, src)
				running = running[:len(running)-1]
				m.done = true
			}
		}
		if !m.done {
			start := slices.Index(running, m.path)
			cycle := append(slices.Clone(running[start:]), m.path)
			return nil, fmt.Errorf("load cycle: %s", strings.Join(cycle, " -> "))
		}
		return m.globals, m.err
	}
}
