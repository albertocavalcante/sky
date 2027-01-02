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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/albertocavalcante/dap-go/console"
	"github.com/albertocavalcante/dap-go/handles"
	"github.com/albertocavalcante/dap-go/pathmap"
	"github.com/albertocavalcante/dap-go/server"
	"github.com/albertocavalcante/sky/internal/starlark/tester"
	"github.com/google/go-dap"
	starjson "go.starlark.net/lib/json"
	"go.starlark.net/lib/math"
	"go.starlark.net/lib/time"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

const (
	mainThreadID             = 1
	maxValueLen              = 4096
	defaultEvalMaxSteps      = 1_000_000
	exceptionFilterAssertion = "assertion"
)

// LaunchArgs defines the JSON launch arguments accepted by Adapter.Launch.
type LaunchArgs struct {
	Program         string         `json:"program"`
	Cwd             string         `json:"cwd,omitempty"`
	Mode            string         `json:"mode,omitempty"` // "", "run", or "test"
	TestName        string         `json:"testName,omitempty"`
	Stubs           []string       `json:"stubs,omitempty"`
	Preludes        []string       `json:"preludes,omitempty"`
	UseTestFixtures bool           `json:"useTestFixtures,omitempty"`
	UseTestConfig   bool           `json:"useTestConfig,omitempty"`
	StopOnEntry     bool           `json:"stopOnEntry,omitempty"`
	NoDebug         bool           `json:"noDebug,omitempty"`
	Recursion       bool           `json:"recursion,omitempty"`
	SubstitutePath  []pathmap.Rule `json:"substitutePath,omitempty"`

	// skytest searches beside the selected file, even when it is a symlink.
	// Program is canonicalized separately for breakpoints and source identity.
	fixtureProgram, fixtureCwd string
}

type stepKind int

const (
	stepNone stepKind = iota
	stepIn
	stepOver
	stepOut
)

type hitCondOp struct {
	op    string // "", "==", ">=", "<=", ">", "<", "%"
	count int
}

type lineBreakpoint struct {
	line       int
	condition  string
	hitCond    hitCondOp
	logMessage string
	hits       int
}

type functionBreakpoint struct {
	id         int
	fileFilter string
	name       string
	condition  string
	hitCond    hitCondOp
	hits       int
}

type exceptionState struct {
	id          string
	description string
}

type rawFileBPs struct {
	clientPath string
	bps        []dap.SourceBreakpoint
	ids        []int
	lastResp   []dap.Breakpoint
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

// position returns where frame i is. The frame that stopped can report the end of the
// statement before, so its position comes from the stop.
func (p *pausedContext) position(i int) syntax.Position {
	if i == p.frameSkip && p.pos.IsValid() {
		return p.pos
	}
	return p.thread.DebugFrame(i).Position()
}

// pauseState isolates one stop's command channel and lifetime signal so
// overlapping requests from a stale stop fail promptly when execution resumes.
type pauseState struct {
	cmdCh chan evalCmd
	done  chan struct{}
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

	// Serialize replacement and re-verification of source breakpoints when
	// launch arguments or the test environment become available.
	bpMu               sync.Mutex
	mu                 sync.Mutex
	setupCancel        context.CancelFunc
	testEnv            starlark.StringDict
	configPending      bool
	stubLog            *tester.StubLog // execution goroutine only
	sess               *server.Session
	launch             LaunchArgs
	launched           bool
	running            bool
	suppressExitEvents bool
	exitSent           bool

	terminated       atomic.Bool // set once, with mu held; read at every instruction
	pauseReq         atomic.Bool
	hasBPs           atomic.Bool
	hasFnBPs         atomic.Bool
	stepping         atomic.Bool
	breakOnAssertion atomic.Bool
	inAssertFails    atomic.Int32

	stepMode         stepKind
	stepDepth        int
	stopReason       string
	nextBPID         int
	breakpoints      map[string]map[int][]*lineBreakpoint // canonical server path -> line -> bps
	fnBreakpoints    []*functionBreakpoint
	rawBPs           map[string]rawFileBPs            // clientPath -> raw requested BPs for re-resolution after launch
	stmtLines        map[string][]int                 // canonical server path -> sorted executable lines
	compScopes       map[string]map[lineCol]compScope // canonical server path -> scopes of comprehension variables
	canonCache       sync.Map                         // raw path -> canonical path (avoids per-statement EvalSymlinks)
	loadedPaths      []string
	modules          map[string]*loadedModule
	lastException    *exceptionState
	pendingFnEntries map[int]*starlark.Function // single Starlark execution goroutine only

	pathMapper *pathmap.Mapper
	varHandles *handles.Map[varHandle]
	srcHandles *handles.Map[string]
	cmdRouter  *console.Router

	thread      *starlark.Thread
	evalThread  *starlark.Thread
	activePause *pauseState
	execDone    chan struct{}
}

type loadedModule struct {
	globals starlark.StringDict
	err     error
}

// NewAdapter constructs a fresh Starlark DAP handler for one debug session.
func NewAdapter() *Adapter {
	a := &Adapter{
		breakpoints:      make(map[string]map[int][]*lineBreakpoint),
		rawBPs:           make(map[string]rawFileBPs),
		stmtLines:        make(map[string][]int),
		compScopes:       make(map[string]map[lineCol]compScope),
		modules:          make(map[string]*loadedModule),
		pendingFnEntries: make(map[int]*starlark.Function),
		pathMapper:       pathmap.New(),
		varHandles:       handles.New[varHandle](),
		srcHandles:       handles.New[string](),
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
			SupportsFunctionBreakpoints:           true,
			SupportsConditionalBreakpoints:        true,
			SupportsHitConditionalBreakpoints:     true,
			SupportsEvaluateForHovers:             true,
			SupportsExceptionInfoRequest:          true,
			SupportsLoadedSourcesRequest:          true,
			SupportsLogPoints:                     true,
			SupportsTerminateRequest:              true,
			SupportsSingleThreadExecutionRequests: true,
			ExceptionBreakpointFilters: []dap.ExceptionBreakpointsFilter{
				{
					Filter:      exceptionFilterAssertion,
					Label:       "Assertion failures",
					Description: "Pause before unwinding when an assert.* check fails in test mode (outside assert.fails).",
					Default:     false,
				},
			},
		},
	}, nil
}

