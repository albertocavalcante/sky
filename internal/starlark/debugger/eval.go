package debugger

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/albertocavalcante/dap-go/console"
	"github.com/albertocavalcante/dap-go/handles"
	"github.com/albertocavalcante/dap-go/server"
	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/skyconfig/loader"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"github.com/albertocavalcante/sky/internal/starlark/testconfig"
	"github.com/albertocavalcante/sky/internal/starlark/tester"
	"github.com/google/go-dap"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

func (a *Adapter) initConsole() {
	r := console.New(":sky")
	r.Register(console.Command{
		Name:    "sources",
		Aliases: []string{"src"},
		Summary: "List loaded Starlark source files",
		Run: func(_ context.Context, _ []string) (string, error) {
			a.mu.Lock()
			paths := make([]string, len(a.loadedPaths))
			for i, p := range a.loadedPaths {
				paths[i] = a.pathMapper.ToClient(p)
			}
			a.mu.Unlock()
			if len(paths) == 0 {
				return "(no sources loaded)", nil
			}
			return strings.Join(paths, "\n"), nil
		},
	})
	r.Register(console.Command{
		Name:    "steps",
		Summary: "Show Starlark execution steps for the paused thread",
		Run: func(_ context.Context, _ []string) (string, error) {
			var steps uint64
			if err := a.withPaused(func(p *pausedContext) {
				steps = p.thread.ExecutionSteps()
			}); err != nil {
				return "(thread not paused)", nil
			}
			return strconv.FormatUint(steps, 10), nil
		},
	})
	r.Register(console.Command{
		Name:    "substitutePath",
		Aliases: []string{"pathmap"},
		Usage:   "substitutePath [<from> <to> | -clear]",
		Summary: "Inspect or update source path substitution rules",
		Run: func(_ context.Context, args []string) (string, error) {
			switch len(args) {
			case 0:
				rules := a.pathMapper.Rules()
				if len(rules) == 0 {
					return "(no path substitution rules)", nil
				}
				var sb strings.Builder
				for _, r := range rules {
					fmt.Fprintf(&sb, "%s -> %s\n", r.Client, r.Server)
				}
				return strings.TrimRight(sb.String(), "\n"), nil
			case 1:
				if args[0] == "-clear" {
					a.pathMapper.Clear()
					return "cleared path substitution rules", nil
				}
				if a.pathMapper.Remove(args[0]) {
					return fmt.Sprintf("removed rule for %q", args[0]), nil
				}
				return "", fmt.Errorf("no rule found for %q", args[0])
			case 2:
				a.pathMapper.Add(args[0], args[1])
				return fmt.Sprintf("%s -> %s", args[0], args[1]), nil
			default:
				return "", fmt.Errorf("usage: :sky substitutePath [<from> <to> | -clear]")
			}
		},
	})
	a.cmdRouter = r
}

