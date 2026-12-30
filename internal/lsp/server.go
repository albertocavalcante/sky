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

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
	"github.com/albertocavalcante/sky/internal/starlark/workspacecheck"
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
	openURIs          map[string][]string // of the documents, by clean path
	rootURI           string              // the first workspace folder
	moreFolderURIs    []string            // the other ones; fixed after initialize, like rootURI

	// overlappingTokens is true when the client advertised
	// textDocument.semanticTokens.overlappingTokenSupport.
	overlappingTokens bool
	snippetSupport    bool
	nativeDocuments   map[string]string // immutable after initialize
	// noActiveParameterSupport is true when the client accepts a null
	// signatureHelp.activeParameter (LSP 3.18).
	noActiveParameterSupport bool

	loaded documentCache // of the files that others load

	// Diagnostics
	lintDrivers        *lintDrivers
	diagnosticJobs     map[string]*diagnosticJob
	fileResults        map[string]*fileResult // by URI, for recheckLocked
	formatNotes        map[string]bool        // files whose user has seen the note of the formatter
	diagnosticSlots    chan struct{}
	diagnosticDelay    time.Duration
	diagnosticAnalyzer func(context.Context, string, string) []protocol.Diagnostic
	checkerMu          sync.Mutex
	checkers           map[checkerKey]*checker.Checker
	wsChecker          *workspacecheck.Checker

	// Language services are fixed at construction and shared by requests.
	builtins   builtins.Provider
	classifier classifier.Classifier
	dialects   *projectDialects // the classifier if it follows the project, or nil

	// Workspace index for cross-file features
	workspace      *WorkspaceIndex
	configRevision uint64
	scanCancel     context.CancelFunc
	scanStopped    bool
	scanWG         sync.WaitGroup

	// Callbacks
	onExit func()
}

// NewServerWithDialectAndLogger sets a logger for this server. A nil logger
// uses the process default.
func NewServerWithDialectAndLogger(onExit func(), cls classifier.Classifier, provider builtins.Provider, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	lintHost, _ := provider.(builtins.EnvironmentProvider)
	lintClassifier := classifier.ClassifierFunc(func(path string) (classifier.Classification, error) {
		if cls != nil {
			return cls.Classify(path)
		}
		return classify(nil, path), nil
	})

	s := &Server{
		logger: logger, documents: make(map[string]*Document), openURIs: make(map[string][]string), fileResults: make(map[string]*fileResult),
		diagnosticJobs:  make(map[string]*diagnosticJob),
		diagnosticSlots: make(chan struct{}, 2),
		diagnosticDelay: 100 * time.Millisecond,
		lintDrivers:     newLintDrivers(lintClassifier, lintHost),
		builtins:        provider,
		classifier:      cls,
		onExit:          onExit,
	}
	s.wsChecker = workspacecheck.New(workspacecheck.Options{
		ReadFile:   s.workspaceCheckReadFile,
		FileExists: s.hasOpenDocument,
	})
	return s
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
	caller         *Document
	documents      map[string]*Document
	workspace      *WorkspaceIndex
	index          indexSnapshot
	configRevision uint64
	// Only the request worker initializes the lookup, on the first qualified load.
	mapped bool
	lookup func(string) string
}

// PrepareRequest implements requestPreparer. Requests are dispatched to
// goroutines, so a didChange that follows a request on the wire can replace
// the document before the handler reads it. Capturing the document here, on
// the read loop, pins the version the client was looking at when it asked.
func (s *Server) PrepareRequest(req *Request) {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	hasURI := len(req.Params) > 0 && json.Unmarshal(req.Params, &p) == nil && p.TextDocument.URI != ""

	s.mu.RLock()
	shutdown := s.shutdown
	req.shutdownAtDispatch = &shutdown
	if !hasURI {
		s.mu.RUnlock()
		return
	}
	switch req.Method {
	case "textDocument/documentSymbol":
		req.snapshot = outlineSnapshot{
			uri:       p.TextDocument.URI,
			doc:       s.documents[p.TextDocument.URI],
			workspace: s.workspace,
			config:    s.configRevision,
		}
		s.mu.RUnlock()
		return
	case "textDocument/hover", "textDocument/definition", "textDocument/documentLink", "textDocument/signatureHelp", "textDocument/completion":
		req.snapshot = s.captureDefinitionLocked(p.TextDocument.URI)
		s.mu.RUnlock()
		return
	}
	doc := s.documents[p.TextDocument.URI]
	s.mu.RUnlock()
	if doc != nil {
		req.snapshot = doc
	}
}

func (s *Server) captureDefinition(uri string) *definitionSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.captureDefinitionLocked(uri)
}

func (s *Server) captureDefinitionLocked(uri string) *definitionSnapshot {
	snap := &definitionSnapshot{caller: s.documents[uri], workspace: s.workspace, configRevision: s.configRevision}
	if snap.caller != nil && snap.workspace != nil {
		snap.documents = maps.Clone(s.documents)
		snap.index = snap.workspace.snapshot()
	}
	return snap
}

func (s *Server) documentFor(uri string, snap *Document) *Document {
	if snap != nil {
		return snap
	}
	s.mu.RLock()
	doc := s.documents[uri]
	s.mu.RUnlock()
	return doc
}