// Launch validates launch arguments once, configures path substitution, and
// re-resolves any breakpoints registered prior to launch.
func (a *Adapter) Launch(_ context.Context, sess *server.Session, req *dap.LaunchRequest) (*dap.LaunchResponse, error) {
	var args LaunchArgs
	if len(req.Arguments) > 0 {
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			return nil, server.UserError(server.ErrInvalidArgs, fmt.Sprintf("invalid launch arguments: %v", err))
		}
		// Struct decoding folds case, but the editor checks workspace trust
		// against the exact launch key. Never accept an alias for this grant.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(req.Arguments, &fields); err != nil {
			return nil, server.UserError(server.ErrInvalidArgs, fmt.Sprintf("invalid launch arguments: %v", err))
		}
		for key := range fields {
			if key != "useTestFixtures" && strings.EqualFold(key, "useTestFixtures") {
				return nil, server.UserError(server.ErrInvalidArgs, "spell the fixture option exactly as useTestFixtures")
			}
		}
	}
	if strings.TrimSpace(args.Program) == "" {
		return nil, server.UserError(server.ErrInvalidArgs, "launch requires a non-empty \"program\" path")
	}
	args.Mode = strings.TrimSpace(args.Mode)
	args.TestName = strings.TrimSpace(args.TestName)
	if args.Mode != "" && args.Mode != "run" && args.Mode != "test" {
		return nil, server.UserError(server.ErrInvalidArgs, fmt.Sprintf("unsupported launch mode %q (want \"run\" or \"test\")", args.Mode))
	}
	if args.Mode == "run" && args.TestName != "" {
		return nil, server.UserError(server.ErrInvalidArgs, "cannot specify \"testName\" when mode is \"run\"")
	}
	if args.TestName != "" && !args.UseTestConfig && !strings.HasPrefix(args.TestName, "test_") {
		return nil, server.UserError(server.ErrInvalidArgs, fmt.Sprintf("invalid testName %q: testName must begin with \"test_\"", args.TestName))
	}
	if args.Mode == "" {
		if args.TestName != "" {
			args.Mode = "test"
		} else {
			args.Mode = "run"
		}
	}

	// Validate program path using a candidate mapper before mutating session state.
	candidateMapper := pathmap.New(args.SubstitutePath...)
	args.Cwd = candidateMapper.ToServer(args.Cwd)
	mappedProgram := candidateMapper.ToServer(args.Program)
	if !filepath.IsAbs(mappedProgram) && args.Cwd != "" {
		mappedProgram = filepath.Join(args.Cwd, mappedProgram)
	}
	if args.UseTestFixtures {
		absolute, err := filepath.Abs(mappedProgram)
		if err != nil {
			return nil, server.UserError(server.ErrInvalidArgs, fmt.Sprintf("cannot resolve program path: %v", err))
		}
		mappedProgram = absolute
	}
	program := canonicalPath(mappedProgram)
	if _, err := os.Stat(program); err != nil {
		return nil, server.UserError(server.ErrInvalidArgs, fmt.Sprintf("program %q not accessible: %v", program, err))
	}

	if args.UseTestFixtures && args.Mode != "test" {
		return nil, server.UserError(server.ErrInvalidArgs, "useTestFixtures requires test mode")
	}
	if args.UseTestConfig && args.Mode != "test" {
		return nil, server.UserError(server.ErrInvalidArgs, "useTestConfig requires test mode")
	}

	resolveFiles := func(kind string, paths []string) error {
		if len(paths) > 0 && args.Mode != "test" {
			return server.UserError(server.ErrInvalidArgs, kind+" require test mode")
		}
		for i, path := range paths {
			mapped := candidateMapper.ToServer(path)
			if !filepath.IsAbs(mapped) && args.Cwd != "" {
				mapped = filepath.Join(args.Cwd, mapped)
			}
			path = canonicalPath(mapped)
			if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
				return server.UserError(server.ErrInvalidArgs, fmt.Sprintf("%s[%d] must name an accessible regular file: %q", kind, i, path))
			}
			paths[i] = path
		}
		return nil
	}
	if err := resolveFiles("stubs", args.Stubs); err != nil {
		return nil, err
	}
	if err := resolveFiles("preludes", args.Preludes); err != nil {
		return nil, err
	}

	a.bpMu.Lock()
	defer a.bpMu.Unlock()

	a.mu.Lock()
	if a.terminated.Load() {
		a.mu.Unlock()
		return nil, server.UserError(server.ErrInvalidState, "debug session is terminated")
	}
	if a.launched {
		a.mu.Unlock()
		return nil, server.UserError(server.ErrInvalidState, "launch has already been configured for this session")
	}

	a.sess = sess
	for _, r := range args.SubstitutePath {
		a.pathMapper.Add(r.Client, r.Server)
	}
	args.Program = program
	args.fixtureProgram = mappedProgram
	args.fixtureCwd = args.Cwd
	a.launch = args
	a.configPending = args.UseTestConfig
	a.launched = true
	if args.StopOnEntry && !args.NoDebug {
		a.stepMode = stepIn
		a.stopReason = "entry"
		a.stepping.Store(true)
	}

	clear(a.stmtLines)
	clear(a.compScopes)
	a.mu.Unlock()

	_, _ = a.ensureStatementLines(program)
	if changed := a.refreshBreakpoints(""); len(changed) > 0 {
		sess.Defer(func() { sendBreakpointChanges(sess, changed) })
	}
	return &dap.LaunchResponse{}, nil
}

