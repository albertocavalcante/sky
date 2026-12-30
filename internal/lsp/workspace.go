package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/query/index"
	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// WorkspaceIndex holds indexed symbols across the workspace for fast lookup.
// One index covers every open folder. Files are keyed by path, so a file that
// two folders contain is held once.
// The startup scan only lists the files. Each is read and parsed by the first
// query that needs its symbols, so opening one file costs little in a large
// workspace. During startup, searches see files as they arrive. Saved files are
// immediately visible even while discovery is still in progress.
type WorkspaceIndex struct {
	classifier classifier.Classifier
	logger     *log.Logger
	mu         sync.RWMutex

	roots                       []string // in the client's order, without duplicates
	scanStarted                 bool
	generation, clearGeneration uint64
	descendants                 map[string]int // indexed files below each directory, protected by mu
	files                       map[string]indexedFile
	deletions, unindexed        *pathEvent
}

// A snapshot points at the empty tail at dispatch. Events fill that node
// and append a new empty tail. Only earlier snapshots can reach old paths,
// so cancellation and completion need no explicit cleanup. Protected by mu.
type pathEvent struct {
	path string
	next *pathEvent
}

type indexSnapshot struct {
	generation           uint64
	deletions, unindexed *pathEvent
}

func (w *WorkspaceIndex) snapshot() indexSnapshot {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return indexSnapshot{generation: w.generation, deletions: w.deletions, unindexed: w.unindexed}
}

func (w *WorkspaceIndex) changedSince(path string, snap indexSnapshot) bool {
	w.mu.RLock()
	changed := w.clearGeneration > snap.generation || w.files[path].generation > snap.generation
	end, writes := w.deletions, w.unindexed
	w.mu.RUnlock()
	if changed {
		return true
	}
	// Only the tails can change. Stop before reading them so a batch
	// of unrelated events cannot stall writers during this walk.
	for e := snap.unindexed; e != writes; e = e.next {
		if e.path == path {
			return true
		}
	}
	return deletedBetween(snap.deletions, end, path)
}

func deletedBetween(start, end *pathEvent, path string) bool {
	for d := start; d != end; d = d.next {
		if atOrBelow(d.path, path) {
			return true
		}
	}
	return false
}

// A delete-only watcher also reports unrelated files. Track directory
// membership so those events never require a walk of the whole index.
// Both helpers require the write lock.
func (w *WorkspaceIndex) countAncestors(path string, delta int) {
	for dir := filepath.Dir(path); dir != path; dir = filepath.Dir(dir) {
		w.descendants[dir] += delta
		if w.descendants[dir] == 0 {
			delete(w.descendants, dir)
		}
		path = dir
	}
}

func (w *WorkspaceIndex) setFile(path string, file indexedFile) {
	if w.descendants == nil {
		w.descendants = make(map[string]int)
	}
	if _, ok := w.files[path]; !ok {
		w.countAncestors(path, 1)
	}
	w.files[path] = file
}

// remove drops matching files and any indexed descendants. A directory may
// produce a single delete event with no indication of its kind.
func (w *WorkspaceIndex) remove(paths ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	dirs := make(map[string]bool)
	for _, path := range paths {
		if _, isFile := w.files[path]; isFile {
			delete(w.files, path)
			w.countAncestors(path, -1)
		}
		if w.descendants[path] > 0 {
			dirs[path] = true
		}
		w.deletions.path = path
		w.deletions.next = &pathEvent{}
		w.deletions = w.deletions.next
	}
	if len(dirs) > 0 {
		maps.DeleteFunc(w.files, func(path string, _ indexedFile) bool {
			if !hasAncestor(dirs, path) {
				return false
			}
			w.countAncestors(path, -1)
			return true
		})
	}
}

