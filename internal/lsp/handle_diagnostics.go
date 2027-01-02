package lsp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/dedupe"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
	"github.com/albertocavalcante/sky/internal/starlark/workspacecheck"
)

type checkerKey struct {
	dialect string
	kind    filekind.Kind
	test    bool   // the file gets the names skytest binds
	config  bool   // the file gets the names of sky's config files
	shebang string // host inferred from a leading #! line, if any
	guessed bool   // the dialect is only a guess
}

// checkerFor caches immutable checkers by classified environment.
func (s *Server) checkerFor(path string) *checker.Checker {
	return s.checkerForSource(path, nil)
}

// checkerForSource caches immutable checkers by classified environment,
// including any host inferred from a leading #! shebang in src.
func (s *Server) checkerForSource(path string, src []byte) *checker.Checker {
	if d, ok := s.definedDialect(path); ok {
		// Not cached: another project can have another dialect with this name.
		return checker.New(checker.OptionsFor(d, d.name, filekind.KindStarlark))
	}
	class := classify(s.classifier, path)
	testEnv, isTest := predeclared.Skytest(path)
	configEnv, isConfig := predeclared.SkyConfig(path)
	shebangEnv, shebangHost, _ := predeclared.ShebangFor(path, class, src)
	key := checkerKey{dialect: class.Dialect, kind: class.FileKind, test: isTest, config: isConfig, shebang: shebangHost, guessed: class.Unsure}
	s.checkerMu.Lock()
	defer s.checkerMu.Unlock()
	if existing := s.checkers[key]; existing != nil {
		return existing
	}
	env, _ := s.builtins.(builtins.EnvironmentProvider)
	opts := checker.OptionsFor(env, class.Dialect, class.FileKind).
		WithEnvironment(testEnv).
		WithEnvironment(configEnv).
		WithEnvironment(shebangEnv)
	if class.Unsure {
		opts = opts.ForGuessedHost()
	}
	result := checker.New(opts)
	if s.checkers == nil {
		s.checkers = make(map[checkerKey]*checker.Checker)
	}
	s.checkers[key] = result
	return result
}

// diagnosticJob is tied to an immutable document snapshot.
type diagnosticJob struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *Server) cancelAllDiagnosticsLocked() {
	for uri, job := range s.diagnosticJobs {
		job.cancel()
		delete(s.diagnosticJobs, uri)
	}
}

// fileResult holds the diagnostics of a document that do not depend on other open
// documents. It is immutable.
type fileResult struct {
	doc         *Document
	config      checkConfig
	findings    []linter.Finding
	checks      []checker.Diagnostic
	indentation []protocol.Diagnostic
}

// checkConfig identifies the configuration that applies to a file.
type checkConfig struct {
	linter   *linter.Driver
	dialects *choice.Classifier // or nil
	dialect  string
	kind     filekind.Kind
	unsure   bool
}

// checkConfigFor looks the configuration up on disk, because not every editor
// reports a change of it. It tells the user about a problem with it.
func (s *Server) checkConfigFor(ctx context.Context, path string) checkConfig {
	config := checkConfig{linter: s.lintDriverFor(ctx, path)}
	if s.dialects != nil {
		config.dialects = s.dialects.stored(filepath.Dir(path)).Classifier
	}
	// Files such as .buckconfig decide this too. lintDriverFor looks for them again.
	class := classify(s.classifier, path)
	config.dialect, config.kind, config.unsure = class.Dialect, class.FileKind, class.Unsure
	return config
}

// scheduleDiagnosticsLocked replaces pending work for this URI. The caller
// holds s.mu; publication uses the same lock to preserve notification order.
func (s *Server) scheduleDiagnosticsLocked(parent context.Context, doc *Document) {
	// Forget the result now: a recheck that replaces this job must not use it.
	delete(s.fileResults, doc.URI)
	s.recheckLocked(parent, doc)
}

