package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
	"github.com/albertocavalcante/sky/internal/starlark/resolver"
	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"
)

// modulePath is a string in a document that names another module.
type modulePath struct {
	name string
	at   protocol.Range
}

func (m modulePath) contains(pos protocol.Position) bool {
	return pos != m.at.End && rangesIntersect(m.at, protocol.Range{Start: pos, End: pos})
}

// loadPaths returns the strings of load() in a file.
func loadPaths(file *build.File, lines *lineIndex) []modulePath {
	var paths []modulePath
	for _, stmt := range file.Stmt {
		if load, ok := stmt.(*build.LoadStmt); ok {
			paths = append(paths, modulePath{load.Module.Value, definitionRange(lines, load.Module)})
		}
	}
	return paths
}

// calledPaths returns the first arguments of the functions that the dialect of a document
// lists in load_functions. It also reads a document with a syntax error elsewhere.
func (s *Server) calledPaths(doc *Document, path string) []modulePath {
	d, ok := s.definedDialect(path)
	if !ok || len(d.names.LoadFunctions) == 0 {
		return nil
	}
	parsed := doc.syntaxTree()
	if !parsed.ok {
		return nil
	}
	var paths []modulePath
	var model *hir.Model // built for the first path only
	for _, node := range parsed.tree.SyntaxTree().Walk() {
		if node.Kind() != syntax.KindCallExpr {
			continue
		}
		expr, _ := ast.AsExpression(node)
		call, ok := expr.AsCall()
		if !ok {
			continue
		}
		callee, ok := call.Callee()
		if !ok || callee.Kind() != syntax.KindIdentifierExpr {
			continue
		}
		name, ok := callee.Node().FirstToken()
		if !ok || !slices.Contains(d.names.LoadFunctions, name.Text()) {
			continue
		}
		args := call.ArgumentNodes()
		if len(args) == 0 || args[0].IsNamed() || args[0].IsStarArg() || args[0].IsKwargs() {
			continue
		}
		value, ok := args[0].Value()
		if !ok || value.Kind() != syntax.KindLiteralExpr {
			continue
		}
		token, ok := value.Node().FirstToken()
		if !ok || token.Kind() != syntax.KindString {
			continue
		}
		module, ok := syntax.Unquote(token.Text())
		if !ok {
			continue
		}
		// A file can have its own function with this name.
		if model == nil {
			model = doc.semanticModel(s.hostFor(doc.URI))
		}
		if sym, ok := model.SymbolAt(name.Span()); ok && sym.Kind != hir.SymbolBuiltin {
			continue
		}
		lines, span := doc.lineIndex(), token.Span()
		paths = append(paths, modulePath{module, protocol.Range{
			Start: lines.position(span.Start + parsed.bom),
			End:   lines.position(span.End + parsed.bom),
		}})
	}
	return paths
}

// handleDocumentLink returns document links for load() statements and the functions of a
// dialect that run another module.
func (s *Server) handleDocumentLink(ctx context.Context, params json.RawMessage, snap *definitionSnapshot) (any, error) {
	var p protocol.DocumentLinkParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, err
	}

	if snap == nil {
		s.ensureWorkspace()
		snap = s.captureDefinition(p.TextDocument.Uri)
	}
	doc := snap.caller
	if doc == nil {
		return []protocol.DocumentLink{}, nil
	}

	path := uriToPath(p.TextDocument.Uri)
	file, err := doc.parse(path, classify(s.classifier, path).FileKind)
	if err != nil {
		return []protocol.DocumentLink{}, nil
	}

	rules := s.loadRules(path)
	workspace := snap.workspace
	var links []protocol.DocumentLink
	for _, modulePath := range append(loadPaths(file, doc.lineIndex()), s.calledPaths(doc, path)...) {
		module := modulePath.name
		var targetURI string
		if inAnotherRepository(module) {
			_, uri, err := s.mappedTarget(module, path, snap)
			if err != nil {
				return nil, err
			}
			targetURI = uri
		} else if target := workspace.resolveLoad(module, path, rules); target != "" {
			targetURI = pathToURI(target)
		}
		if targetURI == "" {
			continue
		}
		links = append(links, protocol.DocumentLink{Range: modulePath.at, Target: targetURI})
	}

	return links, nil
}