func atOrBelow(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// hasAncestor reports whether the set has path or a directory above it.
func hasAncestor(set map[string]bool, path string) bool {
	if len(set) == 0 {
		return false
	}
	for !set[path] {
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
	return true
}

// Each publication replaces an entire file. The scan and disk events defer
// reads to the first query, keeping filesystem I/O and parsing off the protocol
// read loop.
type indexedFile struct {
	generation uint64
	content    func() indexedContent
}

// indexedContent is what the index knows about one version of a file.
type indexedContent struct {
	symbols []SymbolDef
	info    os.FileInfo // the file this was read from, nil for an editor save
}

// current reports whether a file on disk still has this content. That is never
// known for a save, which says nothing about the file.
func (c indexedContent) current(info os.FileInfo) bool {
	return c.info != nil && os.SameFile(c.info, info) && c.info.Size() == info.Size() && c.info.ModTime().Equal(info.ModTime())
}

// SymbolDef represents a symbol definition in the workspace.
type SymbolDef struct {
	Name     string
	Kind     protocol.SymbolKind
	Location protocol.Location
}

// NewWorkspaceIndex creates a new index of the files below the roots.
func NewWorkspaceIndex(roots ...string) *WorkspaceIndex {
	return &WorkspaceIndex{
		roots: roots, logger: log.Default(), files: make(map[string]indexedFile),
		deletions: &pathEvent{}, unindexed: &pathEvent{},
	}
}

// containing returns the roots that hold path, nearest first.
func (w *WorkspaceIndex) containing(path string) []string {
	var roots []string
	for _, root := range w.roots {
		if atOrBelow(root, path) {
			roots = append(roots, root)
		}
	}
	slices.SortFunc(roots, func(a, b string) int { return len(b) - len(a) })
	return roots
}

// rootsFor is containing, except that a file outside every root uses the first
// one. Without a workspace the result is one empty root.
func (w *WorkspaceIndex) rootsFor(path string) []string {
	if w == nil {
		return []string{""}
	}
	if roots := w.containing(path); len(roots) > 0 {
		return roots
	}
	return w.roots[:1]
}

// lintRoot returns the outermost root that holds path, because the linter looks
// for the nearest repository marker below it. A folder reached through a link
// is not readable from an outer root and keeps its own.
func (w *WorkspaceIndex) lintRoot(path string) string {
	roots := w.rootsFor(path)
	for _, root := range slices.Backward(roots) {
		if withinWorkspace(root, path) {
			return root
		}
	}
	return roots[0]
}

// holds reports whether path can have indexed files at or below it: it is in a
// root, or a directory above one.
func (w *WorkspaceIndex) holds(path string) bool {
	return slices.ContainsFunc(w.roots, func(root string) bool {
		return atOrBelow(root, path) || atOrBelow(path, root)
	})
}

// resolveLoad resolves a load path against the nearest root of the importing
// file. An outer root applies only when it has the file and a nearer one does
// not. See resolveLoadPath.
func (w *WorkspaceIndex) resolveLoad(module, fromPath string, rules loadRules) string {
	var missing string
	for _, root := range w.rootsFor(fromPath) {
		target := resolveLoadPath(module, fromPath, root, rules)
		if target == "" {
			continue
		}
		if _, err := os.Stat(target); err == nil {
			return target
		}
		if missing == "" {
			missing = target
		}
	}
	return missing
}

// Clear removes all indexed data.
func (w *WorkspaceIndex) Clear() {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.generation++
	w.clearGeneration = w.generation
	w.deletions = &pathEvent{}
	w.unindexed = &pathEvent{}
	clear(w.files)
	clear(w.descendants)
}

// fileSymbols retains only compact selections from a parsed source. A failed
// parse replaces any previous declarations with an empty set. A byte-order
// mark takes no column, because editors remove it from the text they show.
func (w *WorkspaceIndex) fileSymbols(path, content string) []SymbolDef {
	content = withoutBOM(content)
	tree, err := parseDefinitionFile(w.classifier, path, content)
	if err != nil {
		return nil
	}
	uri := pathToURI(path)
	lines := newLineIndex(content)
	var defs []SymbolDef
	eachDeclaration(tree, func(name string, kind protocol.SymbolKind, node build.Expr) {
		defs = append(defs, SymbolDef{
			Name: name, Kind: kind,
			Location: protocol.Location{Uri: uri, Range: definitionRange(lines, node)},
		})
	})
	return defs
}

func withoutBOM(content string) string {
	return string(source.WithoutBOM([]byte(content)))
}

// A scan may publish thousands of files. Consume each intervening delete
// once and keep its path only until this scan finishes.
type workspaceScan struct {
	indexSnapshot
	initial bool
	deleted map[string]bool
}

func (w *WorkspaceIndex) startScan() *workspaceScan {
	w.mu.Lock()
	defer w.mu.Unlock()
	scan := &workspaceScan{
		indexSnapshot: indexSnapshot{generation: w.generation, deletions: w.deletions},
		initial:       !w.scanStarted,
		deleted:       make(map[string]bool),
	}
	w.scanStarted = true
	return scan
}

// publish atomically replaces one file. Background discovery can only
// fill gaps. Even a save with no declarations shadows a late scan result.
func (w *WorkspaceIndex) publish(path string, content func() indexedContent, scan *workspaceScan) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if scan != nil {
		if w.clearGeneration > scan.generation {
			return
		}
		for scan.deletions.next != nil {
			scan.deleted[scan.deletions.path] = true
			scan.deletions = scan.deletions.next
		}
		if _, exists := w.files[path]; exists || hasAncestor(scan.deleted, path) {
			return
		}
		// The first scan discovers existing files. It cannot invalidate a
		// request dispatched after the scan began. Later scans can discover
		// a recreated file and must still advance its generation.
		if scan.initial {
			w.setFile(path, indexedFile{generation: scan.generation, content: content})
			return
		}
	}
	w.generation++
	w.setFile(path, indexedFile{generation: w.generation, content: content})
}

// storeRefreshed keeps content that was read from disk after the snapshot,
// unless a save, an event or Clear changed the file in the meantime. It is not
// a new generation: a request must not fail because another one read the disk.
func (w *WorkspaceIndex) storeRefreshed(path string, content indexedContent, snap indexSnapshot) {
	w.mu.Lock()
	defer w.mu.Unlock()
	generation := w.files[path].generation
	if w.clearGeneration > snap.generation || generation > snap.generation || deletedBetween(snap.deletions, w.deletions, path) {
		return
	}
	w.setFile(path, indexedFile{generation: generation, content: func() indexedContent { return content }})
}

// changedPath returns the path to publish for a save or disk write.
// A pending load may also depend on an unindexed file. Remember its
// change only for earlier requests, without reading config on the
// notification thread or adding the file to workspace search.
func (w *WorkspaceIndex) changedPath(uri string) string {
	if !strings.HasPrefix(uri, "file://") {
		return ""
	}
	path := filepath.Clean(uriToPath(uri))
	if !w.visible(path) {
		return ""
	}
	if index.IsStarlarkFile(filepath.Base(path)) {
		return path
	}
	w.mu.Lock()
	w.unindexed.path = path
	w.unindexed.next = &pathEvent{}
	w.unindexed = w.unindexed.next
	w.mu.Unlock()
	return ""
}

// An explicit load can name a project-defined source outside the scan's
// filename set. Check containment before consulting the target's config.
func (w *WorkspaceIndex) loadable(path string) bool {
	if !w.visible(path) {
		return false
	}
	if index.IsStarlarkFile(filepath.Base(path)) {
		return true
	}
	for _, root := range w.containing(path) {
		if withinWorkspace(root, path) {
			return classifier.IsSource(w.classifier, path)
		}
	}
	return false
}

func (w *WorkspaceIndex) visible(path string) bool {
	roots := w.containing(path)
	if len(roots) == 0 {
		return false
	}
	rel, err := filepath.Rel(roots[0], path)
	if err != nil {
		return false
	}
	for _, dir := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		if dir != "." && strings.HasPrefix(dir, ".") {
			return false
		}
	}
	return true
}