// refreshBreakpoints requires bpMu. Keep the original IDs so clients can
// update pending breakpoints in place. An empty path refreshes every file.
func (a *Adapter) refreshBreakpoints(path string) []dap.Breakpoint {
	a.mu.Lock()
	earlyBPs := make([]rawFileBPs, 0, len(a.rawBPs))
	for _, entry := range a.rawBPs {
		earlyBPs = append(earlyBPs, entry)
	}
	if path == "" {
		// A new path mapping can invalidate every pre-launch entry.
		clear(a.breakpoints)
		a.hasBPs.Store(false)
	}
	a.mu.Unlock()

	var changed []dap.Breakpoint
	for _, entry := range earlyBPs {
		if path != "" && canonicalPath(a.pathMapper.ToServer(entry.clientPath)) != path {
			continue // Preserve hit counts in other files.
		}
		updated := a.applyFileBreakpoints(entry.clientPath, entry.bps, entry.ids)
		a.mu.Lock()
		if cur, ok := a.rawBPs[entry.clientPath]; ok {
			cur.lastResp = slices.Clone(updated)
			a.rawBPs[entry.clientPath] = cur
		}
		a.mu.Unlock()
		for i, nb := range updated {
			if i >= len(entry.lastResp) || breakpointChanged(entry.lastResp[i], nb) {
				changed = append(changed, nb)
			}
		}
	}
	return changed
}