func (a *Adapter) runProgram() {
	defer close(a.execDone)

	a.mu.Lock()
	if a.terminated.Load() {
		sess := a.sess
		a.mu.Unlock()
		a.emitExitOnce(sess, 1)
		return
	}
	sess := a.sess
	launch := a.launch

	thread := &starlark.Thread{
		Name: filepath.Base(launch.Program),
		Print: func(_ *starlark.Thread, msg string) {
			_ = sess.SendOutput("stdout", msg+"\n")
		},
	}
	thread.Load = a.makeLoader(filepath.Dir(launch.Program), launch.NoDebug)
	if !launch.NoDebug {
		thread.OnFunctionEnter = func(fn *starlark.Function) {
			a.onFunctionEnter(thread, fn)
		}
		thread.OnFunctionExit = func(fn *starlark.Function, _ starlark.Value) {
			a.onFunctionExit(thread, fn)
		}
		thread.OnExec = func(fn *starlark.Function, pc uint32) {
			a.onExec(thread, fn, pc)
		}
	}
	a.thread = thread
	ctx, cancel := context.WithCancel(context.Background())
	a.setupCancel = cancel
	a.mu.Unlock()
	defer cancel()

	testPrefix := "test_"
	var loadOptions tester.LoadOptions
	if launch.UseTestConfig {
		var err error
		launch, testPrefix, loadOptions, err = loadTestConfig(ctx, launch)
		if err != nil || a.isTerminated() {
			if err != nil && !a.isTerminated() {
				_ = sess.SendOutput("stderr", fmt.Sprintf("test config: %v\n", err))
			}
			a.emitExitOnce(sess, 1)
			return
		}
		a.bpMu.Lock()
		a.mu.Lock()
		if a.terminated.Load() {
			a.mu.Unlock()
			a.bpMu.Unlock()
			a.emitExitOnce(sess, 1)
			return
		}
		a.launch.Stubs = launch.Stubs
		a.launch.Preludes = launch.Preludes
		a.configPending = false
		a.mu.Unlock()
		if len(launch.Stubs) == 0 {
			sendBreakpointChanges(sess, a.refreshBreakpoints(""))
		}
		a.bpMu.Unlock()
	}

	// Fixture discovery and relative imports follow the path the user selected.
	// Breakpoint lookup separately uses the physical source path.
	program := launch.Program
	if launch.UseTestFixtures {
		program = launch.fixtureProgram
	}
	if launch.UseTestFixtures && !launch.UseTestConfig {
		// With no configured repositories there is nothing to validate.
		loadOptions, _ = testconfig.ResolveLoadOptions(nil, "", nil)
	}
	if launch.UseTestFixtures || launch.UseTestConfig {
		thread.Load = tester.NewModuleLoader(loadOptions, program,
			func(thread *starlark.Thread, path string, src []byte) (starlark.StringDict, error) {
				globals, err := a.execInstrumentedSource(thread, path, src, launch.NoDebug, a.predeclared())
				if err == nil {
					globals.Freeze()
				}
				return globals, err
			})
	}

	if len(launch.Stubs) > 0 {
		pre := a.predeclared()
		log, err := tester.LoadStubs(ctx, launch.Stubs, pre, a.recordStubScopes)
		if err != nil || a.isTerminated() {
			if err != nil && !a.isTerminated() {
				_ = sess.SendOutput("stderr", err.Error()+"\n")
			}
			a.emitExitOnce(sess, 1)
			return
		}
		a.stubLog = log
		a.bpMu.Lock()
		a.mu.Lock()
		a.testEnv = pre
		a.mu.Unlock()
		// Publish before a replacement can retire the IDs in these events.
		sendBreakpointChanges(sess, a.refreshBreakpoints(""))
		a.bpMu.Unlock()
	}

	pre := a.predeclared()
	if len(launch.Preludes) > 0 {
		for _, path := range launch.Preludes {
			globals, err := a.execInstrumentedWithEnv(thread, path, launch.NoDebug, pre)
			if err != nil || a.isTerminated() {
				if err != nil && !a.isTerminated() {
					_ = sess.SendOutput("stderr", fmt.Sprintf("executing prelude %s: %v\n", path, err))
				}
				a.emitExitOnce(sess, 1)
				return
			}
			globals.Freeze()
			// Functions retain their module's predeclared map. A later
			// prelude must not change an earlier frame's bindings.
			pre = maps.Clone(pre)
			maps.Copy(pre, globals)
		}
	}

	var fixtures *tester.FixtureRegistry
	if launch.UseTestFixtures {
		var err error
		fixtures, err = tester.LoadDebugFixtures(ctx, launch.fixtureProgram, launch.fixtureCwd, func(path string, src []byte) (starlark.StringDict, error) {
			globals, err := a.execInstrumentedSource(thread, path, src, launch.NoDebug, pre)
			if err == nil {
				globals.Freeze()
			}
			return globals, err
		})
		if err != nil || a.isTerminated() {
			if err != nil && !a.isTerminated() {
				_ = sess.SendOutput("stderr", fmt.Sprintf("test fixtures: %v\n", err))
			}
			a.emitExitOnce(sess, 1)
			return
		}
	}

	exitCode := 0
	globals, err := a.execInstrumentedWithEnv(thread, program, launch.NoDebug, pre)
	if err != nil {
		exitCode = 1
		if !a.isTerminated() {
			var evalErr *starlark.EvalError
			if errors.As(err, &evalErr) {
				_ = sess.SendOutput("stderr", evalErr.Backtrace()+"\n")
			} else {
				_ = sess.SendOutput("stderr", err.Error()+"\n")
			}
		}
	} else if launch.Mode == "test" {
		globals.Freeze() // as skytest does, before setup and the tests
		exitCode = a.runTestFunctions(thread, sess, globals, launch, testPrefix, fixtures)
	}

	a.emitExitOnce(sess, exitCode)
}

// loadTestConfig runs after configurationDone, before any test files execute.
func loadTestConfig(ctx context.Context, launch LaunchArgs) (LaunchArgs, string, tester.LoadOptions, error) {
	cwd := launch.Cwd
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return launch, "", tester.LoadOptions{}, err
		}
	}
	cfg, path, err := loader.DiscoverConfigContext(ctx, canonicalPath(cwd))
	if err != nil {
		return launch, "", tester.LoadOptions{}, err
	}
	launch.Stubs = skyconfig.MergeTestFiles(path, cfg.Test.Stubs, launch.Stubs)
	launch.Preludes = skyconfig.MergeTestFiles(path, cfg.Test.Prelude, launch.Preludes)
	for _, files := range []struct {
		kind  string
		paths []string
	}{{"stubs", launch.Stubs}, {"preludes", launch.Preludes}} {
		for i, name := range files.paths {
			file := canonicalPath(name)
			info, err := os.Stat(file)
			if err != nil || !info.Mode().IsRegular() {
				return launch, "", tester.LoadOptions{}, fmt.Errorf("%s[%d] must name an accessible regular file: %q", files.kind, i, file)
			}
			files.paths[i] = file
		}
	}
	configDir := ""
	if path != "" {
		configDir = filepath.Dir(path)
	}
	loads, err := testconfig.ResolveLoadOptions(cfg.Test.Repos, configDir, nil)
	if err != nil {
		return launch, "", tester.LoadOptions{}, err
	}
	prefix := cfg.Test.Prefix
	if prefix == "" {
		prefix = "test_"
	}
	return launch, prefix, loads, nil
}

type phaseFailure struct {
	phase string // "setup", "fixture", "test", or "teardown"
	err   error
}

