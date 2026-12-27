// Package debugger implements a dialect-agnostic Starlark Debug Adapter Protocol
// (DAP) server built on github.com/albertocavalcante/dap-go and starlark-go-x's
// statement-entry instrumentation.
package debugger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/albertocavalcante/dap-go/console"
	"github.com/albertocavalcante/dap-go/handles"
	"github.com/albertocavalcante/dap-go/pathmap"
	"github.com/albertocavalcante/dap-go/server"
	"github.com/google/go-dap"
	starjson "go.starlark.net/lib/json"
	"go.starlark.net/lib/math"
	"go.starlark.net/lib/time"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

const (
	mainThreadID = 1
	maxValueLen  = 4096
)

// LaunchArgs defines the JSON launch arguments accepted by Adapter.Launch.
type LaunchArgs struct {
	Program        string         `json:"program"`
	Cwd            string         `json:"cwd,omitempty"`
	StopOnEntry    bool           `json:"stopOnEntry,omitempty"`
	NoDebug        bool           `json:"noDebug,omitempty"`
	Recursion      bool           `json:"recursion,omitempty"`
	SubstitutePath []pathmap.Rule `json:"substitutePath,omitempty"`
}

type stepKind int

const (
	stepNone stepKind = iota
	stepIn
	stepOver
	stepOut
)

type lineBreakpoint struct {
	line         int
	condition    string
	hitCondition string
	logMessage   string
	hits         int
}

type evalCmd struct {
	fn func(ctx *pausedContext) resumeAction
}

type resumeAction struct {
	resume    bool
	step      stepKind
	stepDepth int
	terminate bool
}

type pausedContext struct {
	thread    *starlark.Thread
	pos       syntax.Position
	frameSkip int
}

type varHandle struct {
	isScope   bool
	frameIdx  int
	scopeName string
	value     starlark.Value
}

// Adapter implements dap-go/server.Handler for Starlark execution.
type Adapter struct {
	server.UnimplementedHandler

	mu          sync.Mutex
	sess        *server.Session
	launch      LaunchArgs
	launched    bool
	running     bool
	paused      bool
	terminated  atomic.Bool
	pauseReq    atomic.Bool
	hasBPs      atomic.Bool
	stepping    atomic.Bool
	stepMode    stepKind
	stepDepth   int
	stopReason  string
	breakpoints map[string]map[int]*lineBreakpoint // canonical server path -> line -> bp
	stmtLines   map[string][]int                   // canonical server path -> sorted executable lines
	loadedPaths []string
	modules     map[string]*loadedModule

	pathMapper *pathmap.Mapper
	varHandles *handles.Map[varHandle]
	srcHandles *handles.Map[string]
	cmdRouter  *console.Router

	thread      *starlark.Thread
	cmdCh       chan evalCmd
	cancelPause chan struct{}
	execDone    chan struct{}
}

type loadedModule struct {
	globals starlark.StringDict
	err     error
}

// NewAdapter constructs a fresh Starlark DAP handler for one debug session.
func NewAdapter() *Adapter {
	a := &Adapter{
		breakpoints: make(map[string]map[int]*lineBreakpoint),
		stmtLines:   make(map[string][]int),
		modules:     make(map[string]*loadedModule),
		pathMapper:  pathmap.New(),
		varHandles:  handles.New[varHandle](),
		srcHandles:  handles.New[string](),
		cmdCh:       make(chan evalCmd),
		cancelPause: make(chan struct{}),
	}
	a.initConsole()
	return a
}

// Initialize advertises Starlark DAP capabilities and schedules InitializedEvent
// immediately after InitializeResponse is flushed.
func (a *Adapter) Initialize(_ context.Context, sess *server.Session, _ *dap.InitializeRequest) (*dap.InitializeResponse, error) {
	a.mu.Lock()
	a.sess = sess
	a.mu.Unlock()

	sess.Defer(func() {
		_ = sess.SendInitialized()
	})

	return &dap.InitializeResponse{
		Body: dap.Capabilities{
			SupportsConfigurationDoneRequest:      true,
			SupportsConditionalBreakpoints:        true,
			SupportsHitConditionalBreakpoints:     true,
			SupportsLogPoints:                     true,
			SupportsEvaluateForHovers:             true,
			SupportsTerminateRequest:              true,
			SupportsSingleThreadExecutionRequests: true,
		},
	}, nil
}

