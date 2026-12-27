package lsp

import (
	"path/filepath"

	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// callOrigin checks the binding at this occurrence. Only a single load
// can supply a signature. An ambiguous import still shadows a builtin.
func (s *Server) callOrigin(doc *Document, call *callContext) (hir.Origin, bool) {
	model, bom := documentModel(doc.Content, s.hostFor(doc.URI))
	at := call.NameOffset - bom
	sym, ok := model.SymbolAt(syntax.Span{Start: at, End: at})
	if !ok || sym.Kind != hir.SymbolLoaded || sym.Name != call.FunctionName {
		return hir.Origin{}, false
	}
	origin, unique := model.Origin(sym)
	if !unique || len(model.Definitions(sym)) != 1 {
		return hir.Origin{}, true
	}
	return origin, true
}

func (s *Server) loadedSignature(snap *definitionSnapshot, origin hir.Origin, local string) (*builtins.Signature, error) {
	path := uriToPath(snap.caller.URI)
	if origin.Module == "" || len(snap.workspace.containing(path)) == 0 {
		return nil, nil
	}
	source, err := s.loadedSource(origin.Module, path, snap)
	if err != nil || source == "" || source == path {
		return nil, err
	}
	open, unique := loadTarget(snap.documents, source)
	if !unique {
		return nil, nil
	}
	sig := s.exportedSignature(snap.workspace, source, open, origin.Name)
	if s.targetChanged(source, snap, open, true) {
		return nil, staleTarget()
	}
	if sig != nil {
		// Match the spelling the user typed, including a local alias.
		sig.Name = local
	}
	return sig, nil
}

// An open buffer wins even when it no longer parses or exports the name.
func (s *Server) exportedSignature(workspace *WorkspaceIndex, source string, doc *Document, name string) *builtins.Signature {
	roots := workspace.containing(source)
	if len(roots) == 0 {
		return nil
	}
	if doc == nil {
		if !workspace.indexable(source) {
			return nil
		}
		rel, err := filepath.Rel(roots[0], source)
		if err != nil {
			return nil
		}
		data, err := readMappedSource(roots[0], rel)
		if err != nil {
			return nil
		}
		doc = &Document{URI: pathToURI(source), Content: withoutBOM(string(data))}
	}
	node, _ := s.declarationNode(doc, source, name)
	if def, ok := node.(*build.DefStmt); ok {
		return defSignature(def)
	}
	return nil
}