func (a *Adapter) runTestFunctions(thread *starlark.Thread, sess *server.Session, globals starlark.StringDict, launch LaunchArgs, testPrefix string, fixtures *tester.FixtureRegistry) int {
	testName := launch.TestName
	if testPrefix == "" {
		testPrefix = "test_"
	}
	testMeta, err := tester.ExtractTestMeta(globals)
	if err != nil {
		_ = sess.SendOutput("stderr", fmt.Sprintf("FAIL: %v\n", err))
		return 1
	}
	// A declared case supplies the first argument even when it has a default.
	parameterized, err := tester.ParameterizedTests(globals)
	if err != nil {
		_ = sess.SendOutput("stderr", fmt.Sprintf("FAIL: %v\n", err))
		return 1
	}
	var names []string
	if testName != "" {
		if !strings.HasPrefix(testName, testPrefix) {
			_ = sess.SendOutput("stderr", fmt.Sprintf("FAIL %s: testName must begin with %q\n", testName, testPrefix))
			return 1
		}
		val, ok := globals[testName]
		if !ok {
			_ = sess.SendOutput("stderr", fmt.Sprintf("FAIL %s: test function not found\n", testName))
			return 1
		}
		if _, ok := val.(*starlark.Function); !ok {
			_ = sess.SendOutput("stderr", fmt.Sprintf("FAIL %s: not a Starlark function (%s)\n", testName, val.Type()))
			return 1
		}
		names = []string{testName}
	} else {
		for name, val := range globals {
			if strings.HasPrefix(name, testPrefix) {
				if _, ok := val.(*starlark.Function); ok {
					names = append(names, name)
				}
			}
		}
		sort.Strings(names)
		if len(names) == 0 {
			_ = sess.SendOutput("stdout", fmt.Sprintf("0 passed, 0 failed (no %s* functions found)\n", testPrefix))
			return 0
		}
	}

	setupFn, _ := globals["setup"].(*starlark.Function)
	teardownFn, _ := globals["teardown"].(*starlark.Function)

	// Share snapshot ownership across tests in this launch, as skytest does.
	snapshotFile := launch.Program
	if fixtures != nil {
		snapshotFile = launch.fixtureProgram
	}
	snapshots := tester.NewSnapshotManager(false)
	thread.SetLocal(tester.SnapshotManagerKey, snapshots)

	guard := defaultFixtureGuard{globals: globals, program: launch.fixtureProgram, cwd: launch.fixtureCwd}
	if fixtures != nil {
		fixtures.StartFile(globals, tester.NewMockManager())
	}
	passed := 0
	failed := 0
	skipped := 0
	for _, name := range names {
		if a.isTerminated() {
			return 1
		}
		meta := testMeta[name]
		if meta.Skip {
			if testName == "" {
				skipped++
				_ = sess.SendOutput("stdout", fmt.Sprintf("SKIP %s\n", withReason(name, meta.SkipReason)))
				continue
			}
			// The user asked for this test, so run it.
			_ = sess.SendOutput("stdout", fmt.Sprintf("skytest skips %s\n", withReason(name, meta.SkipReason)))
		}
		if parameterized[name] {
			failed++
			_ = sess.SendOutput("stderr", fmt.Sprintf("FAIL %s: parameterized cases are not supported in skydap test mode; use skytest\n", name))
			continue
		}
		fn := globals[name].(*starlark.Function)
		if fixtures == nil {
			if reqParams := requiredParamCount(fn); reqParams > 0 {
				failed++
				_ = sess.SendOutput("stderr", fmt.Sprintf("FAIL %s: parameterized/fixture tests (%d required parameters) require fixture resolution or parameter cases; use skytest, or enable useTestFixtures for trusted fixtures\n", name, reqParams))
				continue
			}
			if reason := guard.check(fn); reason != "" {
				failed++
				_ = sess.SendOutput("stderr", fmt.Sprintf("FAIL %s: %s; use skytest, or enable useTestFixtures for trusted fixtures\n", name, reason))
				continue
			}
		}
		snapshots.SetContext(snapshotFile, name)
		failures := a.invokeTestWithLifecycle(thread, setupFn, fn, teardownFn, fixtures)
		if fixtures != nil {
			fixtures.FinishTest(slices.ContainsFunc(failures, func(f phaseFailure) bool { return tester.IsStubMisuse(f.err) }))
		}
		if a.isTerminated() {
			return 1
		}
		if meta.XFail && len(failures) == 0 {
			failed++
			_ = sess.SendOutput("stderr", fmt.Sprintf("XPASS %s\n", withReason(name, meta.XFailReason)))
		} else if meta.XFail && len(failures) == 1 && failures[0].phase == "test" && !tester.IsStubMisuse(failures[0].err) {
			passed++
			_ = sess.SendOutput("stdout", fmt.Sprintf("XFAIL %s\n", withReason(name, meta.XFailReason)))
		} else if len(failures) > 0 {
			failed++
			for _, f := range failures {
				prefix := fmt.Sprintf("FAIL %s", name)
				if f.phase != "test" {
					prefix = fmt.Sprintf("FAIL %s (%s)", name, f.phase)
				}
				var evalErr *starlark.EvalError
				if errors.As(f.err, &evalErr) {
					_ = sess.SendOutput("stderr", fmt.Sprintf("%s:\n%s\n", prefix, evalErr.Backtrace()))
				} else {
					_ = sess.SendOutput("stderr", fmt.Sprintf("%s: %v\n", prefix, f.err))
				}
			}
		} else {
			passed++
			_ = sess.SendOutput("stdout", fmt.Sprintf("PASS %s\n", name))
		}
	}
	if len(names) > 1 {
		summary := fmt.Sprintf("%d passed, %d failed", passed, failed)
		if skipped > 0 {
			summary += fmt.Sprintf(", %d skipped", skipped)
		}
		_ = sess.SendOutput("stdout", summary+"\n")
	}
	if failed > 0 {
		return 1
	}
	return 0
}

// withReason adds the reason of a skip or xfail mark, if it has one.
func withReason(name, reason string) string {
	if reason == "" {
		return name
	}
	return name + ": " + reason
}

// A default can be replaced by skytest's fixture injection. Do not run a
// conftest merely to decide whether debugging the default is safe.
type defaultFixtureGuard struct {
	globals      starlark.StringDict
	program, cwd string
	fixtures     *tester.FixtureRegistry
	checked      bool
	found        bool
	err          error
}

