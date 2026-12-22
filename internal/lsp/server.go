package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/buildtools"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
)

// Server handles LSP requests for Starlark files.
type Server struct {
	conn   atomic.Pointer[Conn]
	logger *log.Logger

	// State
	mu                sync.RWMutex
	initialized       bool
	initializeStarted bool
	shutdown          bool
	exited            bool
	exitCode          int
	documents         map[string]*Document
	rootURI           string   // the first workspace folder
	moreFolderURIs    []string // the other ones; fixed after initialize, like rootURI

	// overlappingTokens is true when the client advertised
	// textDocument.semanticTokens.overlappingTokenSupport.
	overlappingTokens bool
	snippetSupport    bool
	// noActiveParameterSupport is true when the client accepts a null
	// signatureHelp.activeParameter (LSP 3.18).
	noActiveParameterSupport bool

	// Diagnostics
	lintDriver         *linter.Driver
	diagnosticJobs     map[string]*diagnosticJob
	diagnosticSlots    chan struct{}
	diagnosticDelay    time.Duration
	diagnosticAnalyzer func(context.Context, string, string) []protocol.Diagnostic
	checkerMu          sync.Mutex
	checkers           map[checkerKey]*checker.Checker

	// Language services are fixed at construction and shared by requests.
	builtins   builtins.Provider
	classifier classifier.Classifier

	// Workspace index for cross-file features
	workspace   *WorkspaceIndex
	scanCancel  context.CancelFunc
	scanStopped bool
	scanWG      sync.WaitGroup

	// Callbacks
	onExit func()
}

// Document represents an open text document.
type Document struct {
	URI     string
	Version int32
	Content string

	cacheMu  sync.Mutex
	parsed   map[documentParseKey]documentParseResult
	lineOnce sync.Once
	lines    *lineIndex
}

type documentParseKey struct {
	path string
	kind filekind.Kind
}
type documentParseResult struct {
	file *build.File
	err  error
}

// parse returns an immutable tree owned by this document snapshot. Callers
// must never edit it: walk it with treewalk, because build.Walk writes to load
// statements. Path is part of the key because positions carry it.
func (d *Document) parse(path string, kind filekind.Kind) (*build.File, error) {
	d.cacheMu.Lock()
	defer d.cacheMu.Unlock()
	key := documentParseKey{path, kind}
	if cached, ok := d.parsed[key]; ok {
		return cached.file, cached.err
	}
	file, err := parseStarlarkFile([]byte(d.Content), path, kind)
	if d.parsed == nil {
		d.parsed = make(map[documentParseKey]documentParseResult)
	}
	d.parsed[key] = documentParseResult{file, err}
	return file, err
}

func (d *Document) lineIndex() *lineIndex {
	d.lineOnce.Do(func() { d.lines = newLineIndex(d.Content) })
	return d.lines
}

// NewServer uses standard Starlark builtins regardless of the document name.
func NewServer(onExit func()) *Server {
	return NewServerWithProvider(onExit, NewDefaultProvider())
}

// NewServerWithProvider uses plain Starlark classification with a custom provider.
// A nil provider retains the hardcoded completion fallback.
func NewServerWithProvider(onExit func(), provider builtins.Provider) *Server {
	return NewServerWithDialect(onExit, nil, provider)
}

// NewServerWithDialect uses the supplied file classifier and builtin provider.
// Both must support concurrent requests and workspace indexing. A nil classifier
// selects standard Starlark for every file.
func NewServerWithDialect(onExit func(), cls classifier.Classifier, provider builtins.Provider) *Server {
	return NewServerWithDialectAndLogger(onExit, cls, provider, nil)
}

// NewServerWithDialectAndLogger sets a logger for this server. A nil logger
// uses the process default, preserving the existing constructors' behavior.
func NewServerWithDialectAndLogger(onExit func(), cls classifier.Classifier, provider builtins.Provider, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	// Set up linter with buildtools rules
	registry := linter.NewRegistry()
	_ = registry.Register(buildtools.AllRules()...)
	lintClassifier := classifier.ClassifierFunc(func(path string) (classifier.Classification, error) {
		return classify(cls, path), nil
	})
	lintDriver := linter.NewDriverWithClassifier(registry, lintClassifier)

	return &Server{
		logger: logger, documents: make(map[string]*Document),
		diagnosticJobs:  make(map[string]*diagnosticJob),
		diagnosticSlots: make(chan struct{}, 2),
		diagnosticDelay: 100 * time.Millisecond,
		lintDriver:      lintDriver,
		builtins:        provider,
		classifier:      cls,
		onExit:          onExit,
	}
}

// SetConn sets the connection for sending notifications.
func (s *Server) SetConn(conn *Conn) {
	s.conn.Store(conn)
}

func (s *Server) getConn() *Conn {
	return s.conn.Load()
}