// Launch validates launch arguments, configures path substitution, and emits
// InitializedEvent so the client proceeds to setBreakpoints and configurationDone.
func (a *Adapter) Launch(_ context.Context, sess *server.Session, req *dap.LaunchRequest) (*dap.LaunchResponse, error) {
	var args LaunchArgs
	if len(req.Arguments) > 0 {
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			return nil, server.UserError(server.ErrInvalidArgs, fmt.Sprintf("invalid launch arguments: %v", err))
		}
	}
	if strings.TrimSpace(args.Program) == "" {
		return nil, server.UserError(server.ErrInvalidArgs, "launch requires a non-empty \"program\" path")
	}

	a.mu.Lock()
	a.sess = sess
	for _, r := range args.SubstitutePath {
		a.pathMapper.Add(r.Client, r.Server)
	}
	program := a.resolveLaunchPath(args.Program, args.Cwd)
	if _, err := os.Stat(program); err != nil {
		a.mu.Unlock()
		return nil, server.UserError(server.ErrInvalidArgs, fmt.Sprintf("program %q not accessible: %v", program, err))
	}
	args.Program = program
	a.launch = args
	a.launched = true
	if args.StopOnEntry && !args.NoDebug {
		a.stepMode = stepIn
		a.stopReason = "entry"
		a.stepping.Store(true)
	}
	a.mu.Unlock()

	// Pre-register executable statements of the entry program so setBreakpoints
	// can verify and snap lines immediately.
	_, _ = a.ensureStatementLines(program)

	return &dap.LaunchResponse{}, nil
}

// SetBreakpoints registers and verifies breakpoints for a source file by
// snapping requested lines to compiler-emitted executable statement lines.
func (a *Adapter) SetBreakpoints(_ context.Context, _ *server.Session, req *dap.SetBreakpointsRequest) (*dap.SetBreakpointsResponse, error) {
	clientPath := req.Arguments.Source.Path
	serverPath := canonicalPath(a.pathMapper.ToServer(clientPath))

	lines, compileErr := a.ensureStatementLines(serverPath)

	fileBPs := make(map[int]*lineBreakpoint, len(req.Arguments.Breakpoints))
	respBPs := make([]dap.Breakpoint, 0, len(req.Arguments.Breakpoints))

	for _, sbp := range req.Arguments.Breakpoints {
		if compileErr != nil {
			respBPs = append(respBPs, dap.Breakpoint{
				Verified: false,
				Line:     sbp.Line,
				Message:  compileErr.Error(),
			})
			continue
		}
		snapped, ok := snapLine(lines, sbp.Line)
		if !ok {
			respBPs = append(respBPs, dap.Breakpoint{
				Verified: false,
				Line:     sbp.Line,
				Message:  fmt.Sprintf("no executable statement at or after line %d", sbp.Line),
			})
			continue
		}

		bp := &lineBreakpoint{
			line:         snapped,
			condition:    strings.TrimSpace(sbp.Condition),
			hitCondition: strings.TrimSpace(sbp.HitCondition),
			logMessage:   sbp.LogMessage,
		}
		fileBPs[snapped] = bp
		respBPs = append(respBPs, dap.Breakpoint{
			Verified: true,
			Line:     snapped,
			Source:   &dap.Source{Path: a.pathMapper.ToClient(serverPath)},
		})
	}

	a.mu.Lock()
	if len(fileBPs) == 0 {
		delete(a.breakpoints, serverPath)
	} else {
		a.breakpoints[serverPath] = fileBPs
	}
	a.hasBPs.Store(len(a.breakpoints) > 0)
	a.mu.Unlock()

	return &dap.SetBreakpointsResponse{
		Body: dap.SetBreakpointsResponseBody{
			Breakpoints: respBPs,
		},
	}, nil
}