func (g *defaultFixtureGuard) check(fn *starlark.Function) string {
	// The caller has already rejected all required parameters.
	count := tester.FixtureParamCount(fn)
	if count == 0 {
		return ""
	}
	if g.fixtures == nil {
		g.fixtures = tester.FindFixtures(g.globals)
	}
	for i := range count {
		name, _ := fn.Param(i)
		if _, ok := g.fixtures.Get(name); ok || name == "mock" {
			return fmt.Sprintf("fixture %q overrides a default", name)
		}
	}
	if !g.checked {
		g.found, g.err = tester.HasConftest(g.program, g.cwd)
		g.checked = true
	}
	if g.err != nil {
		return fmt.Sprintf("cannot check conftest.star fixtures: %v", g.err)
	}
	if g.found {
		return "a conftest.star may override test defaults"
	}
	return ""
}

func requiredParamCount(fn *starlark.Function) int {
	req := 0
	for i := range tester.FixtureParamCount(fn) {
		if fn.ParamDefault(i) == nil {
			req++
		}
	}
	return req
}

func (a *Adapter) invokeTestWithLifecycle(thread *starlark.Thread, setupFn, testFn, teardownFn *starlark.Function, fixtures *tester.FixtureRegistry) []phaseFailure {
	take := func(err error) error {
		if a.stubLog != nil {
			return a.stubLog.Take(err)
		}
		return err
	}
	call := func(fn *starlark.Function, args starlark.Tuple, kwargs []starlark.Tuple) error {
		_, err := starlark.Call(thread, fn, args, kwargs)
		return take(err)
	}
	if setupFn != nil {
		if err := call(setupFn, nil, nil); err != nil {
			return []phaseFailure{{phase: "setup", err: err}}
		}
	}
	var failures []phaseFailure
	var args starlark.Tuple
	var kwargs []starlark.Tuple
	if fixtures != nil {
		var err error
		args, kwargs, err = fixtures.ResolveArgs(thread, testFn)
		if err = take(err); err != nil {
			failures = append(failures, phaseFailure{phase: "fixture", err: err})
		}
	}
	if len(failures) == 0 {
		if err := call(testFn, args, kwargs); err != nil {
			failures = append(failures, phaseFailure{phase: "test", err: err})
		}
	}
	if teardownFn != nil && !a.isTerminated() {
		if err := call(teardownFn, nil, nil); err != nil {
			failures = append(failures, phaseFailure{phase: "teardown", err: err})
		}
	}
	return failures
}

func (a *Adapter) makeLoader(baseDir string, noDebug bool) func(*starlark.Thread, string) (starlark.StringDict, error) {
	return func(thread *starlark.Thread, module string) (starlark.StringDict, error) {
		callerDir := baseDir
		if thread.CallStackDepth() > 0 {
			callerFile := thread.CallFrame(0).Pos.Filename()
			if callerFile != "" {
				callerDir = filepath.Dir(callerFile)
			}
		}
		target := strings.TrimPrefix(module, ":")
		if !filepath.IsAbs(target) {
			target = filepath.Join(callerDir, target)
		}
		target = canonicalPath(target)

		a.mu.Lock()
		if cached, ok := a.modules[target]; ok {
			a.mu.Unlock()
			if cached == nil {
				return nil, fmt.Errorf("cycle in load graph: %s", module)
			}
			return cached.globals, cached.err
		}
		a.modules[target] = nil
		a.mu.Unlock()

		globals, err := a.execInstrumented(thread, target, noDebug)
		if err == nil {
			globals.Freeze()
		}

		a.mu.Lock()
		a.modules[target] = &loadedModule{globals: globals, err: err}
		a.mu.Unlock()
		return globals, err
	}
}

func (a *Adapter) execInstrumented(thread *starlark.Thread, serverPath string, noDebug bool) (starlark.StringDict, error) {
	return a.execInstrumentedWithEnv(thread, serverPath, noDebug, a.predeclared())
}

func (a *Adapter) execInstrumentedWithEnv(thread *starlark.Thread, serverPath string, noDebug bool, pre starlark.StringDict) (starlark.StringDict, error) {
	src, err := os.ReadFile(serverPath)
	if err != nil {
		return nil, err
	}
	return a.execInstrumentedSource(thread, serverPath, src, noDebug, pre)
}

// compile compiles a file, with a marker at each statement if marked.
func (a *Adapter) compile(serverPath string, src []byte, marked bool, pre starlark.StringDict) (*syntax.File, *starlark.Program, error) {
	options := starlark.CompileOptions{StatementCoverage: marked}
	return starlark.SourceProgramWithCompileOptions(a.fileOptions(), options, serverPath, source.WithoutBOM(src), pre.Has)
}

// execInstrumentedSource uses bytes supplied by the confined test loader.
func (a *Adapter) execInstrumentedSource(thread *starlark.Thread, serverPath string, src []byte, noDebug bool, pre starlark.StringDict) (starlark.StringDict, error) {
	file, prog, err := a.compile(serverPath, src, !noDebug, pre)
	if err != nil {
		return nil, err
	}

	filename := serverPath // frame positions and relative loads retain this name
	serverPath = a.cachedCanonicalPath(filename)
	a.mu.Lock()
	first := !containsString(a.loadedPaths, serverPath)
	refresh := first && !noDebug && (a.launch.UseTestConfig || a.launch.UseTestFixtures || a.launch.awaitPreludeCompilation(serverPath))
	sess := a.sess
	if first {
		a.loadedPaths = append(a.loadedPaths, serverPath)
		sort.Strings(a.loadedPaths)
	}
	if !noDebug {
		lineSet := make(map[int]struct{})
		for _, pos := range prog.StatementPositions() {
			lineSet[int(pos.Line)] = struct{}{}
		}
		lines := make([]int, 0, len(lineSet))
		for ln := range lineSet {
			lines = append(lines, ln)
		}
		sort.Ints(lines)
		a.stmtLines[serverPath] = lines
		a.compScopes[filename] = compScopes(file)
	}
	a.mu.Unlock()

	// Use the actual executable lines before the first instruction. Later
	// executions of this file must keep the same IDs and hit counts.
	if refresh {
		a.bpMu.Lock()
		sendBreakpointChanges(sess, a.refreshBreakpoints(serverPath))
		a.bpMu.Unlock()
	}
	globals, err := prog.Init(thread, pre)
	if a.stubLog != nil {
		err = a.stubLog.Take(err)
	}
	a.mu.Lock()
	test := a.launch.Mode == "test"
	a.mu.Unlock()
	if test {
		removeLoaded(file, globals)
	}
	return globals, err
}