// recheckLocked is scheduleDiagnosticsLocked for when only another open document
// changed. It keeps what is known about doc itself.
func (s *Server) recheckLocked(parent context.Context, doc *Document) {
	if previous := s.diagnosticJobs[doc.URI]; previous != nil {
		previous.cancel()
		delete(s.diagnosticJobs, doc.URI)
	}
	if s.shutdown || s.exited || s.getConn() == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	job := &diagnosticJob{cancel: cancel, done: make(chan struct{})}
	s.diagnosticJobs[doc.URI] = job
	delay := s.diagnosticDelay
	analyze := s.diagnosticAnalyzer
	result := s.fileResults[doc.URI] // of doc: a new version is always scheduled
	go func() {
		defer func() {
			if value := recover(); value != nil {
				s.logger.Printf("panic computing diagnostics: %v", value)
			}
		}()
		defer close(job.done)
		defer cancel()
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return
			}
		}
		select {
		case s.diagnosticSlots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-s.diagnosticSlots }()
		if ctx.Err() != nil {
			return
		}
		var diagnostics []protocol.Diagnostic
		if analyze != nil {
			diagnostics = analyze(ctx, doc.URI, doc.Content)
		} else {
			if result == nil || result.config != s.checkConfigFor(ctx, uriToPath(doc.URI)) {
				result = s.checkFile(ctx, doc)
			}
			diagnostics = s.withWorkspaceDiagnostics(ctx, result)
		}
		if ctx.Err() != nil {
			return
		}
		if diagnostics == nil {
			diagnostics = []protocol.Diagnostic{}
		}
		conn := s.getConn()
		if conn == nil {
			return
		}
		version := doc.Version
		// Pointer preserves version 0, which the generated omitempty field drops.
		params := struct {
			URI         string                `json:"uri"`
			Version     *int32                `json:"version,omitempty"`
			Diagnostics []protocol.Diagnostic `json:"diagnostics"`
		}{doc.URI, &version, diagnostics}
		body, err := marshalNotification("textDocument/publishDiagnostics", params)
		if err != nil {
			s.logger.Printf("failed to marshal diagnostics: %v", err)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		stale := ctx.Err() != nil ||
			s.shutdown ||
			s.exited ||
			s.documents[doc.URI] != doc ||
			s.diagnosticJobs[doc.URI] != job ||
			s.getConn() != conn
		if stale {
			return
		}
		if result != nil {
			s.fileResults[doc.URI] = result
		}
		conn.enqueue(body)
	}()
}

// computeDiagnostics performs CPU-heavy work without holding the server lock.
func (s *Server) computeDiagnostics(ctx context.Context, uri, content string) []protocol.Diagnostic {
	return s.withWorkspaceDiagnostics(ctx, s.checkFile(ctx, &Document{URI: uri, Content: content}))
}

// checkFile checks a document by itself. The result is incomplete if ctx ended.
func (s *Server) checkFile(ctx context.Context, doc *Document) *fileResult {
	uri, content := doc.URI, doc.Content
	path := uriToPath(uri)
	result := &fileResult{doc: doc, config: s.checkConfigFor(ctx, path)}

	// Run linter on the in-memory buffer (see lintBufferContext)
	findings, err := s.lintBufferContext(ctx, path, content)
	if err != nil && ctx.Err() == nil {
		var unsupported *parsecompat.UnsupportedError
		if errors.As(err, &unsupported) {
			findings = []linter.Finding{{
				Severity: linter.SeverityWarning, Rule: "unsupported-syntax", Message: unsupported.Error(),
				Line: unsupported.Line, Column: unsupported.Column, EndLine: unsupported.Line, EndColumn: unsupported.EndColumn,
			}}
		} else {
			s.logger.Printf("linter error: %v", err)
		}
	}

	result.findings = findings

	if ctx.Err() != nil {
		return result
	}

	// Run semantic checker (uses content from memory)
	src := []byte(content)
	checkerDiags, err := s.checkerForSource(path, src).CheckFile(path, src)
	if err != nil {
		s.logger.Printf("checker error: %v", err)
		checkerDiags = nil
	} else if tree := doc.syntaxTree().tree; len(tree.Diagnostics()) == 0 && ctx.Err() == nil {
		checkerDiags, err = s.typesOf(doc).AddCheck(ctx, path, src, checkerDiags)
		if err != nil {
			return result // ctx ended
		}
	}
	result.checks = checkerDiags
	result.indentation = s.indentationDiagnostics(uri, content)
	return result
}

