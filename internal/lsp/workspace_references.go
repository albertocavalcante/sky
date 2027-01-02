package lsp

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/query/index"
)

// sharedSymbol is a file-level name that other files can load. A load binds a
// name only in its own file, so the file that defines the name and the name
// there identify the symbol, whatever each importer calls it.
type sharedSymbol struct {
	path string
	name string
}

// sharedSymbolAt returns the symbol that target stands for in the file at path:
// its own definition, or the one that it loads. ok is false for a name that no
// other file can load, and for a load whose definition is not found.
func (s *Server) sharedSymbolAt(names *fileNames, target symbolTarget, path string, snap *definitionSnapshot) (symbol sharedSymbol, ok bool, err error) {
	if snap.workspace == nil || target.scope != names.file || !strings.HasPrefix(snap.caller.URI, "file://") {
		return sharedSymbol{}, false, nil
	}
	path = filepath.Clean(path)
	// Two buffers for one path leave no reliable text.
	if _, unique := loadTarget(snap.documents, path); !unique || len(snap.workspace.containing(path)) == 0 {
		return sharedSymbol{}, false, nil
	}
	symbol = sharedSymbol{path: path, name: target.name}
	if load, loaded := names.all.binds[names.file][target.name].(*build.LoadStmt); loaded {
		i := slices.IndexFunc(load.To, func(id *build.Ident) bool { return id.Name == target.name })
		if i < 0 || i >= len(load.From) {
			return sharedSymbol{}, false, nil
		}
		source, err := s.loadedSource(load.Module.Value, path, snap)
		if err != nil || source == "" {
			return sharedSymbol{}, false, err
		}
		symbol = sharedSymbol{path: filepath.Clean(source), name: load.From[i].Name}
		if !s.defines(symbol, snap) {
			return sharedSymbol{}, false, nil
		}
	}
	// The spec does not let a file load a name that starts with an underscore.
	return symbol, !strings.HasPrefix(symbol.name, "_"), nil
}

// defines reports whether the file of the symbol binds its name, other than by
// loading it. A file that does not parse may bind it, and the files that load
// the symbol are still worth finding.
func (s *Server) defines(symbol sharedSymbol, snap *definitionSnapshot) bool {
	doc := s.referenceDocument(symbol.path, snap, withinWorkspace, nil)
	if doc == nil {
		return false
	}
	names, err := doc.names(symbol.path, classify(s.classifier, symbol.path).FileKind)
	if err != nil {
		return true
	}
	bound := names.all.binds[names.file][symbol.name]
	_, loaded := bound.(*build.LoadStmt)
	return bound != nil && !loaded
}

// referenceDocument returns the open buffer of a workspace file, or else the
// file on disk. It is nil when there is no reliable text, and when wanted, if not
// nil, rejects the text.
func (s *Server) referenceDocument(path string, snap *definitionSnapshot, within func(root, path string) bool, wanted func(text []byte) bool) *Document {
	doc, unique := loadTarget(snap.documents, path)
	if !unique {
		return nil
	}
	if doc != nil {
		if wanted != nil && !wanted([]byte(doc.Content)) {
			return nil
		}
		return doc
	}
	// A link can lead out of the workspace.
	if !slices.ContainsFunc(snap.workspace.containing(path), func(root string) bool { return within(root, path) }) {
		return nil
	}
	data, err := filekind.ReadRegularFile(path)
	if err != nil {
		s.logger.Printf("references: %v", err)
		return nil
	}
	if wanted != nil && !wanted(data) {
		return nil
	}
	return &Document{URI: pathToURI(path), Content: withoutBOM(string(data))}
}