// removeLoaded removes the names that file loads from its globals. As in skytest, a loaded
// function is not a test or a setup, and other files cannot load it from this one.
func removeLoaded(file *syntax.File, globals starlark.StringDict) {
	for _, stmt := range file.Stmts {
		if load, ok := stmt.(*syntax.LoadStmt); ok {
			for _, name := range load.To {
				delete(globals, name.Name)
			}
		}
	}
}

func containsString(items []string, target string) bool {
	for _, s := range items {
		if s == target {
			return true
		}
	}
	return false
}

func (a *Adapter) makeBreakpointBuiltin() *starlark.Builtin {
	return starlark.NewBuiltin("breakpoint", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		if err := starlark.UnpackArgs(fn.Name(), args, kwargs); err != nil {
			return nil, err
		}
		// Never suspend scratch evaluation threads (prevents nested pauseLoop deadlocks).
		if thread != a.activeThread() {
			return starlark.None, nil
		}
		a.mu.Lock()
		skip := a.launch.NoDebug || a.terminated.Load()
		a.mu.Unlock()
		if skip {
			return starlark.None, nil
		}
		// Frame 0 is this builtin; frame 1 is the Starlark caller.
		var pos syntax.Position
		if thread.CallStackDepth() > 1 {
			pos = thread.DebugFrame(1).Position()
		}
		a.pauseLoop(thread, pos, "breakpoint", 1)
		return starlark.None, nil
	})
}

func (a *Adapter) wrapAssertModule(mod *starlarkstruct.Module) *starlarkstruct.Module {
	members := make(starlark.StringDict, len(mod.Members))
	for name, val := range mod.Members {
		builtin, ok := val.(*starlark.Builtin)
		if !ok {
			members[name] = val
			continue
		}
		memberName := name
		inner := builtin
		members[memberName] = starlark.NewBuiltin(inner.Name(), func(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var (
				res starlark.Value
				err error
			)
			if memberName == "fails" {
				res, err = func() (starlark.Value, error) {
					a.inAssertFails.Add(1)
					defer a.inAssertFails.Add(-1)
					return inner.CallInternal(thread, args, kwargs)
				}()
			} else {
				res, err = inner.CallInternal(thread, args, kwargs)
			}
			if err != nil && thread == a.activeThread() && a.inAssertFails.Load() == 0 && a.breakOnAssertion.Load() {
				a.mu.Lock()
				skip := a.launch.NoDebug || a.terminated.Load()
				a.mu.Unlock()
				if !skip {
					var pos syntax.Position
					if thread.CallStackDepth() > 1 {
						pos = thread.DebugFrame(1).Position()
					}
					a.pauseLoopDetail(thread, pos, "exception", "Assertion failed", err.Error(), 1, &exceptionState{
						id:          inner.Name(),
						description: err.Error(),
					})
				}
			}
			return res, err
		})
	}
	return &starlarkstruct.Module{
		Name:    mod.Name,
		Members: members,
	}
}

func (a *Adapter) onFunctionEnter(thread *starlark.Thread, fn *starlark.Function) {
	if a.isTerminated() || fn == nil || fn.Name() == "<toplevel>" || !a.hasFnBPs.Load() {
		return
	}
	a.pendingFnEntries[thread.CallStackDepth()] = fn
}

func (a *Adapter) onFunctionExit(thread *starlark.Thread, _ *starlark.Function) {
	delete(a.pendingFnEntries, thread.CallStackDepth())
}