// mappedTarget resolves explicit host mappings only for read-only navigation.
// Rename must keep treating such imports as unproven until the workspace edit
// proof understands the same mappings.
func (s *Server) mappedTarget(module, path string, snap *definitionSnapshot) (source, uri string, err error) {
	provider, ok := s.builtins.(builtins.MappedLoadProvider)
	if !ok || snap.workspace == nil {
		return "", "", nil
	}
	roots := snap.workspace.containing(path)
	if len(roots) == 0 {
		return "", "", nil
	}
	root := roots[0]
	if !snap.mapped {
		snap.mapped = true
		snap.lookup = provider.MappedLoads(classify(s.classifier, path).Dialect, root, path)
	}
	if snap.lookup == nil {
		return "", "", nil
	}
	source = snap.lookup(module)
	if _, ok := mappedRelative(root, source); !ok {
		return "", "", nil
	}
	doc, unique := loadTarget(snap.documents, source)
	if !unique {
		return "", "", nil
	}
	if doc != nil {
		uri = doc.URI
	} else {
		if checkModuleFile(root, source) != nil {
			return "", "", nil
		}
		uri = pathToURI(source)
	}
	if s.targetChanged(source, snap, doc, unique) {
		return "", "", &ResponseError{Code: CodeContentModified, Message: "loaded document changed during navigation"}
	}
	return source, uri, nil
}

// A link can redirect a label into a different mapped root, even inside
// the workspace. Only accept the literal path beneath the real folder.
func mappedRelative(root, source string) (string, bool) {
	rel, err := filepath.Rel(root, source)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", false
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	realSource, err := resolvedExistingPrefix(source)
	return rel, err == nil && realSource == filepath.Join(realRoot, rel)
}

// loadRules is what the host of a file decides about load paths.
type loadRules struct {
	markers      []string // files that mark a repository root
	packageFiles []string // files that mark a package
	loadSuffix   string   // optional suffix appended to load paths without it
}

func (s *Server) loadRules(path string) loadRules {
	return loadRules{
		markers:      s.repositoryMarkers(path),
		packageFiles: s.packageFiles(path),
		loadSuffix:   s.loadSuffix(path),
	}
}

// loadSuffix returns the file suffix that the host appends to load() module
// paths when omitted, or "" when the host resolves load paths verbatim.
func (s *Server) loadSuffix(path string) string {
	if d, ok := s.definedDialect(path); ok {
		return d.names.LoadSuffix
	}
	return ""
}

// repositoryMarkers returns the names of files that mark a repository root for
// the host of the file at path.
func (s *Server) repositoryMarkers(path string) []string {
	if d, ok := s.definedDialect(path); ok {
		return d.names.RootFiles
	}
	provider, ok := s.builtins.(builtins.RepositoryProvider)
	if !ok {
		return nil
	}
	return provider.RepositoryMarkers(classify(s.classifier, path).Dialect)
}

// packageFiles returns the names of files that mark a package for the host of the file at
// path.
func (s *Server) packageFiles(path string) []string {
	dialect := classify(s.classifier, path).Dialect
	if provider, ok := s.builtins.(builtins.PackageProvider); ok {
		return provider.PackageFiles(dialect)
	}
	return repository.PackageFiles("")
}

// repositoryRoot returns the nearest directory at or above the file that holds
// a marker, or workspaceRoot when there is none. The nearest marker can be
// above workspaceRoot when the client opened a subdirectory of a repository.
func repositoryRoot(fromPath, workspaceRoot string, markers []string) string {
	if root := resolver.RepositoryRoot(fromPath, markers, nil); root != "" {
		return root
	}
	return workspaceRoot
}