func (s *Server) indexSavedDocument(uri, content string) {
	w := s.ensureWorkspace()
	if w == nil {
		return
	}
	if path := w.changedPath(uri); path != "" {
		w.publish(path, sync.OnceValue(func() indexedContent {
			return indexedContent{symbols: w.fileSymbols(path, content)}
		}), nil)
	}
}

// Open beneath the workspace root. A nonblocking open lets us inspect the
// actual descriptor even when a regular file has been replaced by a FIFO.
// The file is not read again when it still has the known content.
func (w *WorkspaceIndex) readSymbols(root *os.Root, path, rel string, known indexedContent) (indexedContent, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return indexedContent{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return indexedContent{}, err
	}
	if known.current(info) {
		return known, nil
	}
	if !info.Mode().IsRegular() {
		return indexedContent{info: info}, nil
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return indexedContent{}, err
	}
	return indexedContent{symbols: w.fileSymbols(path, string(data)), info: info}, nil
}

// A query may arrive midway through a replacement. Retry transient read
// errors, but cache a successful read even when the file declares no names.
// The log has one line for a file that exists and cannot be read.
func (w *WorkspaceIndex) diskSymbols(path string) func() indexedContent {
	var mu sync.Mutex
	var content indexedContent
	var logged bool
	return func() indexedContent {
		mu.Lock()
		defer mu.Unlock()
		if content.info == nil {
			var err error
			content, err = w.readDisk(path, indexedContent{})
			if err != nil && !logged && !errors.Is(err, os.ErrNotExist) {
				logged = true
				w.logger.Printf("workspace index error: %s: %v", path, err)
			}
		}
		return content
	}
}

