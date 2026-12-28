package lsp

import (
	"io"
	"os"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

func literalAt(file *build.File, lines *lineIndex, pos protocol.Position) *build.StringExpr {
	var literal *build.StringExpr
	treewalk.Walk(file, func(node build.Expr, stack []build.Expr) {
		str, ok := node.(*build.StringExpr)
		if !ok || literal != nil || int(pos.Line)+1 < str.Start.Line || int(pos.Line)+1 > str.End.Line {
			return
		}
		r := definitionRange(lines, str)
		if pos == r.End || !rangesIntersect(r, protocol.Range{Start: pos, End: pos}) {
			return
		}
		// A fragment of a computed string is not a complete label.
		if len(stack) > 0 {
			switch stack[len(stack)-1].(type) {
			case *build.BinaryExpr, *build.LoadStmt:
				return
			}
		}
		literal = str
	})
	return literal
}

// targetDefinition uses the same request snapshot as load navigation.
// A package location is useful for navigation even when a macro generates
// the requested name. It supplies no evidence for references or edits.
func (s *Server) targetDefinition(provider builtins.TargetProvider, from, literal string, snap *definitionSnapshot) (any, error) {
	roots := snap.workspace.containing(from)
	if len(roots) == 0 {
		return nil, nil
	}
	// A label can lead out of the nearest folder to an outer one, as a load can.
	var root, keyword, name string
	var paths []string
	for _, root = range roots {
		paths, keyword, name = provider.TargetFiles(classify(s.classifier, from).Dialect, root, from, literal)
		if len(paths) == 0 {
			break
		}
		if _, ok := mappedRelative(root, paths[0]); ok {
			break
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	if keyword == "" && name == "" {
		return s.fileDefinition(root, paths[0], snap)
	}
	if keyword == "" || name == "" {
		return nil, nil
	}
	return s.mappedDefinition(root, paths, snap, func(doc *Document, path string) *protocol.Location {
		return s.namedCall(doc, path, keyword, name)
	})
}

// fileDefinition opens a source file at its start. The file need not be
// Starlark, so it is checked but not read.
func (s *Server) fileDefinition(root, path string, snap *definitionSnapshot) (any, error) {
	snap.mapped = true
	if _, ok := mappedRelative(root, path); !ok {
		return nil, nil
	}
	doc, unique := loadTarget(snap.documents, path)
	if !unique {
		return nil, nil
	}
	uri := pathToURI(path)
	if doc != nil {
		uri = doc.URI
	} else if checkModuleFile(root, path) != nil {
		return nil, nil
	}
	if s.targetChanged(path, snap, doc, unique) {
		return nil, staleTarget()
	}
	return []protocol.Location{{Uri: uri}}, nil
}

// mappedDefinition reads a provider's candidates in order. An open buffer
// shadows disk even if it no longer parses or declares the expected name.
func (s *Server) mappedDefinition(root string, paths []string, snap *definitionSnapshot, locate func(*Document, string) *protocol.Location) (any, error) {
	snap.mapped = true
	for i, path := range paths {
		rel, ok := mappedRelative(root, path)
		if !ok {
			return nil, nil
		}
		open, unique := loadTarget(snap.documents, path)
		if !unique {
			return nil, nil
		}
		doc := open
		if doc == nil {
			source, err := readMappedSource(root, rel)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, nil
			}
			doc = &Document{URI: pathToURI(path), Content: string(source)}
		}
		loc := locate(doc, path)
		// A newly opened higher priority file can change the destination.
		for _, prior := range paths[:i] {
			if s.targetChanged(prior, snap, nil, true) {
				return nil, staleTarget()
			}
		}
		if s.targetChanged(path, snap, open, true) {
			return nil, staleTarget()
		}
		if loc == nil {
			return nil, nil
		}
		return []protocol.Location{*loc}, nil
	}
	return nil, nil
}

func staleTarget() error {
	return &ResponseError{Code: CodeContentModified, Message: "source changed during navigation"}
}

func readMappedSource(root, rel string) ([]byte, error) {
	folder, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = folder.Close() }()
	f, err := filekind.OpenRegularFileIn(folder, rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return nil, io.ErrShortBuffer
	}
	return data, err
}

func (s *Server) namedCall(doc *Document, path, keyword, name string) *protocol.Location {
	file, err := doc.parse(path, classify(s.classifier, path).FileKind)
	if err != nil {
		return nil
	}
	loc := &protocol.Location{Uri: doc.URI}
	found := false
	for _, stmt := range file.Stmt {
		call, ok := stmt.(*build.CallExpr)
		if !ok {
			continue
		}
		if build.NewRule(call).AttrString(keyword) != name {
			continue
		}
		if found {
			return nil
		}
		found = true
		loc.Range = definitionRange(doc.lineIndex(), call)
	}
	return loc
}
