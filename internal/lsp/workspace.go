package lsp

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"
	"strings"
	"sync"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/query/index"
)

// WorkspaceIndex holds indexed symbols across the workspace for fast lookup.
type WorkspaceIndex struct {
	mu sync.RWMutex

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
		root:      root,
		symbols:   make(map[string][]SymbolDef),
		exports:   make(map[string][]string),
		loadCache: make(map[string]string),
	}
}

// Clear removes all indexed data.
func (w *WorkspaceIndex) Clear() {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.symbols = make(map[string][]SymbolDef)
	w.exports = make(map[string][]string)
	w.loadCache = make(map[string]string)
}

// addFile records exact selections while the source and tree are available.
// Only the compact symbol records survive workspace construction.
func (w *WorkspaceIndex) addFile(src *index.Source) {
	absPath := filepath.Join(w.root, src.Path)
	uri := pathToURI(absPath)
	lines := newLineIndex(string(src.Content))
	w.mu.Lock()
	defer w.mu.Unlock()
	var exportedNames []string
	eachDeclaration(src.Tree, func(name string, kind protocol.SymbolKind, node build.Expr) {
		w.symbols[name] = append(w.symbols[name], SymbolDef{
			Name: name, Kind: kind, File: absPath,
			Location: protocol.Location{Uri: uri, Range: definitionRange(lines, node)},
		})
		exportedNames = append(exportedNames, name)
	})
	w.exports[absPath] = exportedNames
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
		return &defs[0].Location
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

// buildWorkspaceIndexSync synchronously builds the workspace index.
// Exposed for testing purposes.
func (s *Server) buildWorkspaceIndexSync() {
	s.mu.RLock()
	rootURI := s.rootURI
	s.mu.RUnlock()

	if rootURI == "" {
		return
	}

	root := uriToPath(rootURI)
	log.Printf("building workspace index for: %s", root)

	// Create the index
	idx := index.New(root)

	// Stream one parsed file at a time. The query summary loses the
	// individual target spans of multiline destructuring assignments.
	wsIndex := NewWorkspaceIndex(idx.Root())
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
		wsIndex.addFile(src)
		count++
	}
	log.Printf("indexed %d files", count)

	// Store the workspace index
	s.mu.Lock()
	s.workspace = wsIndex
	s.mu.Unlock()

	// Count total symbols
	wsIndex.mu.RLock()
	totalSymbols := 0
	for _, defs := range wsIndex.symbols {
		totalSymbols += len(defs)
	}
	wsIndex.mu.RUnlock()

	log.Printf("workspace index complete: %d symbols", totalSymbols)
}