// ConfigurationDone starts executing the launched Starlark program.
func (a *Adapter) ConfigurationDone(_ context.Context, sess *server.Session, _ *dap.ConfigurationDoneRequest) (*dap.ConfigurationDoneResponse, error) {
	a.mu.Lock()
	if !a.launched {
		a.mu.Unlock()
		return nil, server.UserError(server.ErrInvalidState, "configurationDone received before launch")
	}
	if a.running {
		a.mu.Unlock()
		return &dap.ConfigurationDoneResponse{}, nil
	}
	a.sess = sess
	a.running = true
	a.execDone = make(chan struct{})
	a.mu.Unlock()

	sess.Defer(func() {
		go a.runProgram()
	})
	return &dap.ConfigurationDoneResponse{}, nil
}

// Threads returns the active Starlark execution thread.
func (a *Adapter) Threads(_ context.Context, _ *server.Session, _ *dap.ThreadsRequest) (*dap.ThreadsResponse, error) {
	return &dap.ThreadsResponse{
		Body: dap.ThreadsResponseBody{
			Threads: []dap.Thread{
				{Id: mainThreadID, Name: "main"},
			},
		},
	}, nil
}

// StackTrace returns the Starlark call stack while paused.
func (a *Adapter) StackTrace(_ context.Context, _ *server.Session, req *dap.StackTraceRequest) (*dap.StackTraceResponse, error) {
	var (
		frames []dap.StackFrame
		total  int
	)
	err := a.withPaused(func(p *pausedContext) {
		depth := p.thread.CallStackDepth()
		usable := depth - p.frameSkip
		if usable < 0 {
			usable = 0
		}
		total = usable
		all := make([]dap.StackFrame, 0, usable)
		for i := p.frameSkip; i < depth; i++ {
			fr := p.thread.DebugFrame(i)
			pos := fr.Position()
			if i == p.frameSkip && p.pos.IsValid() {
				pos = p.pos
			}
			frameID := i - p.frameSkip
			all = append(all, dap.StackFrame{
				Id:     frameID,
				Name:   fr.Callable().Name(),
				Source: a.sourceForFilename(pos.Filename()),
				Line:   int(pos.Line),
				Column: int(pos.Col),
			})
		}
		lo, hi := handles.Page(len(all), req.Arguments.StartFrame, req.Arguments.Levels)
		frames = all[lo:hi]
	})
	if err != nil {
		return nil, err
	}
	return &dap.StackTraceResponse{
		Body: dap.StackTraceResponseBody{
			StackFrames: frames,
			TotalFrames: total,
		},
	}, nil
}

// Scopes returns Locals, Free Vars, Globals, and Predeclared scopes for a frame.
func (a *Adapter) Scopes(_ context.Context, _ *server.Session, req *dap.ScopesRequest) (*dap.ScopesResponse, error) {
	var scopes []dap.Scope
	err := a.withPaused(func(p *pausedContext) {
		actualIdx := req.Arguments.FrameId + p.frameSkip
		if actualIdx < p.frameSkip || actualIdx >= p.thread.CallStackDepth() {
			return
		}
		fr := p.thread.DebugFrame(actualIdx)
		starFn, ok := fr.Callable().(*starlark.Function)
		if !ok {
			return
		}

		addScope := func(name string, count int, expensive bool) {
			ref := a.varHandles.Create(varHandle{
				isScope:   true,
				frameIdx:  actualIdx,
				scopeName: name,
			})
			scopes = append(scopes, dap.Scope{
				Name:               name,
				VariablesReference: ref,
				NamedVariables:     count,
				Expensive:          expensive,
			})
		}

		addScope("Locals", fr.NumLocals(), false)
		if starFn.NumFreeVars() > 0 {
			addScope("Free Vars", starFn.NumFreeVars(), false)
		}
		addScope("Globals", len(starFn.Globals()), false)
		addScope("Predeclared", len(starFn.Module().Predeclared()), true)
	})
	if err != nil {
		return nil, err
	}
	return &dap.ScopesResponse{
		Body: dap.ScopesResponseBody{Scopes: scopes},
	}, nil
}

