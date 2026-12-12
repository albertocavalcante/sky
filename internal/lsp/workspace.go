package lsp

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/query/index"
)

// WorkspaceIndex holds indexed symbols across the workspace for fast lookup.
// During startup, searches see complete files as they arrive. Saved files
// are immediately visible even while discovery is still in progress.
type WorkspaceIndex struct {
	mu sync.RWMutex

	root                        string
	generation, clearGeneration uint64
	files                       map[string]indexedFile
}

// Each publication replaces an entire file. Disk events defer reads to the
// first query, keeping filesystem I/O and parsing off the protocol read loop.
type indexedFile struct {
	generation uint64
	symbols    func() []SymbolDef
}

// SymbolDef represents a symbol definition in the workspace.
type SymbolDef struct {
	Name     string
	Kind     protocol.SymbolKind
	Location protocol.Location
}

// NewWorkspaceIndex creates a new workspace index.
func NewWorkspaceIndex(root string) *WorkspaceIndex {
	return &WorkspaceIndex{root: root, files: make(map[string]indexedFile)}
}

// Clear removes all indexed data.
func (w *WorkspaceIndex) Clear() {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.generation++
	w.clearGeneration = w.generation
	clear(w.files)
}

// fileSymbols retains only compact selections from a parsed source. A failed
// parse replaces any previous declarations with an empty set.
func fileSymbols(path, content string) []SymbolDef {
	tree, err := parseDefinitionFile(path, content)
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

// publishFile atomically replaces one file. Background discovery can only
// fill gaps. Even a save with no declarations shadows a late scan result.
func (w *WorkspaceIndex) publishFile(path string, defs []SymbolDef, fromScan bool) {
	w.publish(path, func() []SymbolDef { return defs }, fromScan)
}

func (w *WorkspaceIndex) publish(path string, symbols func() []SymbolDef, fromScan bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.files[path]; fromScan && exists {
		return
	}
	w.generation++
	w.files[path] = indexedFile{generation: w.generation, symbols: symbols}
}

// workspacePath applies the same file policy to editor saves and disk events.
func (w *WorkspaceIndex) workspacePath(uri string) (string, string) {
	if !strings.HasPrefix(uri, "file://") {
		return "", ""
	}
	path := filepath.Clean(uriToPath(uri))
	rel, err := filepath.Rel(w.root, path)
	if err != nil || !filepath.IsLocal(rel) || !index.IsStarlarkFile(filepath.Base(path)) {
		return "", ""
	}
	for _, dir := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		if dir != "." && strings.HasPrefix(dir, ".") {
			return "", ""
		}
	}
	return path, rel
}

func (s *Server) indexSavedDocument(uri, content string) {
	w := s.ensureWorkspace()
	if w == nil {
		return
	}
	path, _ := w.workspacePath(uri)
	if path != "" {
		w.publishFile(path, fileSymbols(path, content), false)
	}
}

// Open beneath the workspace root. A nonblocking open lets us inspect the
// actual descriptor even when a regular file has been replaced by a FIFO.
func readSymbols(root *os.Root, path, rel string) ([]SymbolDef, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	return fileSymbols(path, string(data)), nil
}

// A query may arrive midway through a replacement. Retry transient read
// errors, but cache a successful read even when the file declares no names.
func diskSymbols(dir, path, rel string) func() []SymbolDef {
	var mu sync.Mutex
	var defs []SymbolDef
	var loaded bool
	return func() []SymbolDef {
		mu.Lock()
		defer mu.Unlock()
		if !loaded {
			root, err := os.OpenRoot(dir)
			if err != nil {
				return nil
			}
			defer func() { _ = root.Close() }()
			defs, err = readSymbols(root, path, rel)
			loaded = err == nil
		}
		return defs
	}
}

func (s *Server) handleWatchedFiles(params json.RawMessage) (any, error) {
	var p struct {
		Changes []struct {
			URI  string `json:"uri"`
			Type int    `json:"type"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	w := s.ensureWorkspace()
	if w == nil {
		return nil, nil
	}
	for _, change := range p.Changes {
		path, rel := w.workspacePath(change.URI)
		if path == "" {
			continue
		}
		switch change.Type {
		case 1, 2: // Created or changed
			w.publish(path, diskSymbols(w.root, path, rel), false)
		case 3: // Deleted. Keep an empty entry to supersede a late startup scan.
			w.publishFile(path, nil, false)
		}
	}
	return nil, nil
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

// Search searches for symbols matching the query.
// The search is case-insensitive and matches symbols that contain the query.
func (w *WorkspaceIndex) Search(query string) []SymbolDef {
	if query == "" {
		return nil
	}
	w.mu.RLock()
	providers := make([]func() []SymbolDef, 0, len(w.files))
	for _, file := range w.files {
		providers = append(providers, file.symbols)
	}
	w.mu.RUnlock()

	query = strings.ToLower(query)
	var results []SymbolDef
	for _, symbols := range providers {
		for _, def := range symbols() {
			if strings.Contains(strings.ToLower(def.Name), query) {
				results = append(results, def)
			}
		}
	}
	return results
}

// FindDefinitionInFile reads just the requested file outside the index lock.
func (w *WorkspaceIndex) FindDefinitionInFile(name, path string) *protocol.Location {
	w.mu.RLock()
	file, ok := w.files[path]
	w.mu.RUnlock()
	if ok {
		for _, def := range file.symbols() {
			if def.Name == name {
				return &def.Location
			}
		}
	}
	return nil
}

// handleWorkspaceSymbol handles the workspace/symbol request.
func (s *Server) handleWorkspaceSymbol(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.WorkspaceSymbolParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}

	log.Printf("workspace/symbol: query=%q", p.Query)

	s.mu.RLock()
	wsIndex := s.workspace
	s.mu.RUnlock()

	if wsIndex == nil {
		return []protocol.SymbolInformation{}, nil
	}

	// Search for symbols matching the query
	matches := wsIndex.Search(p.Query)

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

// buildWorkspaceIndex scans the workspace and builds the symbol index.
func (s *Server) buildWorkspaceIndex() {
	s.buildWorkspaceIndexSync()
}

// Saves and the startup scan share one index, including when a save is
// received before the background goroutine starts.
func (s *Server) ensureWorkspace() *WorkspaceIndex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace == nil && s.rootURI != "" {
		s.workspace = NewWorkspaceIndex(index.New(uriToPath(s.rootURI)).Root())
	}
	return s.workspace
}

// buildWorkspaceIndexSync fills missing files during startup. Clear the
// index first if a full rescan is needed.
func (s *Server) buildWorkspaceIndexSync() {
	wsIndex := s.ensureWorkspace()
	if wsIndex == nil {
		return
	}
	root, err := os.OpenRoot(wsIndex.root)
	if err != nil {
		log.Printf("opening workspace: %v", err)
		return
	}
	defer func() { _ = root.Close() }()
	paths, err := index.Discover("//...", wsIndex.root)
	if err != nil {
		log.Printf("workspace discovery error: %v", err)
		return
	}
	for _, path := range paths {
		rel, err := filepath.Rel(wsIndex.root, path)
		if err != nil {
			continue
		}
		defs, err := readSymbols(root, path, rel)
		if err != nil {
			log.Printf("workspace index error: %s: %v", path, err)
			continue
		}
		wsIndex.publishFile(path, defs, true)
	}
	log.Printf("workspace scan complete: %d files", len(paths))
}