func sendBreakpointChanges(sess *server.Session, changed []dap.Breakpoint) {
	for _, bp := range changed {
		_ = sess.SendEvent(&dap.BreakpointEvent{
			Event: dap.Event{Event: "breakpoint"},
			Body:  dap.BreakpointEventBody{Reason: "changed", Breakpoint: bp},
		})
	}
}

// SetBreakpoints registers and verifies breakpoints for a source file by
// snapping requested lines to compiler-emitted executable statement lines.
func (a *Adapter) SetBreakpoints(_ context.Context, _ *server.Session, req *dap.SetBreakpointsRequest) (*dap.SetBreakpointsResponse, error) {
	a.bpMu.Lock()
	defer a.bpMu.Unlock()
	clientPath := req.Arguments.Source.Path
	requested := slices.Clone(req.Arguments.Breakpoints)

	a.mu.Lock()
	ids := make([]int, len(requested))
	for i := range requested {
		a.nextBPID++
		ids[i] = a.nextBPID
	}
	a.mu.Unlock()

	respBPs := a.applyFileBreakpoints(clientPath, requested, ids)

	a.mu.Lock()
	a.rawBPs[clientPath] = rawFileBPs{
		clientPath: clientPath,
		bps:        requested,
		ids:        ids,
		lastResp:   slices.Clone(respBPs),
	}
	a.mu.Unlock()

	return &dap.SetBreakpointsResponse{
		Body: dap.SetBreakpointsResponseBody{
			Breakpoints: respBPs,
		},
	}, nil
}

// SetFunctionBreakpoints registers function-entry breakpoints by function name
// (or optional "file.bzl:func_name" basename-qualified form), with optional
// condition and hitCondition expressions. Verified: true indicates that the
// breakpoint specification is syntactically valid and armed for runtime
// function entries (including functions in lazily loaded modules).
func (a *Adapter) SetFunctionBreakpoints(_ context.Context, _ *server.Session, req *dap.SetFunctionBreakpointsRequest) (*dap.SetFunctionBreakpointsResponse, error) {
	requested := req.Arguments.Breakpoints
	respBPs := make([]dap.Breakpoint, 0, len(requested))
	valid := make([]*functionBreakpoint, 0, len(requested))

	a.mu.Lock()
	for _, fbp := range requested {
		a.nextBPID++
		bpID := a.nextBPID

		fileFilter, name, err := parseFunctionBreakpointSpec(fbp.Name)
		if err != nil {
			respBPs = append(respBPs, dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Message:  err.Error(),
			})
			continue
		}
		hc, hcErr := parseHitCondition(fbp.HitCondition)
		if hcErr != nil {
			respBPs = append(respBPs, dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Message:  hcErr.Error(),
			})
			continue
		}

		valid = append(valid, &functionBreakpoint{
			id:         bpID,
			fileFilter: fileFilter,
			name:       name,
			condition:  strings.TrimSpace(fbp.Condition),
			hitCond:    hc,
		})
		respBPs = append(respBPs, dap.Breakpoint{
			Id:       bpID,
			Verified: true,
		})
	}
	a.fnBreakpoints = valid
	a.hasFnBPs.Store(len(valid) > 0)
	a.mu.Unlock()

	return &dap.SetFunctionBreakpointsResponse{
		Body: dap.SetFunctionBreakpointsResponseBody{
			Breakpoints: respBPs,
		},
	}, nil
}

// SetExceptionBreakpoints enables or disables breaking on Starlark test
// assertion failures before the failing call frame unwinds.
func (a *Adapter) SetExceptionBreakpoints(_ context.Context, _ *server.Session, req *dap.SetExceptionBreakpointsRequest) (*dap.SetExceptionBreakpointsResponse, error) {
	enabled := slices.Contains(req.Arguments.Filters, exceptionFilterAssertion)
	if !enabled {
		for _, opt := range req.Arguments.FilterOptions {
			if opt.FilterId == exceptionFilterAssertion {
				enabled = true
				break
			}
		}
	}
	a.breakOnAssertion.Store(enabled)
	return &dap.SetExceptionBreakpointsResponse{}, nil
}