func (a *Adapter) onExec(thread *starlark.Thread, fn *starlark.Function, pc uint32) {
	if a.isTerminated() {
		return
	}
	// Fast path: skip lookup unless pause, stepping, breakpoints, or pending
	// function-entry markers exist (pending markers must still be consumed at
	// the first statement even if function breakpoints were just cleared).
	hasPendingEntry := len(a.pendingFnEntries) > 0
	if !hasPendingEntry && !a.pauseReq.Load() && !a.stepping.Load() && !a.hasBPs.Load() && !a.hasFnBPs.Load() {
		return
	}

	pos, ok := fn.StatementAt(pc)
	if !ok {
		return
	}

	if a.stubLog != nil {
		defer a.stubLog.Inspect()()
	}
	// Always process source breakpoints/logpoints first so stepping onto a line
	// still emits logpoint output and accurately increments hit counters.
	bpHit := false
	if a.hasBPs.Load() {
		file := a.cachedCanonicalPath(pos.Filename())
		line := int(pos.Line)

		a.mu.Lock()
		var bps []*lineBreakpoint
		if fileMap, exists := a.breakpoints[file]; exists {
			bps = append(bps, fileMap[line]...)
		}
		sess := a.sess
		a.mu.Unlock()

		for _, bp := range bps {
			if a.shouldTriggerBreakpoint(thread, pos, bp) {
				if bp.logMessage != "" {
					rendered := a.renderLogpoint(thread, pos, bp.logMessage)
					if sess != nil {
						_ = sess.SendOutput("console", rendered+"\n")
					}
				} else {
					bpHit = true
				}
			}
		}
	}

	fnBPHit := false
	depth := thread.CallStackDepth()
	if pendingFn, exists := a.pendingFnEntries[depth]; exists && pendingFn == fn {
		delete(a.pendingFnEntries, depth)
		if a.hasFnBPs.Load() {
			a.mu.Lock()
			fnBPs := make([]*functionBreakpoint, len(a.fnBreakpoints))
			copy(fnBPs, a.fnBreakpoints)
			a.mu.Unlock()

			for _, fbp := range fnBPs {
				if matchesFunctionBreakpoint(fbp, fn) && a.shouldTriggerFunctionBreakpoint(thread, pos, fbp) {
					fnBPHit = true
				}
			}
		}
	}

	var reason string
	if a.pauseReq.Swap(false) {
		reason = "pause"
	}

	if a.stepping.Load() {
		a.mu.Lock()
		mode := a.stepMode
		targetDepth := a.stepDepth
		configuredReason := a.stopReason
		a.mu.Unlock()

		hitStep := false
		switch mode {
		case stepIn:
			hitStep = true
		case stepOver:
			hitStep = depth <= targetDepth
		case stepOut:
			hitStep = depth < targetDepth
		}
		if hitStep && reason == "" {
			if configuredReason != "" {
				reason = configuredReason
			} else {
				reason = "step"
			}
		}
	}

	if bpHit && reason == "" {
		reason = "breakpoint"
	}
	if fnBPHit && reason == "" {
		reason = "function breakpoint"
	}

	if reason != "" && !a.isTerminated() {
		a.pauseLoop(thread, pos, reason, 0)
	}
}

func matchesFunctionBreakpoint(bp *functionBreakpoint, fn *starlark.Function) bool {
	if bp.name != fn.Name() {
		return false
	}
	if bp.fileFilter == "" {
		return true
	}
	return filepath.Base(fn.Position().Filename()) == bp.fileFilter
}

func (a *Adapter) evalCondition(thread *starlark.Thread, pos syntax.Position, expr string) (bool, error) {
	val, err := a.evalInFrame(thread, 0, pos, expr)
	if err != nil {
		return false, err
	}
	if a.stubLog != nil {
		defer a.stubLog.Inspect()()
		return bool(val.Truth()), a.stubLog.Take(nil)
	}
	return bool(val.Truth()), nil
}

func (a *Adapter) shouldTriggerFunctionBreakpoint(thread *starlark.Thread, pos syntax.Position, bp *functionBreakpoint) bool {
	if bp.condition != "" {
		match, err := a.evalCondition(thread, pos, bp.condition)
		if err != nil {
			a.mu.Lock()
			sess := a.sess
			a.mu.Unlock()
			if sess != nil {
				_ = sess.SendOutput("console", fmt.Sprintf("function breakpoint condition error (%q): %v\n", bp.condition, err))
			}
			return true
		}
		if !match {
			return false
		}
	}

	a.mu.Lock()
	bp.hits++
	hits := bp.hits
	hc := bp.hitCond
	a.mu.Unlock()

	return hc.matches(hits)
}

func (a *Adapter) shouldTriggerBreakpoint(thread *starlark.Thread, pos syntax.Position, bp *lineBreakpoint) bool {
	if bp.condition != "" {
		match, err := a.evalCondition(thread, pos, bp.condition)
		if err != nil {
			a.mu.Lock()
			sess := a.sess
			a.mu.Unlock()
			if sess != nil {
				_ = sess.SendOutput("console", fmt.Sprintf("breakpoint condition error (%q): %v\n", bp.condition, err))
			}
			return true
		}
		if !match {
			return false
		}
	}

	a.mu.Lock()
	bp.hits++
	hits := bp.hits
	hc := bp.hitCond
	a.mu.Unlock()

	return hc.matches(hits)
}

func (h hitCondOp) matches(hits int) bool {
	switch h.op {
	case "":
		return true
	case "==":
		return hits == h.count
	case ">=":
		return hits >= h.count
	case "<=":
		return hits <= h.count
	case ">":
		return hits > h.count
	case "<":
		return hits < h.count
	case "%":
		return h.count > 0 && hits%h.count == 0
	default:
		return false
	}
}

// renderLogpoint interpolates `{expr}` placeholders with quote- and brace-aware
// scanning (supporting nested dict literals, quoted braces, and `{{`/`}}` escapes).
func (a *Adapter) renderLogpoint(thread *starlark.Thread, pos syntax.Position, template string) string {
	var out strings.Builder
	for i := 0; i < len(template); {
		if template[i] == '{' {
			if i+1 < len(template) && template[i+1] == '{' {
				out.WriteByte('{')
				i += 2
				continue
			}
			end := findBalancedBrace(template, i+1)
			if end < 0 {
				out.WriteString("<error: unterminated '{' in logpoint>")
				break
			}
			expr := strings.TrimSpace(template[i+1 : end])
			val, err := a.evalInFrame(thread, 0, pos, expr)
			if err != nil {
				fmt.Fprintf(&out, "<error: %v>", err)
			} else if s, ok := val.(starlark.String); ok {
				out.WriteString(truncateUTF8(string(s), maxValueLen))
			} else {
				out.WriteString(formatValuePreview(val))
			}
			i = end + 1
			continue
		}
		if template[i] == '}' && i+1 < len(template) && template[i+1] == '}' {
			out.WriteByte('}')
			i += 2
			continue
		}
		out.WriteByte(template[i])
		i++
	}
	return out.String()
}