// readDisk returns the content of a file, which is known when it did not change.
// A link in a nested folder may point to a file that only an outer root holds,
// so each root is tried. Every read stays beneath the root it opens.
func (w *WorkspaceIndex) readDisk(path string, known indexedContent) (content indexedContent, err error) {
	err = os.ErrNotExist
	for _, root := range w.containing(path) {
		if content, err = w.readBelow(root, path, known); err == nil {
			break
		}
	}
	return content, err
}

func (w *WorkspaceIndex) readBelow(rootPath, path string, known indexedContent) (indexedContent, error) {
	rel, err := filepath.Rel(rootPath, path)
	if err != nil {
		return indexedContent{}, err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return indexedContent{}, err
	}
	defer func() { _ = root.Close() }()
	return w.readSymbols(root, path, rel, known)
}

type watchedFileChange struct {
	URI  string `json:"uri"`
	Type int    `json:"type"`
}

type watchedFilesParams struct {
	Changes []watchedFileChange `json:"changes"`
}

func (s *Server) handleDidChangeWatchedFiles(ctx context.Context, params json.RawMessage) (any, error) {
	var p watchedFilesParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}
	wsChanged := s.invalidateWatchedWorkspaceCheckChanges(p.Changes)
	refreshed := s.refreshLintConfigChanges(ctx, p.Changes)
	s.applyWatchedFileChanges(p.Changes)
	if wsChanged && !refreshed {
		s.refreshOpenBazelDiagnostics(ctx)
	}
	return nil, nil
}

func (s *Server) handleWatchedFiles(params json.RawMessage) (any, error) {
	var p watchedFilesParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}
	s.invalidateWatchedWorkspaceCheckChanges(p.Changes)
	s.applyWatchedFileChanges(p.Changes)
	return nil, nil
}

func (s *Server) applyWatchedFileChanges(changes []watchedFileChange) {
	const created, changed, deleted = 1, 2, 3 // LSP FileChangeType
	w := s.ensureWorkspace()
	if w == nil {
		return
	}
	// A single editor write can report both creation and modification.
	// Both invalidate the disk view. Collapse adjacent equivalents only,
	// keeping deletes and recreations in their original order.
	for i := range changes {
		if changes[i].Type == created {
			changes[i].Type = changed
		}
	}
	// Remove a run of deletes together: a directory costs a walk of the index.
	var removed []string
	for _, change := range slices.Compact(changes) {
		switch change.Type {
		case changed:
			if path := w.changedPath(change.URI); path != "" {
				w.remove(removed...)
				removed = nil
				w.publish(path, w.diskSymbols(path), nil)
			}
		case deleted:
			if path := filepath.Clean(uriToPath(change.URI)); strings.HasPrefix(change.URI, "file://") && w.holds(path) {
				removed = append(removed, path)
			}
		}
	}
	w.remove(removed...)
}

// eachDeclaration keeps indexing and open-buffer navigation in agreement.
func eachDeclaration(tree *build.File, add func(string, protocol.SymbolKind, build.Expr)) {
	for _, stmt := range tree.Stmt {
		switch v := stmt.(type) {
		case *build.DefStmt:
			add(v.Name, protocol.SymbolKindFunction, v)
		case *build.AssignExpr:
			for _, id := range index.AssignmentIdentifiers(v.LHS) {
				add(id.Name, protocol.SymbolKindVariable, id)
			}
		}
	}
}

// maxUnfilteredSymbols bounds the answer to an empty query, which editors send
// when the symbol picker opens.
const maxUnfilteredSymbols = 1000

// search returns the symbols whose name contains the query, ignoring case, by
// path and then in file order. An empty query returns the first
// maxUnfilteredSymbols symbols. A cancelled search stops early, and the next one
// does not read again what it read.
func (w *WorkspaceIndex) search(ctx context.Context, query string) []SymbolDef {
	w.mu.RLock()
	files := maps.Clone(w.files)
	w.mu.RUnlock()

	unfiltered := query == ""
	query = strings.ToLower(query)
	var results []SymbolDef
	// The files are read in groups, because an empty query seldom needs them all.
	for group := range slices.Chunk(slices.Sorted(maps.Keys(files)), 256) {
		contents := w.readTogether(ctx, files, group)
		if ctx.Err() != nil {
			return results
		}
		for _, content := range contents {
			for _, def := range content.symbols {
				if !strings.Contains(strings.ToLower(def.Name), query) {
					continue
				}
				results = append(results, def)
				if unfiltered && len(results) == maxUnfilteredSymbols {
					return results
				}
			}
		}
	}
	return results
}

