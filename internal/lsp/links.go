package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/resolver"
	"github.com/bazelbuild/buildtools/build"
)

// handleDocumentLink returns document links for load() statements.
func (s *Server) handleDocumentLink(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.DocumentLinkParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	s.mu.RLock()
	doc, ok := s.documents[p.TextDocument.Uri]
	rootURI := string(s.rootURI)
	s.mu.RUnlock()
	if !ok {
		return []protocol.DocumentLink{}, nil
	}

	path := uriToPath(p.TextDocument.Uri)
	file, err := doc.parse(path, filekind.KindStarlark)
	if err != nil {
		return []protocol.DocumentLink{}, nil
	}

	var links []protocol.DocumentLink
	for _, stmt := range file.Stmt {
		load, ok := stmt.(*build.LoadStmt)
		if !ok {
			continue
		}

		// Resolve the load path
		targetPath := resolveLoadPath(load.Module.Value, path, rootURI)
		if targetPath == "" {
			continue
		}

		// Get the range of the module string
		start, end := load.Module.Span()
		targetURI := pathToURI(targetPath)

		links = append(links, protocol.DocumentLink{
			Range: protocol.Range{
				Start: protocol.Position{
					Line:      uint32(start.Line - 1),
					Character: uint32(runeColToUTF16(lineOf(doc.Content, start.Line-1), start.LineRune-1)),
				},
				End: protocol.Position{
					Line:      uint32(end.Line - 1),
					Character: uint32(runeColToUTF16(lineOf(doc.Content, end.Line-1), end.LineRune-1)),
				},
			},
			Target: targetURI,
		})
	}

	return links, nil
}

// resolveLoadPath resolves a Starlark load path to an absolute file path.
// Returns empty string if the path cannot be resolved (e.g., external repos).
func resolveLoadPath(module, fromPath, workspaceRoot string) string {
	if strings.HasPrefix(module, "@@//") {
		module = strings.TrimPrefix(module, "@@")
	}
	if strings.HasPrefix(module, "@//") {
		module = strings.TrimPrefix(module, "@")
	}
	// External repo - cannot resolve locally
	if strings.HasPrefix(module, "@") {
		return ""
	}

	// Strip file:// prefix from workspace root
	workspaceRoot = uriToPath(workspaceRoot)
	if workspaceRoot == "" {
		workspaceRoot = filepath.Dir(fromPath)
	}

	var target string
	if strings.HasPrefix(module, "//") {
		rel := strings.TrimPrefix(module, "//")
		if i := strings.IndexByte(rel, ':'); i >= 0 {
			if rel[i+1:] == "" {
				return ""
			}
			target = filepath.Join(workspaceRoot, rel[:i], rel[i+1:])
		} else {
			target = filepath.Join(workspaceRoot, rel)
		}
	} else if strings.HasPrefix(module, ":") {
		if len(module) == 1 {
			return ""
		}
		target = filepath.Join(resolver.PackageDir(workspaceRoot, fromPath, nil), module[1:])
	} else {
		if module == "" {
			return ""
		}
		target = filepath.Join(filepath.Dir(fromPath), module)
	}
	if !withinWorkspace(workspaceRoot, target) {
		return ""
	}
	if info, err := os.Stat(target); err == nil && info.IsDir() {
		return ""
	}
	return target
}

// resolvedExistingPrefix resolves symlinks in the longest existing prefix,
// allowing links to files that have not yet been created.
func resolvedExistingPrefix(name string) (string, error) {
	name, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	var suffix []string
	for {
		if _, err := os.Lstat(name); err == nil {
			resolved, err := filepath.EvalSymlinks(name)
			if err != nil {
				return "", err
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(name)
		if parent == name {
			return "", os.ErrNotExist
		}
		suffix = append(suffix, filepath.Base(name))
		name = parent
	}
}

func withinWorkspace(root, target string) bool {
	realRoot, err := resolvedExistingPrefix(root)
	if err != nil {
		return false
	}
	realTarget, err := resolvedExistingPrefix(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}