// repositoryAbove returns the root of the repository that holds the file at
// path when no open folder contains it, and "" otherwise. Files of that
// repository outside the open folders are not visible to the server.
func (s *Server) repositoryAbove(path string) string {
	workspace := s.ensureWorkspace()
	if workspace == nil {
		return ""
	}
	root := repositoryRoot(path, workspace.rootsFor(path)[0], s.repositoryMarkers(path))
	if len(workspace.containing(root)) > 0 {
		return ""
	}
	return root
}

// inAnotherRepository reports whether a load path names a repository: "@repo//", "ext://"
// for an extension, or "cell//" of a Buck2 label. "@//" and "@@//" are the main repository. A
// path can have "//", but no ":".
func inAnotherRepository(module string) bool {
	if strings.HasPrefix(module, "@") {
		return !strings.HasPrefix(module, "@//") && !strings.HasPrefix(module, "@@//")
	}
	before, _, found := strings.Cut(module, "//")
	return found && before != "" && strings.Contains(module, ":") && !strings.HasPrefix(module, ":")
}

// splitLoadPath splits a load path into its anchor and the file path below it.
// The anchor is "//" for a repository root, ":" for a package, or "" for the
// directory of the importing file. The file path is empty when the load path
// names no file or belongs to an external repository.
func splitLoadPath(module string) (anchor, file string) {
	// External repo - cannot resolve locally
	if inAnotherRepository(module) {
		return "", ""
	}
	if strings.HasPrefix(module, "@@//") {
		module = strings.TrimPrefix(module, "@@")
	}
	if strings.HasPrefix(module, "@//") {
		module = strings.TrimPrefix(module, "@")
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
// Labels are relative to the repository root or the package that rules name. The
// result is always inside workspaceRoot. Returns empty string if the path
// cannot be resolved (e.g., external repos).
func resolveLoadPath(module, fromPath, workspaceRoot string, rules loadRules) string {
	anchor, file := splitLoadPath(module)
	if file == "" {
		return ""
	}
	if rules.loadSuffix != "" && !strings.HasSuffix(file, rules.loadSuffix) {
		file += rules.loadSuffix
	}

	// Strip file:// prefix from workspace root
	workspaceRoot = uriToPath(workspaceRoot)
	if workspaceRoot == "" {
		workspaceRoot = filepath.Dir(fromPath)
	}

	base := filepath.Dir(fromPath)
	switch anchor {
	case "//":
		base = repositoryRoot(fromPath, workspaceRoot, rules.markers)
	case ":":
		root := repositoryRoot(fromPath, workspaceRoot, rules.markers)
		base = resolver.PackageDir(root, fromPath, rules.packageFiles, nil)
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
	return loadMayReachWithSuffix(module, fromPath, target, "")
}

func loadMayReachWithSuffix(module, fromPath, target, suffix string) bool {
	anchor, file := splitLoadPath(module)
	if file == "" {
		return false
	}
	if suffix != "" && !strings.HasSuffix(file, suffix) {
		file += suffix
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

// confinement answers withinWorkspace for many files, and resolves the links of each
// directory once. It is for one request, because links can change, and safe for
// concurrent use.
type confinement struct {
	mu       sync.Mutex
	resolved map[string]string
}

func (c *confinement) within(root, target string) bool {
	// Only the directories of a file can have links then.
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return withinWorkspace(root, target)
	}
	realRoot, err := c.resolve(root)
	if err != nil {
		return false
	}
	realDir, err := c.resolve(filepath.Dir(target))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realRoot, filepath.Join(realDir, filepath.Base(target)))
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

func (c *confinement) resolve(dir string) (string, error) {
	c.mu.Lock()
	resolved, ok := c.resolved[dir]
	c.mu.Unlock()
	if ok {
		return resolved, nil
	}
	resolved, err := resolvedExistingPrefix(dir)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.resolved == nil {
		c.resolved = make(map[string]string)
	}
	c.resolved[dir] = resolved
	return resolved, nil
}