// ExitStatus reports whether an "exit" notification was received and the
// process exit code the LSP spec prescribes: 0 if "shutdown" preceded "exit",
// 1 otherwise.
func (s *Server) ExitStatus() (code int, exited bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.exitCode, s.exited
}

// definitionSnapshot retains document pointers, not document contents. The index
// generation lets a worker detect a save to a target that was closed again.
type definitionSnapshot struct {
	caller    *Document
	documents map[string]*Document
	workspace *WorkspaceIndex
	index     indexSnapshot
}

// PrepareRequest implements requestPreparer. Requests are dispatched to
// goroutines, so a didChange that follows a request on the wire can replace
// the document before the handler reads it. Capturing the document here, on
// the read loop, pins the version the client was looking at when it asked.
func (s *Server) PrepareRequest(req *Request) {
	s.mu.RLock()
	shutdown := s.shutdown
	s.mu.RUnlock()
	req.shutdownAtDispatch = &shutdown
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if len(req.Params) == 0 || json.Unmarshal(req.Params, &p) != nil || p.TextDocument.URI == "" {
		return
	}
	if req.Method == "textDocument/definition" {
		req.snapshot = s.captureDefinition(p.TextDocument.URI)
		return
	}
	s.mu.RLock()
	doc := s.documents[p.TextDocument.URI]
	s.mu.RUnlock()
	if doc != nil {
		req.snapshot = doc
	}
}

func (s *Server) captureDefinition(uri string) *definitionSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap := &definitionSnapshot{caller: s.documents[uri], workspace: s.workspace}
	if snap.caller != nil && snap.workspace != nil {
		snap.documents = maps.Clone(s.documents)
		snap.index = snap.workspace.snapshot()
	}
	return snap
}

// Handle implements Handler interface - routes requests to methods. When the
// request carries a document snapshot (see PrepareRequest) and the document
// was changed or closed before the handler finished, the answer would
// describe a stale or mixed state, so ContentModified is returned instead.
func (s *Server) Handle(ctx context.Context, req *Request) (any, error) {
	res, err := s.route(ctx, req)
	snap, ok := req.snapshot.(*Document)
	if definition, isDefinition := req.snapshot.(*definitionSnapshot); isDefinition {
		snap, ok = definition.caller, definition.caller != nil
	}
	if ok {
		s.mu.RLock()
		cur := s.documents[snap.URI]
		s.mu.RUnlock()
		if cur != snap {
			return nil, &ResponseError{
				Code:    CodeContentModified,
				Message: "document changed while the request was pending",
			}
		}
	}
	return res, err
}

func (s *Server) route(ctx context.Context, req *Request) (any, error) {
	s.mu.RLock()
	shutdown := s.shutdown
	if req.shutdownAtDispatch != nil {
		shutdown = *req.shutdownAtDispatch
	}
	initialized := s.initialized
	s.mu.RUnlock()

	// Check shutdown state - only allow exit after shutdown
	if shutdown && req.Method != "exit" {
		return nil, &ResponseError{
			Code:    CodeInvalidRequest,
			Message: "server is shutting down",
		}
	}

	// Check initialization - only lifecycle methods allowed before initialize
	if !initialized {
		switch req.Method {
		case "initialize", "initialized", "shutdown", "exit":
			// Allowed before initialization
		default:
			return nil, &ResponseError{
				Code:    CodeServerNotInitialized,
				Message: "server not initialized",
			}
		}
	}

	// Route to method handlers
	switch req.Method {
	// Lifecycle
	case "initialize":
		return s.handleInitialize(ctx, req.Params)
	case "initialized":
		return s.handleInitialized(ctx, req.Params)
	case "shutdown":
		return s.handleShutdown(ctx)
	case "exit":
		return s.handleExit(ctx)

	// Text document sync
	case "textDocument/didOpen":
		return s.handleDidOpen(ctx, req.Params)
	case "textDocument/didChange":
		return s.handleDidChange(ctx, req.Params)
	case "textDocument/didClose":
		return s.handleDidClose(ctx, req.Params)
	case "textDocument/didSave":
		return s.handleDidSave(ctx, req.Params)

	// Language features
	case "textDocument/hover":
		return s.handleHover(ctx, req.Params)
	case "textDocument/definition":
		snap, _ := req.snapshot.(*definitionSnapshot)
		return s.handleDefinition(ctx, req.Params, snap)
	case "textDocument/completion":
		return s.handleCompletion(ctx, req.Params)
	case "textDocument/formatting":
		return s.handleFormatting(ctx, req.Params)
	case "textDocument/documentSymbol":
		return s.handleDocumentSymbol(ctx, req.Params)
	case "textDocument/foldingRange":
		return s.handleFoldingRange(ctx, req.Params)
	case "textDocument/documentLink":
		return s.handleDocumentLink(ctx, req.Params)
	case "textDocument/signatureHelp":
		return s.handleSignatureHelp(ctx, req.Params)
	case "textDocument/codeAction":
		return s.handleCodeAction(ctx, req.Params)
	case "textDocument/references":
		return s.handleReferences(ctx, req.Params)
	case "textDocument/rename":
		return s.handleRename(ctx, req.Params)
	case "textDocument/prepareRename":
		return s.handlePrepareRename(ctx, req.Params)

	// Workspace features
	case "workspace/didChangeWatchedFiles":
		return s.handleWatchedFiles(req.Params)
	case "workspace/symbol":
		return s.handleWorkspaceSymbol(ctx, req.Params)

	// Semantic tokens
	case "textDocument/semanticTokens/full":
		return s.handleSemanticTokensFull(ctx, req.Params)
	case "textDocument/semanticTokens/range":
		return s.handleSemanticTokensRange(ctx, req.Params)

	// Inlay hints
	case "textDocument/inlayHint":
		return s.handleInlayHint(ctx, req.Params)

	default:
		s.logger.Printf("unhandled method: %s", req.Method)
		return nil, ErrMethodNotFound
	}
}

