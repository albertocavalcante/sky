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
	model := doc.semanticModel(s.hostFor(doc.URI))
	at := call.NameOffset - doc.syntaxTree().bom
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
	var sig *builtins.Signature
	err := s.withLoadedDocument(snap, origin.Module, func(doc *Document, source string) {
		node, _ := s.declarationNode(doc, source, origin.Name)
		if def, ok := node.(*build.DefStmt); ok {
			sig = defSignature(def)
			// Match the spelling the user typed, including a local alias.
			sig.Name = local
		}
	})
	if err != nil {
		return nil, err
	}
	return sig, nil
}

// withLoadedDocument visits at most one in-workspace source and checks
// its version after the caller has finished reading it.
func (s *Server) withLoadedDocument(snap *definitionSnapshot, module string, visit func(*Document, string)) error {
	path := uriToPath(snap.caller.URI)
	if module == "" || snap.workspace == nil || len(snap.workspace.containing(path)) == 0 {
		return nil
	}
	source, err := s.loadedSource(module, path, snap)
	if err != nil || source == "" || source == path {
		return err
	}
	open, unique := loadTarget(snap.documents, source)
	if !unique {
		return nil
	}
	if doc := s.loadedDocument(snap.workspace, source, open); doc != nil {
		visit(doc, source)
	}
	if s.targetChanged(source, snap, open, true) {
		return staleTarget()
	}
	return nil
}

// An open buffer wins even when it no longer parses or exports the name.
func (s *Server) loadedDocument(workspace *WorkspaceIndex, source string, doc *Document) *Document {
	roots := workspace.containing(source)
	if len(roots) == 0 {
		return nil
	}
	if doc == nil {
		if !workspace.loadable(source) {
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
		doc = s.loaded.document(pathToURI(source), withoutBOM(string(data)))
	}
	return doc
}
