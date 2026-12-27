package lsp

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
	"github.com/bazel-contrib/buildtools/v10/build"
)

// macroWorkspaceSafe proves only that the observed workspace snapshot has no
// importer or escape of this macro. It cannot cover later edits or consumers
// outside the workspace. Any incomplete or ambiguous observation fails closed.
// That includes a load that reaches the macro only under another repository root.
func (s *Server) macroWorkspaceSafe(ctx context.Context, path string, file *build.File, target symbolTarget, doc *Document) bool {
	def, ok := target.scope.(*build.DefStmt)
	if !ok || !namedParam(def, target.name) || strings.HasPrefix(def.Name, "_") || filepath.Ext(path) != ".bzl" {
		return false
	}
	scan := scanLexical(file, func(n string) bool { return n == def.Name })
	if scan.counts[file][def.Name] != 1 || scan.binds[file][def.Name] != def {
		return false
	}
	safe := true
	treewalk.Walk(file, func(expr build.Expr, stack []build.Expr) {
		id, ok := expr.(*build.Ident)
		if !ok || id.Name != def.Name {
			return
		}
		// Reject even shadowed ambiguous uses. Parenthesized direct calls are safe.
		for i := len(stack) - 1; i >= 0; i-- {
			switch p := stack[i].(type) {
			case *build.ParenExpr:
				continue
			case *build.CallExpr:
				if unwrapParens(p.X) == id {
					return
				}
			}
			break
		}
		safe = false
	})
	if !safe {
		return false
	}
	workspace := s.ensureWorkspace()
	s.mu.RLock()
	folders := s.folderURIsLocked()
	docs := make(map[string]*Document, len(s.documents))
	for uri, d := range s.documents {
		docs[uri] = d
	}
	s.mu.RUnlock()
	if len(docs) > 256 {
		return false
	}
	// An importer in a folder that is not on disk would not be seen.
	for _, uri := range append(folders, doc.URI) {
		if !strings.HasPrefix(uri, "file://") {
			return false
		}
	}
	path = filepath.Clean(path)
	inGitMetadata := func(p string) bool {
		roots := workspace.containing(p)
		return len(roots) == 0 || slices.ContainsFunc(roots, func(root string) bool {
			rel, err := filepath.Rel(root, p)
			return err != nil || strings.EqualFold(strings.Split(filepath.ToSlash(rel), "/")[0], ".git")
		})
	}
	inWorkspace := func(p string) bool {
		return slices.ContainsFunc(workspace.containing(p), func(root string) bool { return withinWorkspace(root, p) })
	}
	if inGitMetadata(path) {
		return false
	}
	if !inWorkspace(path) || docs[doc.URI] != doc {
		return false
	}
	// Callers in the rest of the repository would not be seen.
	if s.repositoryAbove(path) != "" {
		return false
	}
	handles := make(map[string]*os.Root, len(workspace.roots))
	for _, root := range workspace.roots {
		rootInfo, err := os.Lstat(root)
		if err != nil || !filepath.IsAbs(root) || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
			return false
		}
		r, err := os.OpenRoot(root)
		if err != nil {
			return false
		}
		defer func() { _ = r.Close() }()
		handles[root] = r
	}
	// Include unsaved buffers, including new files not yet present on disk.
	open := make(map[string]*Document, len(docs))
	for uri, d := range docs {
		if !strings.HasPrefix(uri, "file://") {
			return false
		}
		p := filepath.Clean(uriToPath(uri))
		if !inWorkspace(p) || inGitMetadata(p) {
			return false
		}
		if _, exists := open[p]; exists {
			return false
		}
		open[p] = d
	}
	const maxEntries = 10000
	const maxFile = 2 << 20
	const maxTotal = 32 << 20
	type entry struct {
		path string
		info os.FileInfo
	}
	collect := func() ([]entry, bool) {
		var entries []entry
		walked := make(map[string]bool)
		visit := func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if walked[p] { // a folder inside another one
				return filepath.SkipDir
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(entries) >= maxEntries {
				return io.ErrShortBuffer
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return os.ErrInvalid
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return os.ErrInvalid
			}
			// A root's .git is metadata, outside the proof's documented source
			// boundary; never follow links into it or resolve loads to it.
			if filepath.Base(p) == ".git" && slices.Contains(workspace.roots, filepath.Dir(p)) {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if info.IsDir() {
				walked[p] = true
			}
			entries = append(entries, entry{p, info})
			return nil
		}
		for _, root := range workspace.roots {
			if err := filepath.WalkDir(root, visit); err != nil {
				return nil, false
			}
		}
		return entries, true
	}
	entries, ok := collect()
	if !ok {
		return false
	}
	seen := map[string]bool{}
	exists := make(map[string]bool, len(entries)+len(open))
	diskInfo := make(map[string]os.FileInfo, len(entries))
	for _, e := range entries {
		if e.info.Mode().IsRegular() {
			exists[e.path] = true
			diskInfo[e.path] = e.info
		}
	}
	// Reject ambiguous path spellings, including case variants and hard links.
	// This also prevents a differently spelled open buffer from being ignored.
	for p := range open {
		info, err := os.Stat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		for diskPath, disk := range diskInfo {
			if diskPath != p && os.SameFile(info, disk) {
				return false
			}
		}
	}
	for p := range open {
		exists[p] = true
	}
	total := 0
	check := func(p, content string) bool {
		total += len(content)
		if total > maxTotal {
			return false
		}
		if p == path && content != doc.Content {
			return false
		}
		// Any file can be used as a script by a generic Starlark consumer.
		// A load statement must contain this literal keyword, even if its
		// module or imported names use escapes.
		if p != path && !filekind.IsStarlarkFile(filepath.Base(p)) && !strings.Contains(content, "load") {
			return true
		}
		other := file
		if p != path {
			var err error
			// With a byte-order mark the first load would parse as a plain call.
			other, err = parseStarlarkFile(source.WithoutBOM([]byte(content)), p, classify(s.classifier, p).FileKind)
			if err != nil {
				return false
			}
		}
		for _, stmt := range other.Stmt {
			load, ok := stmt.(*build.LoadStmt)
			if !ok {
				continue
			}
			rules := s.loadRules(p)
			resolved := workspace.resolveLoad(load.Module.Value, p, rules)
			if resolved == "" || inGitMetadata(resolved) || !exists[filepath.Clean(resolved)] {
				return false
			}
			for _, from := range load.From {
				if from.Name == def.Name && loadMayReachWithSuffix(load.Module.Value, p, path, rules.loadSuffix) {
					return false
				}
			}
		}
		return true
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return false
		}
		if e.info.IsDir() {
			continue
		}
		seen[e.path] = true
		if d := open[e.path]; d != nil {
			if len(d.Content) > maxFile || !check(e.path, d.Content) {
				return false
			}
			continue
		}
		if e.info.Size() > maxFile {
			return false
		}
		root := workspace.containing(e.path)[0]
		rel, err := filepath.Rel(root, e.path)
		if err != nil {
			return false
		}
		f, err := handles[root].OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return false
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, e.info) {
			_ = f.Close()
			return false
		}
		data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
		closeErr := f.Close()
		if err != nil || closeErr != nil || len(data) > maxFile || !check(e.path, string(data)) {
			return false
		}
	}
	for p, d := range open {
		if !seen[p] {
			if len(d.Content) > maxFile || !check(p, d.Content) {
				return false
			}
		}
	}
	after, ok := collect()
	if !ok || len(after) != len(entries) {
		return false
	}
	for i, e := range entries {
		a := after[i]
		if e.path != a.path || !os.SameFile(e.info, a.info) || e.info.Size() != a.info.Size() || !e.info.ModTime().Equal(a.info.ModTime()) {
			return false
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if ctx.Err() != nil || s.workspace != workspace || len(s.documents) != len(docs) {
		return false
	}
	for uri, d := range docs {
		if s.documents[uri] != d {
			return false
		}
	}
	return true
}
