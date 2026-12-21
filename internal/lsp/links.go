package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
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

	markers := s.repositoryMarkers(path)
	var links []protocol.DocumentLink
	for _, stmt := range file.Stmt {
		load, ok := stmt.(*build.LoadStmt)
		if !ok {
			continue
		}

		// Resolve the load path
		targetPath := resolveLoadPath(load.Module.Value, path, rootURI, markers...)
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

// repositoryMarkers returns the names of files that mark a repository root for
// the host of the file at path.
func (s *Server) repositoryMarkers(path string) []string {
	provider, ok := s.builtins.(builtins.RepositoryProvider)
	if !ok {
		return nil
	}
	return provider.RepositoryMarkers(classify(s.classifier, path).Dialect)
}

// repositoryRoot returns the nearest directory at or above the file that holds
// a marker, or workspaceRoot when there is none. The nearest marker can be
// above workspaceRoot when the client opened a subdirectory of a repository.
func repositoryRoot(fromPath, workspaceRoot string, markers []string) string {
	if len(markers) == 0 || !filepath.IsAbs(fromPath) {
		return workspaceRoot
	}
	for dir := filepath.Dir(fromPath); ; dir = filepath.Dir(dir) {
		for _, name := range markers {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
				return dir
			}
		}
		if dir == filepath.Dir(dir) {
			return workspaceRoot
		}
	}
}

// repositoryAbove returns the root of the repository that holds the file at
// path when it lies above workspaceRoot, and "" otherwise. Files of that
// repository outside workspaceRoot are not visible to the server.
func (s *Server) repositoryAbove(path, workspaceRoot string) string {
	workspaceRoot = uriToPath(workspaceRoot)
	if workspaceRoot == "" {
		return ""
	}
	root := repositoryRoot(path, workspaceRoot, s.repositoryMarkers(path))
	if rel, err := filepath.Rel(workspaceRoot, root); err == nil && filepath.IsLocal(rel) {
		return ""
	}
	return root
}

// splitLoadPath splits a load path into its anchor and the file path below it.
// The anchor is "//" for a repository root, ":" for a package, or "" for the
// directory of the importing file. The file path is empty when the load path
// names no file or belongs to an external repository.
func splitLoadPath(module string) (anchor, file string) {
	if strings.HasPrefix(module, "@@//") {
		module = strings.TrimPrefix(module, "@@")
	}
	if strings.HasPrefix(module, "@//") {
		module = strings.TrimPrefix(module, "@")
	}
	// External repo - cannot resolve locally
	if strings.HasPrefix(module, "@") {
		return "", ""
	}
	if rel, ok := strings.CutPrefix(module, "//"); ok {
		if pkg, name, ok := strings.Cut(rel, ":"); ok {
			if name == "" {
				return "//", ""
			}
			rel = filepath.Join(pkg, name)
		}
		return "//", rel
	}
	if rel, ok := strings.CutPrefix(module, ":"); ok {
		return ":", rel
	}
	return "", module
}

// resolveLoadPath resolves a Starlark load path to an absolute file path.
// Labels are relative to the nearest repository root named by markers. The
// result is always inside workspaceRoot. Returns empty string if the path
// cannot be resolved (e.g., external repos).
func resolveLoadPath(module, fromPath, workspaceRoot string, markers ...string) string {
	anchor, file := splitLoadPath(module)
	if file == "" {
		return ""
	}

	// Strip file:// prefix from workspace root
	workspaceRoot = uriToPath(workspaceRoot)
	if workspaceRoot == "" {
		workspaceRoot = filepath.Dir(fromPath)
	}

	base := filepath.Dir(fromPath)
	switch anchor {
	case "//":
		base = repositoryRoot(fromPath, workspaceRoot, markers)
	case ":":
		base = resolver.PackageDir(repositoryRoot(fromPath, workspaceRoot, markers), fromPath, nil)
	}
	target := filepath.Join(base, file)
	// A marker above the opened folder may belong to something else, such as
	// a stray file in the home directory. Then the opened folder is the root.
	if rel, err := filepath.Rel(workspaceRoot, base); anchor == "//" && (err != nil || !filepath.IsLocal(rel)) {
		if _, err := os.Stat(target); err != nil {
			target = filepath.Join(workspaceRoot, file)
			if _, err := os.Stat(target); err != nil {
				return ""
			}
		}
	}
	if !withinWorkspace(workspaceRoot, target) {
		return ""
	}
	if info, err := os.Stat(target); err == nil && info.IsDir() {
		return ""
	}
	return target
}

// loadMayReach reports whether any choice of repository root or package makes
// the load path name target. Which root applies depends on where the host runs
// and on boundaries the server may not know, so a label is tried against every
// directory at or above the importing file. A repository label can also name a
// repository elsewhere: @// is the main repository, and a build file can be
// used for another directory. So any target whose path ends in the label's path
// counts. Use this to rule a reference out, not to navigate.
func loadMayReach(module, fromPath, target string) bool {
	anchor, file := splitLoadPath(module)
	if file == "" {
		return false
	}
	if anchor == "//" && hasPathSuffix(target, file) {
		return true
	}
	for dir := filepath.Dir(fromPath); ; dir = filepath.Dir(dir) {
		if mayBeSameFile(filepath.Join(dir, file), target) {
			return true
		}
		if anchor == "" || dir == filepath.Dir(dir) {
			return false
		}
	}
}

// hasPathSuffix reports whether path ends in the elements of suffix, ignoring
// case.
func hasPathSuffix(path, suffix string) bool {
	const sep = string(filepath.Separator)
	elems := strings.Split(filepath.Clean(path), sep)
	tail := strings.Split(filepath.Clean(suffix), sep)
	return len(tail) <= len(elems) && slices.EqualFunc(elems[len(elems)-len(tail):], tail, strings.EqualFold)
}

// mayBeSameFile also accepts spellings that name one file on a file system
// that ignores case or Unicode normalization.
func mayBeSameFile(a, b string) bool {
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	infoA, err := os.Stat(a)
	if err != nil {
		return false
	}
	infoB, err := os.Stat(b)
	return err == nil && os.SameFile(infoA, infoB)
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