// unmarshalParams identifies client parameter decoding errors at the boundary.
func unmarshalParams(raw json.RawMessage, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		// encoding/json may include an arbitrarily long numeric literal.
		message := err.Error()
		const maxMessageBytes = 200
		if len(message) > maxMessageBytes {
			message = message[:maxMessageBytes-3]
			for len(message) > 0 && !utf8.ValidString(message) {
				message = message[:len(message)-1]
			}
			message += "..."
		}
		return &ResponseError{Code: CodeInvalidParams, Message: message}
	}
	return nil
}

// --- Lifecycle methods ---

func (s *Server) handleInitialize(ctx context.Context, params json.RawMessage) (any, error) {
	var p protocol.InitializeParams
	if err := unmarshalParams(params, &p); err != nil {
		return nil, fmt.Errorf("parsing initialize params: %w", err)
	}

	s.mu.Lock()
	if s.initializeStarted || s.initialized {
		s.mu.Unlock()
		return nil, &ResponseError{Code: CodeInvalidRequest, Message: "server already initialized"}
	}
	s.initializeStarted = true
	s.overlappingTokens = p.Capabilities.TextDocument.SemanticTokens.OverlappingTokenSupport
	s.snippetSupport = p.Capabilities.TextDocument.Completion.CompletionItem.SnippetSupport
	s.noActiveParameterSupport = p.Capabilities.TextDocument.SignatureHelp.SignatureInformation.NoActiveParameterSupport
	if p.WorkspaceFolders != nil && len(*p.WorkspaceFolders) > 0 {
		s.rootURI = string((*p.WorkspaceFolders)[0].Uri)
		for _, folder := range (*p.WorkspaceFolders)[1:] {
			s.moreFolderURIs = append(s.moreFolderURIs, string(folder.Uri))
		}
	} else if p.RootUri != nil && *p.RootUri != "" {
		s.rootURI = *p.RootUri
	}
	folders := s.folderURIsLocked()
	s.mu.Unlock()

	s.logger.Printf("initialize: folders=%q", folders)

	// Build capabilities using a map to include fields not in protocol v0.12.0
	capabilities := map[string]interface{}{
		"textDocumentSync": protocol.TextDocumentSyncOptions{
			OpenClose: true,
			Change:    protocol.TextDocumentSyncKindFull,
			Save: protocol.Or_SaveOptions_bool{Value: protocol.SaveOptions{
				IncludeText: true}},
		},
		"hoverProvider":              true,
		"definitionProvider":         true,
		"documentSymbolProvider":     true,
		"documentFormattingProvider": true,
		"foldingRangeProvider":       true,
		"referencesProvider":         true,
		"workspaceSymbolProvider":    true,
		"workspace": map[string]any{
			"workspaceFolders": map[string]any{"supported": true},
		},
		"completionProvider": &protocol.CompletionOptions{
			TriggerCharacters: []string{".", "("},
		},
		"signatureHelpProvider": &protocol.SignatureHelpOptions{
			TriggerCharacters:   []string{"(", ","},
			RetriggerCharacters: []string{","},
		},
		"documentLinkProvider": &protocol.DocumentLinkOptions{},
		"codeActionProvider": &protocol.CodeActionOptions{
			CodeActionKinds: []protocol.CodeActionKind{protocol.CodeActionKindQuickFix},
		},
		"renameProvider": &protocol.RenameOptions{
			PrepareProvider: true,
		},
		"semanticTokensProvider": map[string]interface{}{
			"legend": protocol.SemanticTokensLegend{
				TokenTypes:     TokenTypeNames,
				TokenModifiers: TokenModifierNames,
			},
			"full":  true,
			"range": true,
		},
		// InlayHintProvider is not in protocol v0.12.0, but we include it here
		"inlayHintProvider": true,
	}

	return map[string]interface{}{
		"capabilities": capabilities,
		"serverInfo": map[string]string{
			"name":    "skyls",
			"version": "0.1.0",
		},
	}, nil
}