// Handle implements Handler interface - routes requests to methods. When the
// request carries a document snapshot (see PrepareRequest) and the document
// was changed or closed before the handler finished, the answer would
// describe a stale or mixed state, so ContentModified is returned instead.
func (s *Server) Handle(ctx context.Context, req *Request) (any, error) {
	res, err := s.route(ctx, req)
	if outline, ok := req.snapshot.(outlineSnapshot); ok {
		s.mu.RLock()
		changed := outline.doc != s.documents[outline.uri] || outline.config != s.configRevision
		s.mu.RUnlock()
		if changed {
			return nil, &ResponseError{Code: CodeContentModified, Message: "document or configuration changed during outline request"}
		}
	}
	snap, ok := req.snapshot.(*Document)
	if definition, isDefinition := req.snapshot.(*definitionSnapshot); isDefinition {
		snap, ok = definition.caller, definition.caller != nil
		checkConfig := definition.mapped || req.Method == "textDocument/hover" || req.Method == "textDocument/signatureHelp" || req.Method == "textDocument/completion"
		if checkConfig || ok {
			s.mu.RLock()
			configChanged := checkConfig && definition.configRevision != s.configRevision
			var cur *Document
			if ok {
				cur = s.documents[snap.URI]
			}
			s.mu.RUnlock()
			if configChanged {
				return nil, &ResponseError{Code: CodeContentModified, Message: "load configuration changed during request"}
			}
			if ok && cur != snap {
				return nil, &ResponseError{
					Code:    CodeContentModified,
					Message: "document changed while the request was pending",
				}
			}
		}
		return res, err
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
	case "starlark/fileContents":
		return s.nativeContents(req.Params)
	case "textDocument/hover":
		snap, _ := req.snapshot.(*definitionSnapshot)
		return s.handleHover(ctx, req.Params, snap)
	case "textDocument/definition":
		snap, _ := req.snapshot.(*definitionSnapshot)
		return s.handleDefinition(ctx, req.Params, snap)
	case "textDocument/completion":
		snap, _ := req.snapshot.(*definitionSnapshot)
		return s.handleCompletion(ctx, req.Params, snap)
	case "textDocument/formatting":
		snap, _ := req.snapshot.(*Document)
		return s.handleFormatting(ctx, req.Params, snap)
	case "textDocument/documentSymbol":
		if outline, ok := req.snapshot.(outlineSnapshot); ok {
			return s.documentSymbol(ctx, req.Params, &outline)
		}
		return s.documentSymbol(ctx, req.Params, nil)
	case "textDocument/foldingRange":
		snap, _ := req.snapshot.(*Document)
		return s.foldingRange(ctx, req.Params, snap)
	case "textDocument/documentLink":
		snap, _ := req.snapshot.(*definitionSnapshot)
		return s.handleDocumentLink(ctx, req.Params, snap)
	case "textDocument/signatureHelp":
		snap, _ := req.snapshot.(*definitionSnapshot)
		return s.handleSignatureHelp(ctx, req.Params, snap)
	case "textDocument/codeAction":
		snap, _ := req.snapshot.(*Document)
		return s.codeAction(ctx, req.Params, snap)
	case "textDocument/references":
		snap, _ := req.snapshot.(*Document)
		return s.handleReferences(ctx, req.Params, snap)
	case "textDocument/rename":
		snap, _ := req.snapshot.(*Document)
		return s.rename(ctx, req.Params, snap)
	case "textDocument/prepareRename":
		snap, _ := req.snapshot.(*Document)
		return s.prepareRename(ctx, req.Params, snap)

	// Workspace features
	case "workspace/didChangeWatchedFiles":
		return s.handleDidChangeWatchedFiles(ctx, req.Params)
	case "workspace/symbol":
		return s.handleWorkspaceSymbol(ctx, req.Params)

	// Semantic tokens
	case "textDocument/semanticTokens/full":
		snap, _ := req.snapshot.(*Document)
		return s.handleSemanticTokensFull(ctx, req.Params, snap)
	case "textDocument/semanticTokens/range":
		snap, _ := req.snapshot.(*Document)
		return s.handleSemanticTokensRange(ctx, req.Params, snap)

	// Inlay hints
	case "textDocument/inlayHint":
		snap, _ := req.snapshot.(*Document)
		return s.handleInlayHint(ctx, req.Params, snap)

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
	options, _ := p.InitializationOptions.Value.(protocol.LSPObject)
	if options["starlarkFileContents"].Value == true {
		s.nativeDocuments = nativeDocuments(s.builtins)
	}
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

	if len(s.nativeDocuments) > 0 {
		capabilities["experimental"] = map[string]bool{"starlarkFileContents": true}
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
	return wordAtLine(strings.TrimSuffix(lineContent, "\r"), char)
}

func wordAtLine(lineContent string, char int) string {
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
		return parsecompat.Parse(build.TypeBuild, path, content)
	case filekind.KindWORKSPACE:
		return parsecompat.Parse(build.TypeWorkspace, path, content)
	case filekind.KindMODULE:
		return parsecompat.Parse(build.TypeModule, path, content)
	case filekind.KindBzl, filekind.KindBzlmod, filekind.KindBzlBuck:
		return parsecompat.Parse(build.TypeBzl, path, content)
	default:
		file, err := parsecompat.Parse(build.TypeDefault, path, content)
		return file, parsecompat.Diagnose(path, content, err)
	}
}