// HandleRequest implements dap-go/server.FallbackHandler for additional DAP
// commands (exceptionInfo, loadedSources).
func (a *Adapter) HandleRequest(_ context.Context, _ *server.Session, msg dap.RequestMessage) (dap.ResponseMessage, error) {
	switch req := msg.(type) {
	case *dap.ExceptionInfoRequest:
		if req.Arguments.ThreadId != mainThreadID {
			return nil, server.SilentError(server.ErrInvalidArgs, fmt.Sprintf("unknown threadId %d", req.Arguments.ThreadId))
		}
		a.mu.Lock()
		active := a.activePause != nil
		var exc exceptionState
		hasExc := active && a.lastException != nil
		if hasExc {
			exc = *a.lastException
		}
		a.mu.Unlock()
		if !hasExc {
			return nil, server.SilentError(server.ErrInvalidState, "no active exception")
		}
		return &dap.ExceptionInfoResponse{
			Body: dap.ExceptionInfoResponseBody{
				ExceptionId: exc.id,
				Description: exc.description,
				BreakMode:   "always",
			},
		}, nil

	case *dap.LoadedSourcesRequest:
		a.mu.Lock()
		paths := slices.Clone(a.loadedPaths)
		a.mu.Unlock()
		sources := make([]dap.Source, 0, len(paths))
		for _, p := range paths {
			if src := a.sourceForFilename(p); src != nil {
				sources = append(sources, *src)
			}
		}
		return &dap.LoadedSourcesResponse{
			Body: dap.LoadedSourcesResponseBody{
				Sources: sources,
			},
		}, nil

	default:
		return nil, server.MethodNotSupported(msg.GetRequest().Command)
	}
}

func parseFunctionBreakpointSpec(raw string) (fileFilter, name string, err error) {
	spec := strings.TrimSpace(raw)
	if spec == "" {
		return "", "", fmt.Errorf("function name must not be empty")
	}
	if idx := strings.LastIndex(spec, ":"); idx >= 0 {
		fileFilter = strings.TrimSpace(spec[:idx])
		name = strings.TrimSpace(spec[idx+1:])
		if fileFilter == "" || name == "" {
			return "", "", fmt.Errorf("invalid function breakpoint %q: want \"func\" or \"file.bzl:func\"", raw)
		}
		if strings.ContainsAny(fileFilter, "/\\:") {
			return "", "", fmt.Errorf("file filter %q must be a plain basename (e.g. \"lib.bzl:func\")", fileFilter)
		}
		return fileFilter, name, nil
	}
	return "", spec, nil
}

func breakpointChanged(prev, next dap.Breakpoint) bool {
	if prev.Verified != next.Verified || prev.Line != next.Line || prev.Message != next.Message {
		return true
	}
	var prevPath, nextPath string
	if prev.Source != nil {
		prevPath = prev.Source.Path
	}
	if next.Source != nil {
		nextPath = next.Source.Path
	}
	return prevPath != nextPath
}