func (s *Server) handleInitialized(ctx context.Context, params json.RawMessage) (any, error) {
	s.mu.Lock()
	if s.scanStopped {
		s.mu.Unlock()
		return nil, nil
	}
	s.initialized = true
	if s.scanCancel != nil {
		s.scanCancel()
	}
	scanCtx, cancel := context.WithCancel(ctx)
	if s.shutdown || s.exited {
		cancel()
	}
	s.scanCancel = cancel
	s.scanWG.Add(1)
	s.mu.Unlock()

	s.logger.Printf("initialized")

	// Capture the scan before a subsequent notification can delete a file.
	if w := s.ensureWorkspace(); w != nil {
		scan := w.startScan()
		go func() {
			defer s.scanWG.Done()
			w.buildContext(scanCtx, scan)
		}()
	} else {
		s.scanWG.Done()
	}

	return nil, nil
}

// StopBackground cancels diagnostics and cancels and joins workspace scans.
// It should be called
// after the connection stops before releasing the server's output streams.
func (s *Server) StopBackground() {
	s.mu.Lock()
	s.cancelAllDiagnosticsLocked()
	s.scanStopped = true
	if s.scanCancel != nil {
		s.scanCancel()
	}
	s.mu.Unlock()
	s.scanWG.Wait()
}

func (s *Server) handleShutdown(ctx context.Context) (any, error) {
	s.mu.Lock()
	s.shutdown = true
	s.cancelAllDiagnosticsLocked()
	if s.scanCancel != nil {
		s.scanCancel()
	}
	s.mu.Unlock()

	s.logger.Printf("shutdown")
	return nil, nil
}

func (s *Server) handleExit(ctx context.Context) (any, error) {
	s.logger.Printf("exit")
	s.mu.Lock()
	s.exited = true
	s.cancelAllDiagnosticsLocked()
	if s.scanCancel != nil {
		s.scanCancel()
	}
	if s.shutdown {
		s.exitCode = 0
	} else {
		s.exitCode = 1 // per spec: exit without prior shutdown is an error
	}
	s.mu.Unlock()
	if s.onExit != nil {
		s.onExit()
	}
	return nil, nil
}

// --- Shared utilities ---

// getWordAtPosition extracts the word at a given line and character position.
// char is a UTF-16 column. A cursor immediately after a word (including at
// end of line) still selects that word.
func getWordAtPosition(content string, line, char int) string {
	lineContent, ok := lineText(content, line)
	if !ok {
		return ""
	}
	lineContent = strings.TrimSuffix(lineContent, "\r")
	if char < 0 {
		return ""
	}
	pos := utf16ColToByte(lineContent, char)

	// Find start of word (runes, with the identifier rules rename uses)
	start := pos
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(lineContent[:start])
		if !isIdentRune(r) {
			break
		}
		start -= size
	}

	// Find end of word
	end := pos
	for end < len(lineContent) {
		r, size := utf8.DecodeRuneInString(lineContent[end:])
		if !isIdentRune(r) {
			break
		}
		end += size
	}

	if start == end {
		return ""
	}

	return lineContent[start:end]
}

// parseStarlarkFile parses content into a build.File based on file kind.
//
// Tab-indented sources are parsed through a same-length shadow copy (see
// tabindent.go), so positions in the tree are positions in content.
func parseStarlarkFile(content []byte, path string, kind filekind.Kind) (*build.File, error) {
	ind := analyzeIndentation(content)
	if ind.Rejected {
		return nil, ind.RejectErr
	}
	content = ind.Source
	switch kind {
	case filekind.KindBUILD, filekind.KindBUCK:
		return build.ParseBuild(path, content)
	case filekind.KindWORKSPACE:
		return build.ParseWorkspace(path, content)
	case filekind.KindMODULE:
		return build.ParseModule(path, content)
	case filekind.KindBzl, filekind.KindBzlmod, filekind.KindBzlBuck:
		return build.ParseBzl(path, content)
	default:
		file, err := build.ParseDefault(path, content)
		return file, parsecompat.Diagnose(path, content, err)
	}
}

// parseDefault parses content as plain Starlark, tolerating tab indentation
// like parseStarlarkFile.
func parseDefault(path string, content []byte) (*build.File, error) {
	return parseStarlarkFile(content, path, filekind.KindStarlark)
}

// ptrInt32 returns a pointer to the given int32 value.
func ptrInt32(v int32) *int32 {
	return &v
}

// ptrString returns a pointer to the given string value.
func ptrString(v string) *string {
	return &v
}