// withWorkspaceDiagnostics returns all diagnostics of a document that was checked
// by itself. They depend on the open documents and files that it loads.
func (s *Server) withWorkspaceDiagnostics(ctx context.Context, result *fileResult) []protocol.Diagnostic {
	if ctx.Err() != nil {
		return nil
	}
	uri, content := result.doc.URI, result.doc.Content
	path := uriToPath(uri)
	findings, checkerDiags := result.findings, result.checks

	// Other dialects have no cross-file checks.
	if s.wsChecker != nil && strings.HasPrefix(uri, "file://") && s.isBazelDialect(path) {
		checkerDiags = s.wsChecker.WithoutPreludeNames(path, checkerDiags)
		if wsDiags := s.wsChecker.CheckFile(path, []byte(content)); len(wsDiags) > 0 {
			checkerDiags = workspacecheck.Merge(checkerDiags, wsDiags)
		}
	} else if s.wsChecker != nil && strings.HasPrefix(uri, "file://") && s.isBuckDialect(path) {
		checkerDiags = workspacecheck.Merge(checkerDiags, s.wsChecker.CheckBuckFile(path, []byte(content)))
	}

	if ctx.Err() != nil {
		return nil
	}

	checkerDiags, findings = dedupe.Merge(checkerDiags, findings)
	lines := newLineIndex(content)
	var diagnostics []protocol.Diagnostic
	for _, f := range findings {
		diagnostics = append(diagnostics, lintFindingToDiagnosticIn(lines, f))
	}
	for _, d := range checkerDiags {
		diagnostics = append(diagnostics, checkerDiagnosticToLSPIn(lines, d))
	}
	diagnostics = append(diagnostics, result.indentation...)
	sortDiagnostics(diagnostics)

	return diagnostics
}

// isBazelDialect reports whether path resolves to the built-in Bazel dialect
// (excluding user-defined custom dialects, Buck2, and plain Starlark).
func (s *Server) isBazelDialect(path string) bool {
	return s.isBuiltinDialect(path, "bazel")
}

// isBuckDialect reports whether path resolves to the built-in Buck2 dialect.
func (s *Server) isBuckDialect(path string) bool {
	return s.isBuiltinDialect(path, "buck2")
}

func (s *Server) isBuiltinDialect(path, dialect string) bool {
	if _, ok := s.definedDialect(path); ok {
		return false
	}
	return classify(s.classifier, path).Dialect == dialect
}

// buckLoads resolves loads in the Buck2 file at path, in the nearest open folder.
func (s *Server) buckLoads(path string) func(module string) string {
	provider, ok := s.builtins.(builtins.CellLoadProvider)
	workspace := s.ensureWorkspace()
	if !ok || workspace == nil {
		return nil
	}
	roots := workspace.containing(path)
	if len(roots) == 0 {
		return nil
	}
	return provider.CellLoads("buck2", roots[0], path)
}

// workspaceCheckReadFile reads path from open editor buffers first, falling
// back to regular files on disk. It never holds s.mu during filesystem I/O.
func (s *Server) workspaceCheckReadFile(path string) ([]byte, error) {
	if data, ok := s.openDocumentBytes(path); ok {
		return data, nil
	}
	return filekind.ReadRegularFile(path)
}

func (s *Server) openDocumentBytes(path string) ([]byte, bool) {
	doc := s.openDocument(path)
	if doc == nil {
		return nil, false
	}
	return []byte(doc.Content), true
}

func (s *Server) hasOpenDocument(path string) bool {
	return s.openDocument(path) != nil
}

// openDocument returns the open document of a path, or nil if there is none or
// more than one. Unlike loadTarget it does not look at every document, because a
// workspace check asks for many paths.
func (s *Server) openDocument(path string) *Document {
	s.mu.RLock()
	defer s.mu.RUnlock()
	uris := s.openURIs[filepath.Clean(path)]
	if len(uris) != 1 {
		return nil
	}
	return s.documents[uris[0]]
}

func (s *Server) addOpenURILocked(uri string) {
	path := filepath.Clean(uriToPath(uri))
	if !slices.Contains(s.openURIs[path], uri) {
		s.openURIs[path] = append(s.openURIs[path], uri)
	}
}

func (s *Server) removeOpenURILocked(uri string) {
	path := filepath.Clean(uriToPath(uri))
	uris := slices.DeleteFunc(s.openURIs[path], func(open string) bool { return open == uri })
	if len(uris) == 0 {
		delete(s.openURIs, path)
		return
	}
	s.openURIs[path] = uris
}