func (a *Adapter) applyFileBreakpoints(clientPath string, requested []dap.SourceBreakpoint, ids []int) []dap.Breakpoint {
	serverPath := canonicalPath(a.pathMapper.ToServer(clientPath))
	lines, compileErr := a.ensureStatementLines(serverPath)

	fileBPs := make(map[int][]*lineBreakpoint)
	respBPs := make([]dap.Breakpoint, 0, len(requested))

	for i, sbp := range requested {
		bpID := 0
		if i < len(ids) {
			bpID = ids[i]
		}
		if compileErr != nil {
			respBPs = append(respBPs, dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Line:     sbp.Line,
				Message:  compileErr.Error(),
			})
			continue
		}
		snapped, ok := snapLine(lines, sbp.Line)
		if !ok {
			respBPs = append(respBPs, dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Line:     sbp.Line,
				Message:  fmt.Sprintf("no executable statement at or after line %d", sbp.Line),
			})
			continue
		}

		hc, hcErr := parseHitCondition(sbp.HitCondition)
		if hcErr != nil {
			respBPs = append(respBPs, dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Line:     snapped,
				Message:  hcErr.Error(),
			})
			continue
		}

		bp := &lineBreakpoint{
			line:       snapped,
			condition:  strings.TrimSpace(sbp.Condition),
			hitCond:    hc,
			logMessage: sbp.LogMessage,
		}
		fileBPs[snapped] = append(fileBPs[snapped], bp)
		respBPs = append(respBPs, dap.Breakpoint{
			Id:       bpID,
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

	return respBPs
}

// ConfigurationDone starts executing the launched Starlark program.
func (a *Adapter) ConfigurationDone(_ context.Context, sess *server.Session, _ *dap.ConfigurationDoneRequest) (*dap.ConfigurationDoneResponse, error) {
	a.mu.Lock()
	if a.terminated.Load() {
		a.mu.Unlock()
		return nil, server.UserError(server.ErrInvalidState, "debug session is terminated")
	}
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
	a.mu.Unlock()

	// The server drops deferred work if the client is already gone, so only
	// a run that really starts may be waited for.
	sess.Defer(func() {
		a.mu.Lock()
		a.execDone = make(chan struct{})
		a.mu.Unlock()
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
			pos := p.position(i)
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
		if req.Arguments.FrameId < 0 || actualIdx < p.frameSkip || actualIdx >= p.thread.CallStackDepth() {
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

		locals := a.localsInScope(fr, p.position(actualIdx))
		addScope("Locals", len(locals), false)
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
	var (
		vars   []dap.Variable
		notFnd bool
	)
	err := a.withPaused(func(p *pausedContext) {
		h, ok := a.varHandles.Get(req.Arguments.VariablesReference)
		if !ok {
			notFnd = true
			return
		}
		if h.isScope {
			vars = a.expandScope(p, h.frameIdx, h.scopeName, req.Arguments.Start, req.Arguments.Count)
		} else {
			vars = a.expandValue(h.value, h.frameIdx, req.Arguments.Start, req.Arguments.Count)
		}
	})
	if err != nil {
		return nil, err
	}
	if notFnd {
		return nil, server.SilentError(server.ErrInvalidArgs, "unknown variablesReference")
	}
	return &dap.VariablesResponse{
		Body: dap.VariablesResponseBody{Variables: vars},
	}, nil
}

// Evaluate handles Debug Console (:sky commands or Starlark expressions), watch,
// and hover evaluations in any selected stack frame. Hover requests are
// restricted to side-effect-free member/index expressions.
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

	if req.Arguments.Context == "hover" {
		if !isSafeHoverExpr(expr) {
			return nil, server.SilentError(server.ErrEvalFailed, "expression is not side-effect free for hover evaluation")
		}
	}

	var (
		formatted dap.Variable
		evalErr   error
	)
	err := a.withPaused(func(p *pausedContext) {
		actualIdx := req.Arguments.FrameId + p.frameSkip
		if req.Arguments.FrameId < 0 || actualIdx < p.frameSkip || actualIdx >= p.thread.CallStackDepth() {
			evalErr = fmt.Errorf("invalid frameId %d", req.Arguments.FrameId)
			return
		}
		val, err := a.evalInFrame(p.thread, actualIdx, p.position(actualIdx), expr)
		if err != nil {
			evalErr = err
			return
		}
		formatted = a.formatVariable("", val, actualIdx)
	})
	if err != nil {
		return nil, err
	}
	if evalErr != nil {
		if req.Arguments.Context == "hover" || req.Arguments.Context == "watch" {
			return nil, server.SilentError(server.ErrEvalFailed, evalErr.Error())
		}
		return nil, server.UserError(server.ErrEvalFailed, evalErr.Error())
	}

	return &dap.EvaluateResponse{
		Body: dap.EvaluateResponseBody{
			Result:             formatted.Value,
			Type:               formatted.Type,
			VariablesReference: formatted.VariablesReference,
			IndexedVariables:   formatted.IndexedVariables,
			NamedVariables:     formatted.NamedVariables,
		},
	}, nil
}

// Continue resumes Starlark execution without stepping.
func (a *Adapter) Continue(_ context.Context, sess *server.Session, _ *dap.ContinueRequest) (*dap.ContinueResponse, error) {
	ps, err := a.currentPause()
	if err != nil {
		return nil, err
	}
	sess.Defer(func() {
		_ = a.resume(ps, resumeAction{resume: true, step: stepNone})
	})
	return &dap.ContinueResponse{
		Body: dap.ContinueResponseBody{AllThreadsContinued: true},
	}, nil
}

// Next steps over to the next statement at or above the current call depth.
func (a *Adapter) Next(_ context.Context, sess *server.Session, _ *dap.NextRequest) (*dap.NextResponse, error) {
	ps, err := a.currentPause()
	if err != nil {
		return nil, err
	}
	sess.Defer(func() {
		_ = a.resume(ps, resumeAction{resume: true, step: stepOver})
	})
	return &dap.NextResponse{}, nil
}

// StepIn steps into the next executed statement (including inside callees).
func (a *Adapter) StepIn(_ context.Context, sess *server.Session, _ *dap.StepInRequest) (*dap.StepInResponse, error) {
	ps, err := a.currentPause()
	if err != nil {
		return nil, err
	}
	sess.Defer(func() {
		_ = a.resume(ps, resumeAction{resume: true, step: stepIn})
	})
	return &dap.StepInResponse{}, nil
}

// StepOut runs until execution returns to a caller frame.
func (a *Adapter) StepOut(_ context.Context, sess *server.Session, _ *dap.StepOutRequest) (*dap.StepOutResponse, error) {
	ps, err := a.currentPause()
	if err != nil {
		return nil, err
	}
	sess.Defer(func() {
		_ = a.resume(ps, resumeAction{resume: true, step: stepOut})
	})
	return &dap.StepOutResponse{}, nil
}

// Pause requests that execution stop at the next statement boundary. If
// execution is already paused, the request is satisfied without queuing a
// stale pause for after Continue. Setting pauseReq via sess.Defer guarantees
// PauseResponse is always flushed before the resulting StoppedEvent.
func (a *Adapter) Pause(_ context.Context, sess *server.Session, _ *dap.PauseRequest) (*dap.PauseResponse, error) {
	sess.Defer(func() {
		a.mu.Lock()
		if a.activePause == nil {
			a.pauseReq.Store(true)
		}
		a.mu.Unlock()
	})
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

// Terminate cancels any running or paused Starlark execution and guarantees
// that a single terminated event is emitted once execution stops.
func (a *Adapter) Terminate(_ context.Context, sess *server.Session, _ *dap.TerminateRequest) (*dap.TerminateResponse, error) {
	sess.Defer(func() {
		a.stopExecution(false)
		a.emitExitOnce(sess, 1)
	})
	return &dap.TerminateResponse{}, nil
}

// Disconnect cancels execution, suppresses further exit events, and waits for
// clean teardown.
func (a *Adapter) Disconnect(_ context.Context, _ *server.Session, _ *dap.DisconnectRequest) (*dap.DisconnectResponse, error) {
	a.stopExecution(true)
	return &dap.DisconnectResponse{}, nil
}

func (a *Adapter) emitExitOnce(sess *server.Session, exitCode int) {
	a.mu.Lock()
	if a.exitSent || a.suppressExitEvents {
		a.mu.Unlock()
		return
	}
	a.exitSent = true
	if sess == nil {
		sess = a.sess
	}
	a.mu.Unlock()

	if sess != nil {
		_ = sess.SendExited(exitCode)
		_ = sess.SendTerminated(nil)
	}
}

// Close stops any execution the session left behind. The server calls it when
// the client goes away, including without a disconnect request.
func (a *Adapter) Close() error {
	a.stopExecution(true)
	return nil
}

func (a *Adapter) stopExecution(suppressEvents bool) {
	a.mu.Lock()
	a.terminated.Store(true)
	if suppressEvents {
		a.suppressExitEvents = true
	}
	cancel := a.setupCancel
	th := a.thread
	evalTh := a.evalThread
	ps := a.activePause
	done := a.execDone
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if evalTh != nil {
		evalTh.Cancel("debugger terminated")
	}
	if th != nil {
		th.Cancel("debugger terminated")
	}
	if ps != nil {
		select {
		case ps.cmdCh <- evalCmd{fn: func(_ *pausedContext) resumeAction {
			return resumeAction{terminate: true}
		}}:
		case <-ps.done:
		}
	}
	if done != nil {
		<-done
	}
}

func (a *Adapter) isTerminated() bool {
	return a.terminated.Load()
}

func (a *Adapter) activeThread() *starlark.Thread {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.thread
}

func (a *Adapter) currentPause() (*pauseState, error) {
	a.mu.Lock()
	ps := a.activePause
	a.mu.Unlock()
	if ps == nil {
		return nil, server.SilentError(server.ErrInvalidState, "thread is not paused")
	}
	return ps, nil
}

func (a *Adapter) withPaused(fn func(p *pausedContext)) error {
	ps, err := a.currentPause()
	if err != nil {
		return err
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
	case ps.cmdCh <- cmd:
	case <-ps.done:
		return server.SilentError(server.ErrInvalidState, "thread is no longer paused")
	}

	select {
	case <-reply:
		return nil
	case <-ps.done:
		return server.SilentError(server.ErrInvalidState, "thread is no longer paused")
	}
}

func (a *Adapter) resume(ps *pauseState, action resumeAction) error {
	cmd := evalCmd{
		fn: func(p *pausedContext) resumeAction {
			a.varHandles.Reset()
			action.stepDepth = p.thread.CallStackDepth() - p.frameSkip
			return action
		},
	}

	select {
	case ps.cmdCh <- cmd:
	case <-ps.done:
		return server.SilentError(server.ErrInvalidState, "thread is no longer paused")
	}

	// Wait for pauseLoop to commit activePause=nil, update stepping state,
	// emit ContinuedEvent, and close ps.done before accepting the next request.
	<-ps.done
	return nil
}

func (a *Adapter) cachedCanonicalPath(p string) string {
	if cached, ok := a.canonCache.Load(p); ok {
		return cached.(string)
	}
	resolved := canonicalPath(p)
	a.canonCache.Store(p, resolved)
	return resolved
}

func (a *Adapter) sourceForFilename(filename string) *dap.Source {
	if filename == "" {
		return nil
	}
	if _, err := os.Stat(filename); err != nil {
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
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.testEnv != nil {
		return a.testEnv
	}
	pre := starlark.StringDict{
		"json":       starjson.Module,
		"math":       math.Module,
		"time":       time.Module,
		"struct":     starlark.NewBuiltin("struct", starlarkstruct.Make),
		"breakpoint": a.makeBreakpointBuiltin(),
	}
	if a.launch.Mode == "test" {
		pre["assert"] = a.wrapAssertModule(tester.NewAssertModule())
	}
	return pre
}

// fileOptions returns the language options for files. In test mode they are those of
// skytest, so that a test does not pass here and fail there.
func (a *Adapter) fileOptions() *syntax.FileOptions {
	a.mu.Lock()
	recursion, test := a.launch.Recursion, a.launch.Mode == "test"
	a.mu.Unlock()
	if test {
		options := *syntax.LegacyFileOptions()
		options.Recursion = options.Recursion || recursion
		// Loaded names can be inspected in all frames. removeLoaded removes them from
		// what the file defines.
		options.LoadBindsGlobally = true
		return &options
	}
	return &syntax.FileOptions{
		Set:               true,
		While:             true,
		TopLevelControl:   true,
		GlobalReassign:    true,
		LoadBindsGlobally: true,
		Recursion:         recursion,
	}
}

// A prelude may first execute through load(), before its position in the
// prelude list. Wait for the compiler to see the actual environment.
func (args *LaunchArgs) awaitPreludeCompilation(path string) bool {
	return len(args.Preludes) > 0 && (path == args.Program || slices.Contains(args.Preludes, path))
}

func (a *Adapter) ensureStatementLines(serverPath string) ([]int, error) {
	a.mu.Lock()
	if a.configPending {
		a.mu.Unlock()
		return nil, errors.New("waiting for test config")
	}
	if len(a.launch.Stubs) > 0 && a.testEnv == nil {
		a.mu.Unlock()
		return nil, errors.New("waiting for test stubs")
	}
	if lines, ok := a.stmtLines[serverPath]; ok {
		a.mu.Unlock()
		return lines, nil
	}
	if a.launch.UseTestConfig || a.launch.UseTestFixtures {
		a.mu.Unlock()
		return nil, errors.New("waiting for configured test source")
	}
	if a.launch.awaitPreludeCompilation(serverPath) {
		a.mu.Unlock()
		return nil, errors.New("waiting for test preludes")
	}
	a.mu.Unlock()

	src, err := os.ReadFile(serverPath)
	if err != nil {
		return nil, err
	}
	pre := a.predeclared()
	_, prog, err := a.compile(serverPath, src, true, pre)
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

func parseHitCondition(cond string) (hitCondOp, error) {
	cond = strings.TrimSpace(cond)
	if cond == "" {
		return hitCondOp{}, nil
	}
	if n, err := strconv.Atoi(cond); err == nil {
		if n <= 0 {
			return hitCondOp{}, fmt.Errorf("invalid hitCondition %q: count must be positive", cond)
		}
		return hitCondOp{op: "==", count: n}, nil
	}
	for _, op := range []string{"==", ">=", "<=", ">", "<", "%"} {
		if strings.HasPrefix(cond, op) {
			rhs := strings.TrimSpace(strings.TrimPrefix(cond, op))
			n, err := strconv.Atoi(rhs)
			if err != nil {
				return hitCondOp{}, fmt.Errorf("invalid hitCondition %q: %w", cond, err)
			}
			if op == "%" && n <= 0 {
				return hitCondOp{}, fmt.Errorf("invalid hitCondition %q: modulo divisor must be positive", cond)
			}
			return hitCondOp{op: op, count: n}, nil
		}
	}
	return hitCondOp{}, fmt.Errorf("unsupported hitCondition %q", cond)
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
