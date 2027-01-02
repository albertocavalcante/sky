package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/members"
)

func (s *Server) handleDefinition(ctx context.Context, params json.RawMessage, snap *definitionSnapshot) (any, error) {
	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "definition request cancelled"}
	}
	result, err := s.definition(params, snap)
	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "definition request cancelled"}
	}
	return result, err
}

func (s *Server) definition(params json.RawMessage, snap *definitionSnapshot) (any, error) {
	var p protocol.DefinitionParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	if snap == nil {
		// Direct callers may bypass the transport's PrepareRequest.
		snap = s.captureDefinition(p.TextDocument.Uri)
	}
	doc := snap.caller
	if doc == nil {
		return nil, nil
	}

	path := uriToPath(p.TextDocument.Uri)

	names, err := doc.names(path, classify(s.classifier, path).FileKind)
	if err != nil {
		s.logger.Printf("definition: parse error: %v", err)
		return s.recoveredDefinition(doc, path, p.Position, snap)
	}

	file, lines := names.file, doc.lineIndex()
	// A load path is a string, so it can include punctuation and whitespace.
	for _, module := range append(loadPaths(file, lines), s.calledPaths(doc, path)...) {
		if module.contains(p.Position) {
			return s.moduleDefinition(module.name, path, snap)
		}
	}

	if provider, ok := s.builtins.(builtins.TargetProvider); ok && snap.workspace != nil {
		if literal := literalAt(statementsAt(file, p.Position), lines, p.Position); literal != nil {
			return s.targetDefinition(provider, path, literal.Value, snap)
		}
	}

	// Find the word at the cursor position
	word := getWordAtPosition(doc.Content, int(p.Position.Line), int(p.Position.Character))
	if word == "" {
		return nil, nil
	}

	s.logger.Printf("definition: %s @ %d:%d -> %q", path, p.Position.Line, p.Position.Character, word)

	target, _, occurrence := bindingAt(names, lines, word, p.Position)
	if target == nil {
		if occurrence == nil {
			if loc := s.structFieldDefinition(doc, names, word, p.Position); loc != nil {
				return []protocol.Location{*loc}, nil
			}
			return nil, nil
		}
		return s.implicitDefinition(path, word, snap)
	}
	if load, loaded := target.(*build.LoadStmt); loaded {
		alias, loc, err := s.loadedDefinition(load, word, path, snap)
		if err != nil {
			return nil, err
		}
		if loc != nil {
			return []protocol.Location{*loc}, nil
		}
		if alias == nil {
			return nil, nil
		}
		target = alias
	}
	return []protocol.Location{{Uri: p.TextDocument.Uri, Range: definitionRange(lines, target)}}, nil
}

// Field names are outside lexical lookup. Resolve the receiver in the same
// snapshot as the selector, even when a local variable has the field's name.
func (s *Server) structFieldDefinition(doc *Document, names *fileNames, word string, pos protocol.Position) *protocol.Location {
	lines := doc.lineIndex()
	dot, _ := selectorAt(names, lines, word, pos)
	if dot == nil {
		return nil
	}
	receiver, ok := dot.X.(*build.Ident)
	if !ok {
		return nil
	}
	env, ok := s.memberEnvironment(doc.URI)
	if !ok || env.StructConstructor == "" {
		return nil
	}

	// Buildtools counts the BOM. The shared syntax and field spans exclude it.
	bom := doc.syntaxTree().bom
	start := receiver.NamePos.Byte - bom
	span := syntax.Span{Start: start, End: start + len(receiver.Name)}
	for _, field := range members.At(doc.memberSource(s.hostFor(doc.URI)), span, env).Fields {
		if field.Name == word {
			return &protocol.Location{Uri: doc.URI, Range: protocol.Range{
				Start: lines.position(field.Span.Start + bom),
				End:   lines.position(field.Span.End + bom),
			}}
		}
	}
	return nil
}

