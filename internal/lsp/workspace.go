package lsp

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/query/index"
)

// WorkspaceIndex holds indexed symbols across the workspace for fast lookup.
// During startup, searches see complete files as they arrive. Saved files
// are immediately visible even while discovery is still in progress.
type WorkspaceIndex struct {
	mu sync.RWMutex

	// generation records index publications; fileGeneration identifies which
	// paths changed after a request was dispatched.
	generation      uint64
	clearGeneration uint64
	fileGeneration  map[string]uint64

	// root is the workspace root directory
	root string

	// symbols maps symbol name -> list of definitions
	// This allows quick lookup by name for workspace/symbol
	symbols map[string][]SymbolDef

	// exports maps file path -> list of exported symbol names
	// This is used to resolve cross-file references
	exports map[string][]string

	// loadCache maps load module path -> resolved absolute file path
	// This caches resolved load paths for faster lookup
	loadCache map[string]string
}

// SymbolDef represents a symbol definition in the workspace.
type SymbolDef struct {
	Name     string
	Kind     protocol.SymbolKind
	Location protocol.Location
	File     string // Absolute file path
}

// NewWorkspaceIndex creates a new workspace index.
func NewWorkspaceIndex(root string) *WorkspaceIndex {
	return &WorkspaceIndex{
		root:           root,
		fileGeneration: make(map[string]uint64),
		symbols:        make(map[string][]SymbolDef),
		exports:        make(map[string][]string),
		loadCache:      make(map[string]string),
	}
}

// Clear removes all indexed data.
func (w *WorkspaceIndex) Clear() {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.generation++
	w.clearGeneration = w.generation
	w.fileGeneration = make(map[string]uint64)
	w.symbols = make(map[string][]SymbolDef)
	w.exports = make(map[string][]string)
	w.loadCache = make(map[string]string)
}

// fileSymbols retains only compact selections from a parsed source. A failed
// parse replaces any previous declarations with an empty set.
func fileSymbols(path, content string, tree *build.File) []SymbolDef {
	if tree == nil {
		return nil
	}
	uri := pathToURI(path)
	lines := newLineIndex(content)
	var defs []SymbolDef
	eachDeclaration(tree, func(name string, kind protocol.SymbolKind, node build.Expr) {
		defs = append(defs, SymbolDef{
			Name: name, Kind: kind, File: path,
			Location: protocol.Location{Uri: uri, Range: definitionRange(lines, node)},
		})
	})
	return defs
}

// publishFile atomically replaces one file. Background discovery can only
// fill gaps. Even a save with no declarations shadows a late scan result.
func (w *WorkspaceIndex) publishFile(path string, defs []SymbolDef, fromScan bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	old, exists := w.exports[path]
	if fromScan && exists {
		return
	}
	w.generation++
	w.fileGeneration[path] = w.generation
	for _, name := range old {
		remaining := slices.DeleteFunc(w.symbols[name], func(d SymbolDef) bool { return d.File == path })
		if len(remaining) == 0 {
			delete(w.symbols, name)
		} else {
			w.symbols[name] = remaining
		}
	}
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		w.symbols[d.Name] = append(w.symbols[d.Name], d)
		names = append(names, d.Name)
	}
	w.exports[path] = names
}

func (s *Server) indexSavedDocument(uri, content string) {
	if !strings.HasPrefix(uri, "file://") {
		return
	}
	w := s.ensureWorkspace()
	if w == nil {
		return
	}
	path := filepath.Clean(uriToPath(uri))
	rel, err := filepath.Rel(w.root, path)
	if err != nil || !filepath.IsLocal(rel) || !index.IsStarlarkFile(filepath.Base(path)) {
		return
	}
	for _, dir := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		if dir != "." && strings.HasPrefix(dir, ".") {
			return
		}
	}
	tree, err := parseDefinitionFile(path, content)
	if err != nil {
		tree = nil
	}
	w.publishFile(path, fileSymbols(path, content, tree), false)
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
	w.mu.RLock()
	defer w.mu.RUnlock()

	if query == "" {
		return nil
	}

	queryLower := strings.ToLower(query)
	var results []SymbolDef

	for name, defs := range w.symbols {
		nameLower := strings.ToLower(name)
		if strings.Contains(nameLower, queryLower) {
			results = append(results, defs...)
		}
	}

	return results
}

// FindDefinition searches for a symbol definition by name.
// Returns the first matching definition or nil if not found.
func (w *WorkspaceIndex) FindDefinition(name string) *protocol.Location {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if defs, ok := w.symbols[name]; ok && len(defs) > 0 {
		loc := defs[0].Location
		return &loc
	}
	return nil
}

// FindDefinitionInFile searches for a symbol that is exported from a specific file.
func (w *WorkspaceIndex) FindDefinitionInFile(name string, filePath string) *protocol.Location {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if defs, ok := w.symbols[name]; ok {
		for _, def := range defs {
			if def.File == filePath {
				return &def.Location
			}
		}
	}
	return nil
}

// ResolveLoadPath resolves a load module path to an absolute file path.
// Uses caching for repeated lookups.
func (w *WorkspaceIndex) ResolveLoadPath(module string, fromFile string) string {
	// Try cache first
	cacheKey := fromFile + "|" + module
	w.mu.RLock()
	if cached, ok := w.loadCache[cacheKey]; ok {
		w.mu.RUnlock()
		return cached
	}
	w.mu.RUnlock()

	// Resolve the path
	resolved := resolveLoadPath(module, fromFile, w.root)

	// Cache the result
	if resolved != "" {
		w.mu.Lock()
		w.loadCache[cacheKey] = resolved
		w.mu.Unlock()
	}

	return resolved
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
	idx := index.New(wsIndex.root)
	log.Printf("building workspace index for: %s", idx.Root())
	paths, err := index.Discover("//...", idx.Root())
	if err != nil {
		log.Printf("workspace discovery error: %v", err)
		return
	}
	count := 0
	for _, path := range paths {
		src, err := idx.Read(path)
		if err != nil {
			log.Printf("workspace index error: %s: %v", path, err)
			continue
		}
		absPath := filepath.Join(wsIndex.root, src.Path)
		wsIndex.publishFile(absPath, fileSymbols(absPath, string(src.Content), src.Tree), true)
		count++
	}
	log.Printf("indexed %d files", count)

	// Count total symbols
	wsIndex.mu.RLock()
	totalSymbols := 0
	for _, defs := range wsIndex.symbols {
		totalSymbols += len(defs)
	}
	wsIndex.mu.RUnlock()

	log.Printf("workspace index complete: %d symbols", totalSymbols)
}
