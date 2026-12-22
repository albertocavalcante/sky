package lsp

import (
	"context"
	"errors"
	"time"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
)

type checkerKey struct {
	dialect string
	kind    filekind.Kind
	test    bool // the file gets the names skytest binds
	config  bool // the file gets the names of sky's config files
}

// checkerFor caches immutable checkers by classified environment.
func (s *Server) checkerFor(path string) *checker.Checker {
	if d, ok := s.definedDialect(path); ok {
		// Not cached: another project can have another dialect with this name.
		return checker.New(checker.OptionsFor(d, d.name, filekind.KindStarlark))
	}
	class := classify(s.classifier, path)
	testEnv, isTest := predeclared.Skytest(path)
	configEnv, isConfig := predeclared.SkyConfig(path)
	key := checkerKey{dialect: class.Dialect, kind: class.FileKind, test: isTest, config: isConfig}
	s.checkerMu.Lock()
	defer s.checkerMu.Unlock()
	if existing := s.checkers[key]; existing != nil {
		return existing
	}
	env, _ := s.builtins.(builtins.EnvironmentProvider)
	result := checker.New(checker.OptionsFor(env, class.Dialect, class.FileKind).WithEnvironment(testEnv).WithEnvironment(configEnv))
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

// scheduleDiagnosticsLocked replaces pending work for this URI. The caller
// holds s.mu; publication uses the same lock to preserve notification order.
func (s *Server) scheduleDiagnosticsLocked(parent context.Context, doc *Document) {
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
			diagnostics = s.computeDiagnostics(ctx, doc.URI, doc.Content)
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
		if ctx.Err() != nil || s.shutdown || s.exited || s.documents[doc.URI] != doc || s.diagnosticJobs[doc.URI] != job || s.getConn() != conn {
			return
		}
		conn.enqueue(body)
	}()
}

// computeDiagnostics performs CPU-heavy work without holding the server lock.
func (s *Server) computeDiagnostics(ctx context.Context, uri, content string) []protocol.Diagnostic {
	path := uriToPath(uri)
	var diagnostics []protocol.Diagnostic
	unusedBindings := make(map[protocol.Position]bool)

	// Run linter on the in-memory buffer (see lintBuffer)
	if findings, err := s.lintBufferContext(ctx, path, content); err == nil {
		for _, f := range findings {
			diagnostic := lintFindingToDiagnosticIn(content, f)
			// Rule "load" reports unused loaded symbols. It also reports
			// repeated loads, but at a later binding than the one the checker
			// calls unused, so those never match below.
			if f.Rule == "unused-variable" || f.Rule == "load" {
				unusedBindings[diagnostic.Range.Start] = true
			}
			diagnostics = append(diagnostics, diagnostic)
		}
	} else if ctx.Err() == nil {
		var unsupported *parsecompat.UnsupportedError
		if errors.As(err, &unsupported) {
			diagnostics = append(diagnostics, lintFindingToDiagnosticIn(content, linter.Finding{
				Severity: linter.SeverityWarning, Rule: "unsupported-syntax", Message: unsupported.Error(),
				Line: unsupported.Line, Column: unsupported.Column, EndLine: unsupported.Line, EndColumn: unsupported.EndColumn,
			}))
		} else {
			s.logger.Printf("linter error: %v", err)
		}
	}

	if ctx.Err() != nil {
		return nil
	}

	// Run semantic checker (uses content from memory)
	if checkerDiags, err := s.checkerFor(path).CheckFile(path, []byte(content)); err == nil {
		for _, d := range checkerDiags {
			diagnostic := checkerDiagnosticToLSPIn(content, d)
			// Both tools locate the binding identifier at its start. Preserve
			// skylint's diagnostic and suppress only a matching checker unused.
			if d.Code == "unused" && unusedBindings[diagnostic.Range.Start] {
				continue
			}
			diagnostics = append(diagnostics, diagnostic)
		}
	} else {
		s.logger.Printf("checker error: %v", err)
	}

	if ctx.Err() != nil {
		return nil
	}
	diagnostics = append(diagnostics, s.indentationDiagnostics(uri, content)...)

	return diagnostics
}

// lintBuffer lints the in-memory document content. Findings for the primary
// file describe exactly the given bytes, never the on-disk file; rules that
// inspect other files (multifile rules) may still read those from disk.
func (s *Server) lintBuffer(path, content string) ([]linter.Finding, error) {
	return s.lintBufferContext(context.Background(), path, content)
}

func (s *Server) lintBufferContext(ctx context.Context, path, content string) ([]linter.Finding, error) {
	// The linter parses with buildtools; give it the same-length shadow of a
	// tab-indented buffer (see tabindent.go), so findings keep their offsets.
	root := s.ensureWorkspace().lintRoot(path)
	driver := s.lintDriverFor(ctx, path)
	return driver.RunContentInWorkspaceContext(ctx, path, parseableSource([]byte(content)), root)
}

// lintFindingToDiagnostic converts a linter finding to an LSP diagnostic.
// Columns are treated as already being LSP columns.
func lintFindingToDiagnostic(f linter.Finding) protocol.Diagnostic {
	return lintFindingToDiagnosticIn("", f)
}

// lintFindingToDiagnosticIn converts a linter finding (1-based line and
// rune column) to an LSP diagnostic with UTF-16 columns computed against content.
func lintFindingToDiagnosticIn(content string, f linter.Finding) protocol.Diagnostic {
	col := func(line, c int) uint32 {
		if c <= 0 {
			return 0
		}
		text, _ := lineText(content, line-1)
		return uint32(runeColToUTF16(text, c-1))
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

// checkerDiagnosticToLSP converts a checker diagnostic to an LSP diagnostic.
// Columns are treated as already being LSP columns.
func checkerDiagnosticToLSP(d checker.Diagnostic) protocol.Diagnostic {
	return checkerDiagnosticToLSPIn("", d)
}

// checkerDiagnosticToLSPIn converts a checker diagnostic (1-based line and
// rune column, as defined by syntax.Position) to an LSP diagnostic with UTF-16 columns computed against content.
func checkerDiagnosticToLSPIn(content string, d checker.Diagnostic) protocol.Diagnostic {
	col := func(line, c int) uint32 {
		if c <= 0 {
			return 0
		}
		text, ok := lineText(content, line-1)
		if !ok {
			return uint32(c - 1)
		}
		return uint32(runeColToUTF16(text, c-1))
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

	return protocol.Diagnostic{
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
		kind, err := s.formatKind(uri)
		if err != nil {
			return nil // another message says why the file is not formatted
		}
		result := formatter.FormatSource(formatter.Default, []byte(content), documentName(uri), kind)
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