// implicitDefinition runs only for an unresolved name. A missing explicit
// import must never be redirected to an implicit declaration.
func (s *Server) implicitDefinition(path, word string, snap *definitionSnapshot) (any, error) {
	provider, ok := s.builtins.(builtins.ImplicitSourceProvider)
	if !ok || snap.workspace == nil {
		return nil, nil
	}
	roots := snap.workspace.containing(path)
	if len(roots) == 0 {
		return nil, nil
	}
	root := roots[0]
	source, known := provider.ImplicitSource(classify(s.classifier, path).Dialect, root, path, word)
	if !known {
		return nil, nil
	}
	snap.mapped = true
	if source == "" {
		if loc := s.nativeDefinition(snap.caller, word, nil); loc != nil {
			return []protocol.Location{*loc}, nil
		}
		return nil, nil
	}
	return s.mappedDefinition(root, []string{source}, snap, func(doc *Document, source string) *protocol.Location {
		loc, unmatched := s.sourceDeclaration(doc, source, word)
		if unmatched != nil {
			return s.nativeDefinition(snap.caller, word, unmatched)
		}
		return loc
	})
}

// bindingAt returns the range of the identifier at pos even if it has no
// binding. A nil occurrence means the cursor is outside lexical lookup.
func bindingAt(names *fileNames, lines *lineIndex, word string, pos protocol.Position) (target build.Expr, local bool, occurrence *protocol.Range) {
	scan := names.scan(word, "")
	for _, use := range scan.occs {
		start, end := use.node.Span()
		// A continued def can put the name on a later line than the keyword.
		if line := int(pos.Line) + 1; line < start.Line || line > end.Line {
			continue
		}
		r := definitionRange(lines, use.node)
		if r.Start.Line != pos.Line || pos.Character < r.Start.Character || pos.Character > r.End.Character {
			continue
		}
		for _, scope := range use.scope {
			target := scan.binds[scope][word]
			if target == nil {
				continue
			}
			return target, scope != names.file, &r
		}
		return nil, false, &r
	}
	return nil, false, nil
}

// statementsAt returns a file with the top-level statements of file that can
// contain pos. Only the last of the statements that start on an earlier line can
// reach this one, so the others are left out.
func statementsAt(file *build.File, pos protocol.Position) *build.File {
	line := func(i int) int {
		start, _ := file.Stmt[i].Span()
		return start.Line
	}
	end := sort.Search(len(file.Stmt), func(i int) bool { return line(i) > int(pos.Line)+1 })
	start := max(end-1, 0)
	for start > 0 && line(start) == line(end-1) {
		start--
	}
	return &build.File{Stmt: file.Stmt[start:end]}
}

func definitionRange(lines *lineIndex, node build.Expr) protocol.Range {
	start, end := node.Span()
	if def, ok := node.(*build.DefStmt); ok {
		start, end = defNamePosition(lines, def)
	}
	pos := func(p build.Position) protocol.Position {
		return protocol.Position{Line: uint32(p.Line - 1), Character: uint32(lines.utf16Col(p.Line-1, p.LineRune-1))}
	}
	return protocol.Range{Start: pos(start), End: pos(end)}
}

// moduleDefinition opens a resolved load at the start of its file. A module
// need not parse or export any names to be a valid navigation destination.
func (s *Server) moduleDefinition(module, path string, snap *definitionSnapshot) (any, error) {
	if snap.workspace == nil {
		return nil, nil
	}
	if inAnotherRepository(module) {
		_, uri, err := s.mappedTarget(module, path, snap)
		if err != nil || uri == "" {
			return nil, err
		}
		return []protocol.Location{{Uri: uri}}, nil
	}
	rules := s.loadRules(path)
	var missing []string
	// An unsaved buffer in a nearer folder takes precedence over a file
	// on disk in an outer folder. Only a missing candidate falls through.
	for _, dir := range snap.workspace.containing(path) {
		source := resolveLoadPath(module, path, dir, rules)
		if source == "" || !atOrBelow(dir, source) {
			continue
		}
		doc, unique := loadTarget(snap.documents, source)
		if !unique {
			return nil, nil
		}
		uri := pathToURI(source)
		if doc != nil {
			uri = doc.URI
		} else if err := checkModuleFile(dir, source); err != nil {
			if os.IsNotExist(err) {
				missing = append(missing, source)
				continue
			}
			return nil, nil
		}
		// A nearer candidate may have been opened or saved after dispatch.
		if s.targetChanged(source, snap, doc, unique) || slices.ContainsFunc(missing, func(path string) bool {
			return s.targetChanged(path, snap, nil, true)
		}) {
			return nil, &ResponseError{Code: CodeContentModified, Message: "loaded document changed during definition lookup"}
		}
		return []protocol.Location{{Uri: uri}}, nil
	}
	return nil, nil
}