func findBalancedBrace(s string, start int) int {
	depth := 1
	var quote byte
	for i := start; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' {
				i++
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func (a *Adapter) pauseLoop(thread *starlark.Thread, pos syntax.Position, reason string, frameSkip int) {
	a.pauseLoopDetail(thread, pos, reason, "", "", frameSkip, nil)
}

func (a *Adapter) pauseLoopDetail(thread *starlark.Thread, pos syntax.Position, reason, description, text string, frameSkip int, exc *exceptionState) {
	if a.stubLog != nil {
		defer a.stubLog.Inspect()()
	}
	ps := &pauseState{
		cmdCh: make(chan evalCmd),
		done:  make(chan struct{}),
	}

	a.mu.Lock()
	if a.terminated.Load() {
		a.mu.Unlock()
		return
	}
	a.pauseReq.Store(false)
	a.stepMode = stepNone
	a.stopReason = ""
	a.stepping.Store(false)
	a.activePause = ps
	a.lastException = exc
	sess := a.sess
	a.mu.Unlock()

	if sess != nil {
		_ = sess.SendStopped(dap.StoppedEventBody{
			Reason:            reason,
			Description:       description,
			Text:              text,
			ThreadId:          mainThreadID,
			AllThreadsStopped: true,
		})
	}

	pctx := &pausedContext{
		thread:    thread,
		pos:       pos,
		frameSkip: frameSkip,
	}

	for cmd := range ps.cmdCh {
		act := cmd.fn(pctx)
		if act.terminate {
			a.mu.Lock()
			a.activePause = nil
			a.lastException = nil
			a.mu.Unlock()
			close(ps.done)
			return
		}
		if act.resume {
			a.mu.Lock()
			a.activePause = nil
			a.lastException = nil
			a.stepMode = act.step
			a.stepDepth = act.stepDepth
			a.stopReason = ""
			a.stepping.Store(act.step != stepNone)
			resumeSess := a.sess
			a.mu.Unlock()
			if resumeSess != nil {
				_ = resumeSess.SendContinued(mainThreadID, true)
			}
			close(ps.done)
			return
		}
	}
}

// evalInFrame evaluates expr in the lexical scope of the paused frame at
// frameIdx using a bounded, cancellable scratch child Thread with OnExec == nil
// so debugger evaluations never re-trigger breakpoints or consume Thread.Steps.
func (a *Adapter) evalInFrame(thread *starlark.Thread, frameIdx int, pos syntax.Position, expr string) (starlark.Value, error) {
	if frameIdx < 0 || frameIdx >= thread.CallStackDepth() {
		return nil, fmt.Errorf("frame index %d out of range", frameIdx)
	}
	fr := thread.DebugFrame(frameIdx)
	starFn, ok := fr.Callable().(*starlark.Function)
	if !ok {
		return nil, fmt.Errorf("cannot evaluate in non-Starlark frame %s", fr.Callable().Name())
	}

	env := make(starlark.StringDict)
	for name, val := range starFn.Module().Predeclared() {
		if val != nil {
			env[name] = val
		}
	}
	for name, val := range starFn.Globals() {
		if val != nil {
			env[name] = val
		}
	}
	for i := range starFn.NumFreeVars() {
		binding, val := starFn.FreeVar(i)
		if val != nil {
			env[binding.Name] = val
		} else {
			delete(env, binding.Name)
		}
	}
	for _, local := range a.localsInScope(fr, pos) {
		if local.value != nil {
			env[local.name] = local.value
		} else {
			// Uninitialized local must shadow outer globals/predeclared rather than leaking them.
			delete(env, local.name)
		}
	}

	scratch := &starlark.Thread{
		Name:  thread.Name + "[debug-eval]",
		Print: thread.Print,
		Load:  thread.Load,
	}
	scratch.SetMaxExecutionSteps(defaultEvalMaxSteps)

	a.mu.Lock()
	if a.terminated.Load() {
		a.mu.Unlock()
		return nil, fmt.Errorf("debugger terminated")
	}
	a.evalThread = scratch
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		if a.evalThread == scratch {
			a.evalThread = nil
		}
		a.mu.Unlock()
	}()

	if a.stubLog != nil {
		defer a.stubLog.Inspect()()
	}
	val, err := starlark.EvalOptions(a.fileOptions(), scratch, "<debug>", expr, env)
	if a.stubLog != nil {
		err = a.stubLog.Take(err)
	}
	return val, err
}

// isSafeHoverExpr verifies via Starlark's parser that a hover expression is
// strictly side-effect free (identifiers, attribute reads, and subscripts with
// literal or safe-path keys — no function calls or comprehensions).
func isSafeHoverExpr(src string) bool {
	if strings.TrimSpace(src) == "" {
		return false
	}
	expr, err := syntax.LegacyFileOptions().ParseExpr("<hover>", src, 0)
	if err != nil {
		return false
	}
	return isSafeReadExpr(expr)
}

func isSafeReadExpr(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.Ident:
		return true
	case *syntax.DotExpr:
		return isSafeReadExpr(x.X)
	case *syntax.IndexExpr:
		return isSafeReadExpr(x.X) && isSafeIndexKey(x.Y)
	case *syntax.ParenExpr:
		return isSafeReadExpr(x.X)
	default:
		return false
	}
}

func isSafeIndexKey(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.Literal:
		return true
	case *syntax.UnaryExpr:
		_, ok := x.X.(*syntax.Literal)
		return (x.Op == syntax.MINUS || x.Op == syntax.PLUS) && ok
	default:
		return isSafeReadExpr(e)
	}
}