// isWorkspaceFile reports whether changes to path can affect workspacecheck results
// for other files.
func isWorkspaceFile(path string) bool {
	base := filepath.Base(path)
	return strings.HasSuffix(base, ".bzl") ||
		strings.HasSuffix(base, ".scl") ||
		base == "BUILD" ||
		base == "BUILD.bazel" ||
		strings.HasSuffix(base, "MODULE.bazel") ||
		base == "WORKSPACE" ||
		base == "WORKSPACE.bazel" ||
		base == "prelude_bazel" ||
		base == ".bazelignore" ||
		base == ".buckroot" ||
		strings.HasPrefix(base, ".buckconfig")
}

// onlyExistenceMatters reports whether other files depend on the file at path only
// by whether it exists. It marks a package or a repository.
func onlyExistenceMatters(path string) bool {
	switch filepath.Base(path) {
	case "BUILD", "BUILD.bazel", "WORKSPACE", "WORKSPACE.bazel":
		return true
	}
	return false
}

func (s *Server) invalidateWorkspaceLocked(uri string) {
	path := filepath.Clean(uriToPath(uri))
	if affectsRewrite(path) {
		s.rewriteRevision++
	}
	if s.wsChecker != nil && strings.HasPrefix(uri, "file://") {
		s.wsChecker.Invalidate(path)
	}
}