// Variables expands a scope or compound Starlark value lazily with paging.
func (a *Adapter) Variables(_ context.Context, _ *server.Session, req *dap.VariablesRequest) (*dap.VariablesResponse, error) {
	h, ok := a.varHandles.Get(req.Arguments.VariablesReference)
	if !ok {
		return nil, server.SilentError(server.ErrInvalidArgs, "unknown variablesReference")
	}

	var vars []dap.Variable
	err := a.withPaused(func(p *pausedContext) {
		if h.isScope {
			vars = a.expandScope(p, h.frameIdx, h.scopeName, req.Arguments.Start, req.Arguments.Count)
		} else {
			vars = a.expandValue(h.value, h.frameIdx, req.Arguments.Start, req.Arguments.Count)
		}
	})
	if err != nil {
		return nil, err
	}
	return &dap.VariablesResponse{
		Body: dap.VariablesResponseBody{Variables: vars},
	}, nil
}

// Evaluate handles Debug Console (:sky commands or Starlark expressions), watch,
// and hover evaluations in any selected stack frame.
func (a *Adapter) Evaluate(ctx context.Context, _ *server.Session, req *dap.EvaluateRequest) (*dap.EvaluateResponse, error) {
	expr := strings.TrimSpace(req.Arguments.Expression)
	if req.Arguments.Context == "repl" {
		out, err := a.cmdRouter.Dispatch(ctx, expr)
		if err == nil {
			return &dap.EvaluateResponse{
				Body: dap.EvaluateResponseBody{Result: out},
			}, nil
		}
		if !errors.Is(err, console.ErrNotCommand) {
			return nil, server.UserError(server.ErrEvalFailed, err.Error())
		}
	}

	var (
		val     starlark.Value
		evalErr error
	)
	err := a.withPaused(func(p *pausedContext) {
		actualIdx := req.Arguments.FrameId + p.frameSkip
		if actualIdx < p.frameSkip || actualIdx >= p.thread.CallStackDepth() {
			actualIdx = p.frameSkip
		}
		val, evalErr = a.evalInFrame(p.thread, actualIdx, expr)
	})
	if err != nil {
		return nil, err
	}
	if evalErr != nil {
		// Hover and watch misses must not trigger modal dialogs (Delve ShowUser discipline).
		if req.Arguments.Context == "hover" || req.Arguments.Context == "watch" {
			return nil, server.SilentError(server.ErrEvalFailed, evalErr.Error())
		}
		return nil, server.UserError(server.ErrEvalFailed, evalErr.Error())
	}

	v := a.formatVariable("", val, req.Arguments.FrameId)
	return &dap.EvaluateResponse{
		Body: dap.EvaluateResponseBody{
			Result:             v.Value,
			Type:               v.Type,
			VariablesReference: v.VariablesReference,
			IndexedVariables:   v.IndexedVariables,
			NamedVariables:     v.NamedVariables,
		},
	}, nil
}

// Continue resumes Starlark execution without stepping.
func (a *Adapter) Continue(_ context.Context, sess *server.Session, _ *dap.ContinueRequest) (*dap.ContinueResponse, error) {
	if err := a.ensurePaused(); err != nil {
		return nil, err
	}
	sess.Defer(func() {
		_ = sess.SendContinued(mainThreadID, true)
		_ = a.resume(resumeAction{resume: true, step: stepNone})
	})
	return &dap.ContinueResponse{
		Body: dap.ContinueResponseBody{AllThreadsContinued: true},
	}, nil
}

// Next steps over to the next statement at or above the current call depth.
func (a *Adapter) Next(_ context.Context, sess *server.Session, _ *dap.NextRequest) (*dap.NextResponse, error) {
	if err := a.ensurePaused(); err != nil {
		return nil, err
	}
	sess.Defer(func() {
		_ = sess.SendContinued(mainThreadID, true)
		_ = a.resume(resumeAction{resume: true, step: stepOver})
	})
	return &dap.NextResponse{}, nil
}

