package lsp

import (
	"net/url"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/bazel-cst-go/depedit"
	"github.com/albertocavalcante/sky/internal/depfile"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// dependencyRewrite adapts a BUILD edit to the editor's snapshot. The cursor
// or selection must identify one literal, never a surrounding list or call.
func (s *Server) dependencyRewrite(doc *Document, rng protocol.Range) *protocol.CodeAction {
	if doc.unreliableVersion || len(doc.Content) > depfile.Limit || rng.Start.Line != rng.End.Line || rng.Start.Character > rng.End.Character {
		return nil
	}
	path := localEditPath(doc.URI, false)
	root, pkg := s.rewritePackage(path)
	if root == "" {
		return nil
	}
	start := positionToOffset(doc.Content, int(rng.Start.Line), int(rng.Start.Character))
	end := positionToOffset(doc.Content, int(rng.End.Line), int(rng.End.Character))
	lines := doc.lineIndex()
	if lines.position(start) != rng.Start || lines.position(end) != rng.End {
		return nil // clamped position or split surrogate pair
	}
	plan := depedit.PlanAt([]byte(doc.Content), pkg, start)
	if plan.Status != depedit.Changed || end > plan.Token.End || !s.uniqueBuildOverlay(root, path, doc) {
		return nil
	}
	title := "Remove " + plan.Label + " from " + plan.Target + " deps"
	if !plan.Direct {
		title += " for " + plan.Branch
	}
	deletion := protocol.TextEdit{Range: protocol.Range{
		Start: lines.position(plan.Delete.Start),
		End:   lines.position(plan.Delete.End),
	}}
	change := protocol.TextDocumentEdit{
		TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{Uri: doc.URI},
			Version:                &doc.Version,
		},
		Edits: []protocol.Or_AnnotatedTextEdit_SnippetTextEdit_TextEdit{{Value: deletion}},
	}
	return &protocol.CodeAction{
		Title: title,
		Kind:  protocol.CodeActionKindRefactorRewrite,
		Edit: protocol.WorkspaceEdit{
			DocumentChanges: []protocol.Or_CreateFile_DeleteFile_RenameFile_TextDocumentEdit{{Value: change}},
		},
	}
}

// Resolve checks the on-disk repository boundaries, exclusions and unique
// BUILD name. Only the text of that one file may come from an editor buffer.
func (s *Server) rewritePackage(path string) (string, string) {
	if path == "" || (filepath.Base(path) != "BUILD" && filepath.Base(path) != "BUILD.bazel") {
		return "", ""
	}
	s.mu.RLock()
	folders := s.folderURIsLocked()
	s.mu.RUnlock()
	for _, uri := range folders {
		root := localEditPath(uri, true)
		if root == "" {
			continue
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		pkg := filepath.ToSlash(filepath.Dir(rel))
		if pkg == "." {
			pkg = ""
		}
		file, err := depfile.Resolve(root, pkg)
		if err != nil || file != filepath.ToSlash(rel) {
			continue
		}

		// A refactor-only request bypasses lint, which normally refreshes
		// cached project choices even when file notifications are missing.
		if s.dialects != nil {
			s.dialects.markers.Forget()
			if found := s.dialects.lookup(filepath.Dir(path)); found.problem != "" {
				return "", ""
			}
		}
		class := classify(s.classifier, path)
		if class.Unsure || class.Ownership != "decided" || class.FileKind != filekind.KindBUILD || !s.isBazelDialect(path) {
			return "", ""
		}
		return root, pkg
	}
	return "", ""
}

// An unsaved competing BUILD file or policy can disagree with Resolve.
// Document versions only protect edits against changes to the same URI.
func (s *Server) uniqueBuildOverlay(root, path string, doc *Document) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.documents[doc.URI] != doc || len(s.openURIs[path]) != 1 {
		return false
	}
	for other := range s.openURIs {
		if other == path {
			continue
		}
		dir, name := filepath.Dir(other), rewriteInputName(other)
		if strings.EqualFold(dir, filepath.Dir(path)) && (name == "BUILD" || name == "BUILD.bazel") {
			return false
		}
		if strings.EqualFold(dir, root) {
			// An open root marker only confirms the same boundary. REPO.bazel
			// and .bazelignore can also change package exclusions.
			switch name {
			case "MODULE.bazel", "WORKSPACE", "WORKSPACE.bazel":
				continue
			case ".bazelignore", "REPO.bazel":
				return false
			}
		}
		if isConfigOrMarker(name) {
			for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
				if strings.EqualFold(parent, dir) {
					return false
				}
				if strings.EqualFold(parent, root) || filepath.Dir(parent) == parent {
					break
				}
			}
		}
	}
	return true
}

// Treat alternate casing as a possible conflict, even for an unsaved
// buffer with no disk identity yet. This can suppress an action on a
// case-sensitive volume, but never selects a new target.
func rewriteInputName(path string) string {
	name := filepath.Base(path)
	for _, input := range [...]string{"BUILD", "BUILD.bazel", "MODULE.bazel", "WORKSPACE", "WORKSPACE.bazel", ".bazelignore", "REPO.bazel"} {
		if strings.EqualFold(name, input) {
			return input
		}
	}
	if lower := strings.ToLower(name); isConfigOrMarker(lower) {
		return lower
	}
	return name
}

// An editor can change these inputs without changing the target buffer.
func affectsRewrite(path string) bool {
	name := rewriteInputName(path)
	return name == "BUILD" || name == "BUILD.bazel" || name == ".bazelignore" || isConfigOrMarker(name)
}

func localEditPath(uri string, folder bool) string {
	u, err := url.Parse(uri)
	if err != nil || !strings.HasPrefix(uri, "file://") || u.User != nil || (u.Host != "" && u.Host != "localhost") ||
		u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	path := uriToPath(uri)
	if folder && path != filepath.Clean(path) {
		path = strings.TrimSuffix(path, string(filepath.Separator))
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return ""
	}
	return path
}