// workspaceReferences returns the references to symbol in the file that defines
// it and in every workspace file that loads it, by file and then in source
// order. The loads themselves are references.
//
// It lists the files for each request and not from the index, which has no
// files until the startup scan finds them and none that a client did not
// report. An answer with files missing would look complete.
func (s *Server) workspaceReferences(ctx context.Context, symbol sharedSymbol, includeDeclaration bool, snap *definitionSnapshot) ([]protocol.Location, error) {
	paths := []string{symbol.path}
	for uri := range snap.documents {
		path := filepath.Clean(uriToPath(uri))
		if strings.HasPrefix(uri, "file://") && len(snap.workspace.containing(path)) > 0 {
			paths = append(paths, path)
		}
	}
	for _, root := range snap.workspace.roots {
		found, err := index.DiscoverContext(ctx, "//...", root)
		if err != nil && ctx.Err() == nil {
			// Only the directories in the error are missing.
			s.logger.Printf("references: discovery skipped: %v", err)
		}
		paths = append(paths, found...)
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)

	refs := make([][]protocol.Location, len(paths))
	errs := make([]error, len(paths))
	var links confinement
	snap.workspace.eachTogether(ctx, paths, func(i int) {
		// It stays if the visit panics.
		errs[i] = &ResponseError{Code: CodeInternalError, Message: "cannot search " + paths[i]}
		refs[i], errs[i] = s.referencesInFile(paths[i], symbol, includeDeclaration, snap, &links)
	})
	if ctx.Err() != nil {
		return nil, &ResponseError{Code: CodeRequestCancelled, Message: "references request cancelled"}
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return slices.Concat(refs...), nil
}

// referencesInFile returns the references to symbol in one workspace file.
func (s *Server) referencesInFile(path string, symbol sharedSymbol, includeDeclaration bool, snap *definitionSnapshot, links *confinement) ([]protocol.Location, error) {
	// Parsing costs much more than reading, and few files load the symbol.
	wanted := func(text []byte) bool { return mayLoad(text, symbol.name) }
	if path == symbol.path {
		wanted = func(text []byte) bool { return bytes.Contains(text, []byte(symbol.name)) }
	}
	doc := s.referenceDocument(path, snap, links.within, wanted)
	if doc == nil {
		return nil, nil
	}
	names, err := doc.names(path, classify(s.classifier, path).FileKind)
	if err != nil {
		s.logger.Printf("references: %s is left out: %v", path, err)
		return nil, nil
	}
	lines := doc.lineIndex()
	if path == symbol.path {
		return findReferencesWithLines(names, symbolTarget{name: symbol.name, scope: names.file}, doc.URI, includeDeclaration, lines), nil
	}

	// The mapping of repositories in a snapshot belongs to one file.
	own := *snap
	own.caller, own.mapped, own.lookup = doc, false, nil
	var refs []protocol.Location
	for _, stmt := range names.file.Stmt {
		load, ok := stmt.(*build.LoadStmt)
		if !ok {
			continue
		}
		for i, from := range load.From {
			if from.Name != symbol.name || i >= len(load.To) {
				continue
			}
			source, err := s.loadedSource(load.Module.Value, path, &own)
			if err != nil {
				return nil, err
			}
			if source == "" || filepath.Clean(source) != symbol.path {
				continue
			}
			refs = append(refs, protocol.Location{Uri: doc.URI, Range: definitionRange(lines, from)})
			local := symbolTarget{name: load.To[i].Name, scope: names.file}
			refs = append(refs, findReferencesWithLines(names, local, doc.URI, includeDeclaration, lines)...)
		}
	}
	slices.SortFunc(refs, func(a, b protocol.Location) int { return comparePositions(a.Range.Start, b.Range.Start) })
	// Without an alias, the loaded name is also the declaration of the local one.
	return slices.Compact(refs), nil
}

// mayLoad reports whether a file with this text can load name. A load has the name
// as a string, so a file that only calls a function, or that has a longer name,
// is out. So is one that spells the name with an escape, which nobody does.
func mayLoad(text []byte, name string) bool {
	return bytes.Contains(text, []byte("load")) &&
		(bytes.Contains(text, []byte(`"`+name+`"`)) || bytes.Contains(text, []byte(`'`+name+`'`)))
}

func comparePositions(a, b protocol.Position) int {
	if a.Line != b.Line {
		return int(a.Line) - int(b.Line)
	}
	return int(a.Character) - int(b.Character)
}