func (s *Server) invalidateWatchedWorkspaceCheck(params json.RawMessage) bool {
	if s.wsChecker == nil {
		return false
	}
	const deleted = 3 // LSP FileChangeType.Deleted
	var p struct {
		Changes []struct {
			URI  string `json:"uri"`
			Type int    `json:"type"`
		} `json:"changes"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.Changes) == 0 {
		return false
	}
	var paths []string
	resetAll := false
	relevant := false
	for _, change := range p.Changes {
		if !strings.HasPrefix(change.URI, "file://") {
			continue
		}
		path := filepath.Clean(uriToPath(change.URI))
		paths = append(paths, path)
		if isWorkspaceFile(path) {
			relevant = true
		} else if change.Type == deleted && filepath.Ext(filepath.Base(path)) == "" {
			// A deleted directory may contain BUILD/MODULE/.bzl files without
			// per-file watch events.
			resetAll = true
			relevant = true
		}
	}
	if resetAll {
		s.wsChecker.Reset()
	} else if len(paths) > 0 {
		s.wsChecker.Invalidate(paths...)
	}
	return relevant
}

// otherOpenDocumentsLocked returns open documents other than changedURI when a
// workspace file changed and diagnostic notifications are active.
func (s *Server) otherOpenDocumentsLocked(changedURI string) []*Document {
	if s.wsChecker == nil || s.shutdown || s.exited || s.getConn() == nil {
		return nil
	}
	if !strings.HasPrefix(changedURI, "file://") || !isWorkspaceFile(uriToPath(changedURI)) {
		return nil
	}
	if len(s.documents) == 0 {
		return nil
	}
	var others []*Document
	for uri, doc := range s.documents {
		if uri != changedURI {
			others = append(others, doc)
		}
	}
	return others
}

// rescheduleWorkspaceDiagnostics calls schedule for the open Bazel and Buck2
// documents among docs, with s.mu held. It classifies them before it takes s.mu,
// because that can read files. A document that was one at its last check counts too:
// another check may already have noticed a new marker file such as .buckconfig.
func (s *Server) rescheduleWorkspaceDiagnostics(ctx context.Context, docs []*Document, schedule func(context.Context, *Document)) {
	if len(docs) == 0 {
		return
	}
	checked := make([]bool, len(docs))
	for i, doc := range docs {
		path := uriToPath(doc.URI)
		checked[i] = strings.HasPrefix(doc.URI, "file://") && (s.isBazelDialect(path) || s.isBuckDialect(path))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, doc := range docs {
		if result := s.fileResults[doc.URI]; result != nil && strings.HasPrefix(doc.URI, "file://") {
			checked[i] = checked[i] || result.config.dialect == "bazel" || result.config.dialect == "buck2"
		}
		if checked[i] && s.documents[doc.URI] == doc {
			schedule(ctx, doc)
		}
	}
}

func (s *Server) refreshOpenWorkspaceDiagnostics(ctx context.Context) {
	s.mu.RLock()
	if s.shutdown || s.exited || s.getConn() == nil || len(s.documents) == 0 {
		s.mu.RUnlock()
		return
	}
	docs := make([]*Document, 0, len(s.documents))
	for _, doc := range s.documents {
		docs = append(docs, doc)
	}
	s.mu.RUnlock()
	s.rescheduleWorkspaceDiagnostics(ctx, docs, s.scheduleDiagnosticsLocked)
}

func sortDiagnostics(diagnostics []protocol.Diagnostic) {
	slices.SortFunc(diagnostics, func(a, b protocol.Diagnostic) int {
		if c := cmp.Compare(a.Range.Start.Line, b.Range.Start.Line); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Range.Start.Character, b.Range.Start.Character); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Range.End.Line, b.Range.End.Line); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Range.End.Character, b.Range.End.Character); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		if c := cmp.Compare(diagnosticCodeString(a.Code), diagnosticCodeString(b.Code)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Severity, b.Severity); c != 0 {
			return c
		}
		return cmp.Compare(a.Message, b.Message)
	})
}

func diagnosticCodeString(code protocol.Or_int32_string) string {
	switch v := code.Value.(type) {
	case string:
		return v
	case int32:
		return fmt.Sprintf("%d", v)
	default:
		return ""
	}
}

// lintBufferContext lints the in-memory document content. Findings for the
// primary file describe exactly the given bytes, never the on-disk file; rules
// that inspect other files (multifile rules) may still read those from disk.
func (s *Server) lintBufferContext(ctx context.Context, path, content string) ([]linter.Finding, error) {
	// The linter parses with buildtools; give it the same-length shadow of a
	// tab-indented buffer (see tabindent.go), so findings keep their offsets.
	root := s.ensureWorkspace().lintRoot(path)
	driver := s.lintDriverFor(ctx, path)
	return driver.RunContentInWorkspaceContext(ctx, path, parseableSource([]byte(content)), root)
}

// lintFindingToDiagnosticIn converts a linter finding (1-based line and
// rune column) to an LSP diagnostic with UTF-16 columns computed against lines.
func lintFindingToDiagnosticIn(lines *lineIndex, f linter.Finding) protocol.Diagnostic {
	col := func(line, c int) uint32 {
		if c <= 0 {
			return 0
		}
		return uint32(lines.utf16Col(line-1, c-1))
	}
	// Convert 1-based to 0-based positions
	startLine := uint32(0)
	if f.Line > 0 {
		startLine = uint32(f.Line - 1)
	}
	startChar := col(f.Line, f.Column)
	endLine := startLine
	if f.EndLine > 0 {
		endLine = uint32(f.EndLine - 1)
	}
	endChar := startChar + 1 // Default to single character
	if f.EndColumn > 0 {
		endLine2 := f.EndLine
		if endLine2 <= 0 {
			endLine2 = f.Line
		}
		endChar = col(endLine2, f.EndColumn)
	}

	return protocol.Diagnostic{
		Range: protocol.Range{
			Start: protocol.Position{Line: startLine, Character: startChar},
			End:   protocol.Position{Line: endLine, Character: endChar},
		},
		Severity: lintSeverityToLSP(f.Severity),
		Code:     protocol.Or_int32_string{Value: f.Rule},
		Source:   "skylint",
		Message:  f.Message,
	}
}

// checkerDiagnosticToLSPIn converts a checker diagnostic (1-based line and
// rune column, as defined by syntax.Position) to an LSP diagnostic with UTF-16 columns computed against lines.
func checkerDiagnosticToLSPIn(lines *lineIndex, d checker.Diagnostic) protocol.Diagnostic {
	col := func(line, c int) uint32 {
		if c <= 0 {
			return 0
		}
		return uint32(lines.utf16Col(line-1, c-1))
	}
	// Convert 1-based to 0-based positions
	startLine := uint32(0)
	if d.Pos.Line > 0 {
		startLine = uint32(d.Pos.Line - 1)
	}
	startChar := col(int(d.Pos.Line), int(d.Pos.Col))
	endLine := startLine
	endChar := startChar + 1 // Default to single character
	if d.End.Line > d.Pos.Line || (d.End.Line == d.Pos.Line && d.End.Col > d.Pos.Col) {
		endLine = uint32(d.End.Line - 1)
		if d.End.Col > 0 {
			endChar = col(int(d.End.Line), int(d.End.Col))
		}
	}

	var tags []protocol.DiagnosticTag
	if d.Code == checker.CodeDeprecatedArgument {
		tags = []protocol.DiagnosticTag{protocol.DiagnosticTagDeprecated}
	}

	return protocol.Diagnostic{
		Tags: tags,
		Range: protocol.Range{
			Start: protocol.Position{Line: startLine, Character: startChar},
			End:   protocol.Position{Line: endLine, Character: endChar},
		},
		Severity: checkerSeverityToLSP(d.Severity),
		Code:     protocol.Or_int32_string{Value: d.Code},
		Source:   "skycheck",
		Message:  d.Message,
	}
}

// lintSeverityToLSP converts linter severity to LSP severity.
// Linter: Error=0, Warning=1, Info=2, Hint=3
// LSP: Error=1, Warning=2, Information=3, Hint=4
func lintSeverityToLSP(s linter.Severity) protocol.DiagnosticSeverity {
	switch s {
	case linter.SeverityError:
		return protocol.DiagnosticSeverityError
	case linter.SeverityWarning:
		return protocol.DiagnosticSeverityWarning
	case linter.SeverityInfo:
		return protocol.DiagnosticSeverityInformation
	case linter.SeverityHint:
		return protocol.DiagnosticSeverityHint
	default:
		return protocol.DiagnosticSeverityWarning
	}
}

// checkerSeverityToLSP converts checker severity to LSP severity.
func checkerSeverityToLSP(s checker.Severity) protocol.DiagnosticSeverity {
	switch s {
	case checker.SeverityError:
		return protocol.DiagnosticSeverityError
	case checker.SeverityWarning:
		return protocol.DiagnosticSeverityWarning
	case checker.SeverityInfo:
		return protocol.DiagnosticSeverityInformation
	default:
		return protocol.DiagnosticSeverityWarning
	}
}

// indentationDiagnostics explains what tab indentation limits.
//
// Mixed indentation the server cannot analyze is a warning: without it the
// buildtools parser fails and hover, definition, references, symbols, folding
// and rename return nothing without saying why.
//
// Plain tab indentation is analyzed, but the full formatter (buildtools, as in
// skyfmt) does not accept it. An information diagnostic says what formatting
// does: it cleans the file lightly, or nothing for a file of Bazel or Buck2. It
// is shown only when go.starlark.net accepts the file and the formatter's parse
// fails, so a file with a real syntax error gets the syntax error alone.
func (s *Server) indentationDiagnostics(uri, content string) []protocol.Diagnostic {
	ind := analyzeIndentation([]byte(content))
	rangeOf := func(line, endCol int) protocol.Range {
		return protocol.Range{
			Start: protocol.Position{Line: uint32(line), Character: 0},
			End:   protocol.Position{Line: uint32(line), Character: uint32(endCol)},
		}
	}
	switch {
	case ind.Unsupported:
		return []protocol.Diagnostic{{
			Range:    rangeOf(ind.Line, ind.EndCol),
			Severity: protocol.DiagnosticSeverityWarning,
			Code:     protocol.Or_int32_string{Value: "mixed-indentation"},
			Source:   "skyls",
			Message: "This line mixes tab and space indentation in a way the language server cannot analyze. " +
				"Hover, go to definition, references, symbols, folding and rename are unavailable for this file " +
				"until the file indents consistently with spaces or tabs.",
		}}
	case ind.HasTabs && !ind.Rejected:
		engine, kind, err := s.formatRule(uri)
		if err != nil {
			return nil // another message says why the file is not formatted
		}
		result := formatter.FormatSource(engine, []byte(content), documentName(uri), kind)
		message := ""
		switch {
		case result.Note != "":
			message = "The full formatter does not accept tab indentation, so formatting this file cleans only spaces at line ends " +
				"and blank lines, and keeps the tabs (like skyfmt). Other language features work."
		case result.Err != nil && !errors.Is(result.Err, formatter.ErrInvalidFormattedOutput):
			message = "The formatter does not accept tab indentation in this kind of file, so formatting it changes nothing " +
				"(skyfmt rejects it too). Other language features work."
		}
		if message != "" {
			return []protocol.Diagnostic{{
				Range:    rangeOf(ind.TabLine, ind.TabEndCol),
				Severity: protocol.DiagnosticSeverityInformation,
				Code:     protocol.Or_int32_string{Value: "tab-indentation"},
				Source:   "skyls",
				Message:  message,
			}}
		}
	}
	return nil
}