// StepIn steps into the next executed statement (including inside callees).
func (a *Adapter) StepIn(_ context.Context, sess *server.Session, _ *dap.StepInRequest) (*dap.StepInResponse, error) {
	if err := a.ensurePaused(); err != nil {
		return nil, err
	}
	sess.Defer(func() {
		_ = sess.SendContinued(mainThreadID, true)
		_ = a.resume(resumeAction{resume: true, step: stepIn})
	})
	return &dap.StepInResponse{}, nil
}

// StepOut runs until execution returns to a caller frame.
func (a *Adapter) StepOut(_ context.Context, sess *server.Session, _ *dap.StepOutRequest) (*dap.StepOutResponse, error) {
	if err := a.ensurePaused(); err != nil {
		return nil, err
	}
	sess.Defer(func() {
		_ = sess.SendContinued(mainThreadID, true)
		_ = a.resume(resumeAction{resume: true, step: stepOut})
	})
	return &dap.StepOutResponse{}, nil
}

// Pause requests that execution stop at the next statement boundary.
func (a *Adapter) Pause(_ context.Context, _ *server.Session, _ *dap.PauseRequest) (*dap.PauseResponse, error) {
	a.pauseReq.Store(true)
	return &dap.PauseResponse{}, nil
}

// Source serves virtual/synthetic source content referenced by sourceReference.
func (a *Adapter) Source(_ context.Context, _ *server.Session, req *dap.SourceRequest) (*dap.SourceResponse, error) {
	ref := req.Arguments.SourceReference
	if ref == 0 && req.Arguments.Source != nil {
		ref = req.Arguments.Source.SourceReference
	}
	content, ok := a.srcHandles.Get(ref)
	if !ok {
		return nil, server.SilentError(server.ErrInvalidArgs, fmt.Sprintf("unknown sourceReference %d", ref))
	}
	return &dap.SourceResponse{
		Body: dap.SourceResponseBody{
			Content:  content,
			MimeType: "text/x-starlark",
		},
	}, nil
}

// Terminate cancels any running or paused Starlark execution.
func (a *Adapter) Terminate(_ context.Context, _ *server.Session, _ *dap.TerminateRequest) (*dap.TerminateResponse, error) {
	a.stopExecution()
	return &dap.TerminateResponse{}, nil
}

// Disconnect cancels execution and waits for clean teardown.
func (a *Adapter) Disconnect(_ context.Context, _ *server.Session, _ *dap.DisconnectRequest) (*dap.DisconnectResponse, error) {
	a.stopExecution()
	return &dap.DisconnectResponse{}, nil
}

func (a *Adapter) stopExecution() {
	if a.terminated.Swap(true) {
		return
	}
	a.mu.Lock()
	th := a.thread
	done := a.execDone
	cancelCh := a.cancelPause
	a.mu.Unlock()

	if th != nil {
		th.Cancel("debugger terminated")
	}
	close(cancelCh)

	if done != nil {
		<-done
	}
}

func (a *Adapter) withPaused(fn func(p *pausedContext)) error {
	a.mu.Lock()
	paused := a.paused
	cancelCh := a.cancelPause
	a.mu.Unlock()
	if !paused {
		return server.SilentError(server.ErrInvalidState, "thread is not paused")
	}

	reply := make(chan struct{})
	cmd := evalCmd{
		fn: func(p *pausedContext) resumeAction {
			fn(p)
			close(reply)
			return resumeAction{}
		},
	}

	select {
	case a.cmdCh <- cmd:
	case <-cancelCh:
		return server.SilentError(server.ErrInvalidState, "debug session terminated")
	}

	select {
	case <-reply:
		return nil
	case <-cancelCh:
		return server.SilentError(server.ErrInvalidState, "debug session terminated")
	}
}

func (a *Adapter) ensurePaused() error {
	a.mu.Lock()
	paused := a.paused
	a.mu.Unlock()
	if !paused {
		return server.SilentError(server.ErrInvalidState, "thread is not paused")
	}
	return nil
}