func (a *Adapter) expandScope(p *pausedContext, frameIdx int, scopeName string, start, count int) []dap.Variable {
	if frameIdx < 0 || frameIdx >= p.thread.CallStackDepth() {
		return nil
	}
	fr := p.thread.DebugFrame(frameIdx)
	starFn, ok := fr.Callable().(*starlark.Function)
	if !ok {
		return nil
	}

	type namedVal struct {
		name string
		val  starlark.Value
	}
	var entries []namedVal

	switch scopeName {
	case "Locals":
		for _, local := range a.localsInScope(fr, p.position(frameIdx)) {
			if local.value != nil {
				entries = append(entries, namedVal{local.name, local.value})
			}
		}
	case "Free Vars":
		for i := range starFn.NumFreeVars() {
			b, v := starFn.FreeVar(i)
			if v != nil {
				entries = append(entries, namedVal{b.Name, v})
			}
		}
	case "Globals":
		for _, name := range starFn.Globals().Keys() {
			if v := starFn.Globals()[name]; v != nil {
				entries = append(entries, namedVal{name, v})
			}
		}
	case "Predeclared":
		pre := starFn.Module().Predeclared()
		for _, name := range pre.Keys() {
			if v := pre[name]; v != nil {
				entries = append(entries, namedVal{name, v})
			}
		}
	}

	lo, hi := handles.Page(len(entries), start, count)
	out := make([]dap.Variable, 0, hi-lo)
	for _, e := range entries[lo:hi] {
		out = append(out, a.formatVariable(e.name, e.val, frameIdx))
	}
	return out
}

func (a *Adapter) expandValue(val starlark.Value, frameIdx, start, count int) []dap.Variable {
	switch v := val.(type) {
	case *starlark.List:
		lo, hi := handles.Page(v.Len(), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for i := lo; i < hi; i++ {
			out = append(out, a.formatVariable(strconv.Itoa(i), v.Index(i), frameIdx))
		}
		return out
	case starlark.Tuple:
		lo, hi := handles.Page(v.Len(), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for i := lo; i < hi; i++ {
			out = append(out, a.formatVariable(strconv.Itoa(i), v.Index(i), frameIdx))
		}
		return out
	case *starlark.Dict:
		items := v.Items()
		lo, hi := handles.Page(len(items), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for _, kv := range items[lo:hi] {
			out = append(out, a.formatVariable(kv[0].String(), kv[1], frameIdx))
		}
		return out
	case *starlark.Set:
		var elems []starlark.Value
		for elem := range v.Elements() {
			elems = append(elems, elem)
		}
		lo, hi := handles.Page(len(elems), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for i, elem := range elems[lo:hi] {
			out = append(out, a.formatVariable(strconv.Itoa(lo+i), elem, frameIdx))
		}
		return out
	case *starlarkstruct.Struct:
		names := v.AttrNames()
		lo, hi := handles.Page(len(names), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for _, name := range names[lo:hi] {
			attr, err := v.Attr(name)
			if err == nil && attr != nil {
				out = append(out, a.formatVariable(name, attr, frameIdx))
			}
		}
		return out
	case starlark.HasAttrs:
		names := v.AttrNames()
		lo, hi := handles.Page(len(names), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for _, name := range names[lo:hi] {
			attr, err := v.Attr(name)
			if err == nil && attr != nil {
				out = append(out, a.formatVariable(name, attr, frameIdx))
			}
		}
		return out
	default:
		return nil
	}
}

func formatValuePreview(val starlark.Value) string {
	if val == nil {
		return "<uninitialized>"
	}
	switch v := val.(type) {
	case *starlark.List:
		if v.Len() == 0 {
			return "[]"
		}
		return fmt.Sprintf("<list, len=%d>", v.Len())
	case starlark.Tuple:
		if v.Len() == 0 {
			return "()"
		}
		return fmt.Sprintf("<tuple, len=%d>", v.Len())
	case *starlark.Dict:
		if v.Len() == 0 {
			return "{}"
		}
		return fmt.Sprintf("<dict, len=%d>", v.Len())
	case *starlark.Set:
		if v.Len() == 0 {
			return "set()"
		}
		return fmt.Sprintf("<set, len=%d>", v.Len())
	case *starlarkstruct.Struct:
		return fmt.Sprintf("<struct, fields=%d>", len(v.AttrNames()))
	case *starlarkstruct.Module:
		return fmt.Sprintf("<module %s, attrs=%d>", v.Name, len(v.AttrNames()))
	default:
		return truncateUTF8(val.String(), maxValueLen)
	}
}

func (a *Adapter) formatVariable(name string, val starlark.Value, frameIdx int) dap.Variable {
	if val == nil {
		return dap.Variable{Name: name, Value: "<uninitialized>", Type: "NoneType"}
	}

	var (
		ref     int
		indexed int
		named   int
		typ     = val.Type()
		display = formatValuePreview(val)
	)

	switch v := val.(type) {
	case *starlark.List:
		if v.Len() > 0 {
			indexed = v.Len()
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
	case starlark.Tuple:
		if v.Len() > 0 {
			indexed = v.Len()
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
	case *starlark.Dict:
		if v.Len() > 0 {
			named = v.Len()
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
	case *starlark.Set:
		if v.Len() > 0 {
			indexed = v.Len()
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
	case *starlarkstruct.Struct:
		if n := len(v.AttrNames()); n > 0 {
			named = n
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
	case *starlarkstruct.Module:
		if n := len(v.AttrNames()); n > 0 {
			named = n
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
	}

	return dap.Variable{
		Name:               name,
		Value:              display,
		Type:               typ,
		VariablesReference: ref,
		IndexedVariables:   indexed,
		NamedVariables:     named,
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "...(truncated)"
}