// checkModuleFile checks access without reading or indexing the module.
// Resolve absolute symlinks before opening the relative path under os.Root.
func checkModuleFile(dir, path string) error {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(realDir, realPath)
	if err != nil || !filepath.IsLocal(rel) {
		return os.ErrPermission
	}
	root, err := os.OpenRoot(realDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	f, err := filekind.OpenRegularFileIn(root, rel)
	if err != nil {
		return err
	}
	return f.Close()
}

// loadedSource resolves an import relative to its caller for read-only
// features. The caller checks the open buffers before reading from disk.
func (s *Server) loadedSource(module, path string, snap *definitionSnapshot) (string, error) {
	if inAnotherRepository(module) {
		source, _, err := s.mappedTarget(module, path, snap)
		return source, err
	}
	return snap.workspace.resolveLoad(module, path, s.loadRules(path)), nil
}

// loadedDefinition uses the current request's syntax tree even when a
// subsequent edit has already changed the server's open document.
func (s *Server) loadedDefinition(load *build.LoadStmt, word, path string, snap *definitionSnapshot) (*build.Ident, *protocol.Location, error) {
	workspace := snap.workspace
	for i, id := range load.To {
		if id.Name != word {
			continue
		}
		if workspace == nil || i >= len(load.From) {
			return id, nil, nil
		}
		module := load.Module.Value
		source, err := s.loadedSource(module, path, snap)
		if err != nil || (source == "" && inAnotherRepository(module)) {
			return id, nil, err
		}
		if source == "" {
			return nil, nil, nil
		}
		// Keep open-buffer lookup within the lexical workspace roots.
		if len(workspace.containing(source)) == 0 {
			return nil, nil, nil
		}
		name := load.From[i].Name
		doc, unique := loadTarget(snap.documents, source)
		var loc *protocol.Location
		switch {
		case !unique:
			// Multiple buffers for one path leave no reliable target.
			id = nil
		case doc == nil:
			loc = workspace.FindDefinitionInFile(name, source)
		default:
			// An open document shadows the disk, even if unparseable.
			loc = s.openDefinition(doc, source, name)
			id = nil
		}
		if s.targetChanged(source, snap, doc, unique) {
			return nil, nil, &ResponseError{Code: CodeContentModified, Message: "loaded document changed during definition lookup"}
		}
		return id, loc, nil
	}
	return nil, nil, nil
}

func parseDefinitionFile(cls classifier.Classifier, path, content string) (*build.File, error) {
	return parseStarlarkFile([]byte(content), path, classify(cls, path).FileKind)
}

// recoveredDefinition uses the error-tolerant CST and HIR model to answer
// go-to-definition requests while another line in the buffer is incomplete.
func (s *Server) recoveredDefinition(doc *Document, path string, pos protocol.Position, snap *definitionSnapshot) (any, error) {
	parsed := doc.syntaxTree()
	if !parsed.ok {
		return nil, nil
	}
	bom, lines := parsed.bom, doc.lineIndex()

	// Module string in a load() statement.
	for _, stmt := range parsed.file.Statements() {
		load, ok := stmt.Load()
		if !ok {
			continue
		}
		module, ok := load.ModuleName()
		if !ok {
			continue
		}
		span := load.ModuleSpan()
		r := protocol.Range{
			Start: lines.position(span.Start + bom),
			End:   lines.position(span.End + bom),
		}
		if pos != r.End && rangesIntersect(r, protocol.Range{Start: pos, End: pos}) {
			return s.moduleDefinition(module, path, snap)
		}
	}

	for _, module := range s.calledPaths(doc, path) {
		if module.contains(pos) {
			return s.moduleDefinition(module.name, path, snap)
		}
	}

	word := getWordAtPosition(doc.Content, int(pos.Line), int(pos.Character))
	if word == "" {
		return nil, nil
	}
	offset := positionToOffset(doc.Content, int(pos.Line), int(pos.Character))
	start := len(strings.TrimRightFunc(doc.Content[:offset], isIdentRune))
	if start < bom {
		return nil, nil
	}
	occurrence := protocol.Range{Start: lines.position(start), End: lines.position(start + len(word))}
	if pos.Character > occurrence.End.Character {
		return nil, nil
	}

	model := doc.semanticModel(s.hostFor(doc.URI))
	sym, ok := model.SymbolAt(syntax.Span{Start: start - bom, End: start - bom + len(word)})
	if !ok || sym.Name != word || sym.Kind == hir.SymbolBuiltin {
		return nil, nil
	}
	if sym.Kind == hir.SymbolLoaded {
		origin, unique := model.Origin(sym)
		defs := model.Definitions(sym)
		if !unique || len(defs) != 1 {
			return nil, nil
		}
		loc, fallback, err := s.loadedSymbolLocation(origin.Module, origin.Name, path, snap)
		if err != nil {
			return nil, err
		}
		if loc != nil {
			return []protocol.Location{*loc}, nil
		}
		if !fallback {
			return nil, nil
		}
		span := defs[0].Span
		return []protocol.Location{{
			Uri: doc.URI,
			Range: protocol.Range{
				Start: lines.position(span.Start + bom),
				End:   lines.position(span.End + bom),
			},
		}}, nil
	}

	def, ok := model.Definition(sym)
	if !ok {
		return nil, nil
	}
	return []protocol.Location{{
		Uri: doc.URI,
		Range: protocol.Range{
			Start: lines.position(def.Span.Start + bom),
			End:   lines.position(def.Span.End + bom),
		},
	}}, nil
}

func (s *Server) loadedSymbolLocation(module, name, path string, snap *definitionSnapshot) (loc *protocol.Location, fallback bool, err error) {
	workspace := snap.workspace
	if workspace == nil {
		return nil, true, nil
	}
	source, err := s.loadedSource(module, path, snap)
	if err != nil || (source == "" && inAnotherRepository(module)) {
		return nil, true, err
	}
	if source == "" || len(workspace.containing(source)) == 0 {
		return nil, false, nil
	}
	doc, unique := loadTarget(snap.documents, source)
	fallback = true
	switch {
	case !unique:
		fallback = false
	case doc == nil:
		loc = workspace.FindDefinitionInFile(name, source)
	default:
		loc = s.openDefinition(doc, source, name)
		fallback = false
	}
	if s.targetChanged(source, snap, doc, unique) {
		return nil, false, &ResponseError{Code: CodeContentModified, Message: "loaded document changed during definition lookup"}
	}
	return loc, fallback, nil
}

func (s *Server) openDefinition(doc *Document, path, name string) *protocol.Location {
	loc, _ := s.sourceDeclaration(doc, path, name)
	return loc
}

// Return the parsed source for further checks only when no declaration
// or import matches. Broken or ambiguous sources preclude fallback.
func (s *Server) sourceDeclaration(doc *Document, path, name string) (loc *protocol.Location, unmatched *build.File) {
	match, unmatched := s.declarationNode(doc, path, name)
	if match == nil {
		return nil, unmatched
	}
	return &protocol.Location{Uri: doc.URI, Range: definitionRange(doc.lineIndex(), match)}, nil
}

// declarationNode returns a unique top-level declaration. It never follows
// another load, so an import cycle cannot recurse through this lookup.
func (s *Server) declarationNode(doc *Document, path, name string) (build.Expr, *build.File) {
	tree, err := doc.parse(path, classify(s.classifier, path).FileKind)
	if err != nil {
		return nil, nil
	}
	var match build.Expr
	ambiguous := false
	eachDeclaration(tree, func(candidate string, _ protocol.SymbolKind, node build.Expr) {
		if candidate == name {
			ambiguous = match != nil
			match = node
		}
	})
	if ambiguous {
		return nil, nil
	}
	for _, stmt := range tree.Stmt {
		if load, ok := stmt.(*build.LoadStmt); ok {
			for _, local := range load.To {
				if local.Name == name {
					return nil, nil
				}
			}
		}
	}
	if match == nil {
		return nil, tree
	}
	return match, nil
}

// loadTarget compares decoded paths while preserving the client's URI.
func loadTarget(documents map[string]*Document, path string) (*Document, bool) {
	var target *Document
	for uri, doc := range documents {
		if filepath.Clean(uriToPath(uri)) == path {
			if target != nil {
				return nil, false
			}
			target = doc
		}
	}
	return target, true
}

// Check only this import. An unrelated edit cannot invalidate the answer.
// A save followed by close leaves no open document but advances the index.
func (s *Server) targetChanged(path string, snap *definitionSnapshot, doc *Document, unique bool) bool {
	s.mu.RLock()
	current, ok := loadTarget(s.documents, path)
	workspace := s.workspace
	s.mu.RUnlock()
	if ok != unique || current != doc || workspace != snap.workspace {
		return true
	}
	if doc != nil || !unique {
		return false
	}
	return snap.workspace.changedSince(path, snap.index)
}