func (a *Adapter) resume(action resumeAction) error {
	a.mu.Lock()
	paused := a.paused
	cancelCh := a.cancelPause
	a.mu.Unlock()
	if !paused {
		return server.SilentError(server.ErrInvalidState, "thread is not paused")
	}

	reply := make(chan struct{})
	cmd := evalCmd{
		fn: func(p *pausedContext) resumeAction {
			a.varHandles.Reset()
			effectiveDepth := p.thread.CallStackDepth() - p.frameSkip
			action.stepDepth = effectiveDepth
			close(reply)
			return action
		},
	}

	select {
	case a.cmdCh <- cmd:
	case <-cancelCh:
		return server.SilentError(server.ErrInvalidState, "debug session terminated")
	}

	select {
	case <-reply:
		return nil
	case <-cancelCh:
		return server.SilentError(server.ErrInvalidState, "debug session terminated")
	}
}

func (a *Adapter) resolveLaunchPath(program, cwd string) string {
	mapped := a.pathMapper.ToServer(program)
	if !filepath.IsAbs(mapped) && cwd != "" {
		mapped = filepath.Join(cwd, mapped)
	}
	return canonicalPath(mapped)
}

func (a *Adapter) sourceForFilename(filename string) *dap.Source {
	if filename == "" {
		return nil
	}
	if _, err := os.Stat(filename); err != nil {
		// Synthetic / virtual source: register if not already stored.
		ref := a.srcHandles.Create(fmt.Sprintf("# virtual source: %s\n", filename))
		return &dap.Source{
			Name:            filename,
			SourceReference: ref,
		}
	}
	clientPath := a.pathMapper.ToClient(filename)
	return &dap.Source{
		Name: filepath.Base(clientPath),
		Path: clientPath,
	}
}

func (a *Adapter) predeclared() starlark.StringDict {
	return starlark.StringDict{
		"json":       starjson.Module,
		"math":       math.Module,
		"time":       time.Module,
		"struct":     starlark.NewBuiltin("struct", starlarkstruct.Make),
		"breakpoint": a.makeBreakpointBuiltin(),
	}
}

func (a *Adapter) fileOptions() *syntax.FileOptions {
	a.mu.Lock()
	recursion := a.launch.Recursion
	a.mu.Unlock()
	return &syntax.FileOptions{
		Set:               true,
		While:             true,
		TopLevelControl:   true,
		GlobalReassign:    true,
		LoadBindsGlobally: true,
		Recursion:         recursion,
	}
}

func (a *Adapter) ensureStatementLines(serverPath string) ([]int, error) {
	a.mu.Lock()
	if lines, ok := a.stmtLines[serverPath]; ok {
		a.mu.Unlock()
		return lines, nil
	}
	a.mu.Unlock()

	src, err := os.ReadFile(serverPath)
	if err != nil {
		return nil, err
	}
	pre := a.predeclared()
	markers := starlark.CompileOptions{StatementCoverage: true}
	_, prog, err := starlark.SourceProgramWithCompileOptions(a.fileOptions(), markers, serverPath, src, pre.Has)
	if err != nil {
		return nil, err
	}

	lineSet := make(map[int]struct{})
	for _, pos := range prog.StatementPositions() {
		lineSet[int(pos.Line)] = struct{}{}
	}
	lines := make([]int, 0, len(lineSet))
	for ln := range lineSet {
		lines = append(lines, ln)
	}
	sort.Ints(lines)

	a.mu.Lock()
	a.stmtLines[serverPath] = lines
	if !slices.Contains(a.loadedPaths, serverPath) {
		a.loadedPaths = append(a.loadedPaths, serverPath)
		sort.Strings(a.loadedPaths)
	}
	a.mu.Unlock()
	return lines, nil
}

func snapLine(sortedLines []int, requested int) (int, bool) {
	idx, found := slices.BinarySearch(sortedLines, requested)
	if found {
		return sortedLines[idx], true
	}
	if idx < len(sortedLines) {
		return sortedLines[idx], true
	}
	return 0, false
}

func canonicalPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return resolved
}