// readTogether returns the contents of the files, in the order of the paths. It
// reads those that no query has read yet, up to four at a time, and returns
// early when the context is cancelled.
func (w *WorkspaceIndex) readTogether(ctx context.Context, files map[string]indexedFile, paths []string) []indexedContent {
	contents := make([]indexedContent, len(paths))
	read := func(i int) {
		// No request handler can recover a panic of another goroutine.
		defer func() {
			if value := recover(); value != nil {
				w.logger.Printf("workspace index error: %s: panic: %v", paths[i], value)
			}
		}()
		contents[i] = files[paths[i]].content()
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(4, runtime.GOMAXPROCS(0), len(paths)) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(paths) {
					return
				}
				read(i)
			}
		})
	}
	wg.Wait()
	return contents
}

// FindDefinitionInFile reads just the requested file outside the index lock.
// Many clients report no file changes, so it checks the file on disk and reads
// it again when it is new or changed. That costs one open and stat per lookup.
func (w *WorkspaceIndex) FindDefinitionInFile(name, path string) *protocol.Location {
	w.mu.RLock()
	snap := indexSnapshot{generation: w.generation, deletions: w.deletions}
	file, ok := w.files[path]
	w.mu.RUnlock()
	if !ok && !w.loadable(path) {
		return nil
	}
	var known indexedContent
	if ok {
		known = file.content()
	}
	content, err := w.readDisk(path, known)
	switch {
	case err == nil:
		// Only cache files maintained by the scan and disk events. A
		// project can withdraw a custom pattern between requests.
		if index.IsStarlarkFile(filepath.Base(path)) && !known.current(content.info) {
			w.storeRefreshed(path, content, snap)
		}
	case errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		// The file is gone. An empty entry hides it from Search, and keeps a
		// scan that read it earlier from bringing it back.
		if ok {
			w.storeRefreshed(path, indexedContent{}, snap)
		}
		return nil
	default: // not readable now
		content = known
	}
	for _, def := range content.symbols {
		if def.Name == name {
			return &def.Location
		}
	}
	return nil
}

// handleWorkspaceSymbol handles the workspace/symbol request.
func (s *Server) handleWorkspaceSymbol(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.WorkspaceSymbolParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	s.logger.Printf("workspace/symbol: query=%q", p.Query)

	s.mu.RLock()
	wsIndex := s.workspace
	s.mu.RUnlock()

	if wsIndex == nil {
		return []protocol.SymbolInformation{}, nil
	}

	// Search for symbols matching the query
	matches := wsIndex.search(ctx, p.Query)

	// Convert to SymbolInformation
	var symbols []protocol.SymbolInformation
	for _, match := range matches {
		symbols = append(symbols, protocol.SymbolInformation{BaseSymbolInformation: protocol.BaseSymbolInformation{
			Name: match.Name,
			Kind: match.Kind},
			Location: match.Location,
		})
	}

	return symbols, nil
}

// Saves and the startup scan share one index, including when a save is
// received before the background goroutine starts.
func (s *Server) ensureWorkspace() *WorkspaceIndex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace == nil && s.rootURI != "" {
		var roots []string
		for _, uri := range s.folderURIsLocked() {
			root := index.New(uriToPath(uri)).Root()
			if strings.HasPrefix(uri, "file://") && !slices.Contains(roots, root) {
				roots = append(roots, root)
			}
		}
		if len(roots) == 0 {
			roots = []string{index.New(uriToPath(s.rootURI)).Root()}
		}
		s.workspace = NewWorkspaceIndex(roots...)
		s.workspace.classifier = s.classifier
		s.workspace.logger = s.logger
	}
	return s.workspace
}

// folderURIsLocked returns every folder the client opened, also those that are
// not on disk.
func (s *Server) folderURIsLocked() []string {
	return append([]string{s.rootURI}, s.moreFolderURIs...)
}

func (w *WorkspaceIndex) buildContext(ctx context.Context, scan *workspaceScan) {
	for _, root := range w.roots {
		w.buildRoot(ctx, root, scan)
	}
}

// buildRoot lists the files below a root without reading them. A file that
// another root also holds is published once.
func (w *WorkspaceIndex) buildRoot(ctx context.Context, rootPath string, scan *workspaceScan) {
	paths, err := index.DiscoverContext(ctx, "//...", rootPath)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		// Only the directories in the error are missing from paths.
		w.logger.Printf("workspace discovery skipped: %v", err)
	}
	for _, path := range paths {
		if ctx.Err() != nil {
			return
		}
		w.publish(path, w.diskSymbols(path), scan)
	}
	w.logger.Printf("workspace scan complete: %s: %d files", rootPath, len(paths))
}
