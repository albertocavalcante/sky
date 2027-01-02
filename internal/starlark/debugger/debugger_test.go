package debugger_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/sky/internal/starlark/debugger"
	"github.com/albertocavalcante/sky/internal/starlark/tester"
	"github.com/google/go-dap"
)

func writeStarFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func TestBreakpointSnappingAndPrintOutput(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "main.star", strings.Join([]string{
		"# line 1 comment",
		"",
		"x = 10",
		"y = x + 32",
		"print('result:', y)",
		"",
	}, "\n"))

	c := daptest.StartPipe(t, debugger.NewAdapter())
	initResp := c.Initialize(t)
	if !initResp.Body.SupportsConditionalBreakpoints || !initResp.Body.SupportsLogPoints {
		t.Fatalf("expected conditional breakpoint and logpoint capabilities: %+v", initResp.Body)
	}
	c.ExpectInitialized(t)

	c.Launch(t, map[string]any{"program": prog})

	// Line 1 comment snaps to line 3; line 99 is unverified; malformed hitCondition is unverified.
	bpResp := c.SetBreakpoints(t, prog,
		dap.SourceBreakpoint{Line: 1},
		dap.SourceBreakpoint{Line: 99},
		dap.SourceBreakpoint{Line: 4, HitCondition: ">= nope"},
		dap.SourceBreakpoint{Line: 4, HitCondition: "% 0"},
	)
	if len(bpResp.Body.Breakpoints) != 4 {
		t.Fatalf("got %d breakpoints, want 4", len(bpResp.Body.Breakpoints))
	}
	if !bpResp.Body.Breakpoints[0].Verified || bpResp.Body.Breakpoints[0].Line != 3 {
		t.Fatalf("bp[0] = %+v, want verified at line 3", bpResp.Body.Breakpoints[0])
	}
	for i := 1; i <= 3; i++ {
		if bpResp.Body.Breakpoints[i].Verified {
			t.Fatalf("bp[%d] = %+v, want unverified", i, bpResp.Body.Breakpoints[i])
		}
	}

	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "breakpoint" {
		t.Fatalf("stopped reason = %q, want breakpoint", stopped.Body.Reason)
	}

	st := c.StackTrace(t, stopped.Body.ThreadId)
	if len(st.Body.StackFrames) == 0 || st.Body.StackFrames[0].Line != 3 {
		t.Fatalf("unexpected stack frames: %+v", st.Body.StackFrames)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, outputs := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	var stdout strings.Builder
	for _, o := range outputs {
		if o.Category == "stdout" {
			stdout.WriteString(o.Output)
		}
	}
	if !strings.Contains(stdout.String(), "result: 42") {
		t.Fatalf("stdout = %q, want to contain 'result: 42'", stdout.String())
	}

	c.Disconnect(t, false)
}

func TestStepInOutOverAcrossLoad(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "helper.star", strings.Join([]string{
		"def double(n):",
		"    out = n * 2",
		"    return out",
		"",
	}, "\n"))
	prog := writeStarFile(t, dir, "main.star", strings.Join([]string{
		`load("helper.star", "double")`,
		"a = 21",
		"b = double(a)",
		"c = double(b)",
		"d = c + 1",
		"",
	}, "\n"))

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})
	c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 3})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	st := c.StackTrace(t, stopped.Body.ThreadId)
	if st.Body.StackFrames[0].Line != 3 {
		t.Fatalf("expected stop at line 3, got %+v", st.Body.StackFrames[0])
	}

	// Step into double(a) -> lands in helper.star line 2.
	c.StepIn(t, stopped.Body.ThreadId)
	stopped, _ = c.DrainUntilStopped(t)
	st = c.StackTrace(t, stopped.Body.ThreadId)
	if !strings.HasSuffix(st.Body.StackFrames[0].Source.Path, "helper.star") || st.Body.StackFrames[0].Line != 2 {
		t.Fatalf("StepIn landed at %+v, want helper.star:2", st.Body.StackFrames[0])
	}

	// Evaluate in frame 0 (double: n == 21) AND frame 1 (<toplevel>: a == 21).
	if ev0 := c.Evaluate(t, "n", st.Body.StackFrames[0].Id, "repl"); ev0.Body.Result != "21" {
		t.Fatalf("frame 0 eval(n) = %q, want 21", ev0.Body.Result)
	}
	if ev1 := c.Evaluate(t, "a", st.Body.StackFrames[1].Id, "repl"); ev1.Body.Result != "21" {
		t.Fatalf("frame 1 eval(a) = %q, want 21", ev1.Body.Result)
	}

	// Invalid frameId must fail instead of falling back to frame 0.
	c.EvaluateError(t, "n", 99, "repl", true)
	c.EvaluateError(t, "n", -1, "hover", false)

	// Hover miss must return ShowUser=false.
	c.EvaluateError(t, "does_not_exist", st.Body.StackFrames[0].Id, "hover", false)

	// Step out back to main.star line 4 ("c = double(b)").
	c.StepOut(t, stopped.Body.ThreadId)
	stopped, _ = c.DrainUntilStopped(t)
	st = c.StackTrace(t, stopped.Body.ThreadId)
	if !strings.HasSuffix(st.Body.StackFrames[0].Source.Path, "main.star") || st.Body.StackFrames[0].Line != 4 {
		t.Fatalf("StepOut landed at %+v, want main.star:4", st.Body.StackFrames[0])
	}

	// Step OVER double(b) -> lands directly on main.star line 5 ("d = c + 1").
	c.Next(t, stopped.Body.ThreadId)
	stopped, _ = c.DrainUntilStopped(t)
	st = c.StackTrace(t, stopped.Body.ThreadId)
	if !strings.HasSuffix(st.Body.StackFrames[0].Source.Path, "main.star") || st.Body.StackFrames[0].Line != 5 {
		t.Fatalf("Next over call landed at %+v, want main.star:5", st.Body.StackFrames[0])
	}
	if evC := c.Evaluate(t, "c", st.Body.StackFrames[0].Id, "repl"); evC.Body.Result != "84" {
		t.Fatalf("eval(c) = %q, want 84", evC.Body.Result)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}

func TestConditionalHitCountSnappedDuplicatesAndComplexLogpoints(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "loop.star", strings.Join([]string{
		"total = 0",
		"for i in range(6):",
		"    # comment snaps to line 4",
		"    total += i",
		"    tag = 'v' + str(i)",
		"",
	}, "\n"))

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "stopOnEntry": true})

	// Line 3 snaps to line 4 (logpoint with escaped braces, nested dict, and quoted '}')
	// AND line 4 has conditional+hitCount. Both must stay active on snapped line 4!
	c.SetBreakpoints(t, prog,
		dap.SourceBreakpoint{Line: 3, LogMessage: `{{iter={ {"i": i}["i"] } end="}"}}`},
		dap.SourceBreakpoint{Line: 4, Condition: "i >= 2", HitCondition: "== 2"},
	)
	c.ConfigurationDone(t)

	// Stop on entry (line 1), step onto line 2, step into loop (line 4) so stepping
	// also exercises logpoint + hitCount evaluation during a step!
	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "entry" {
		t.Fatalf("expected entry stop, got %q", stopped.Body.Reason)
	}
	c.Next(t, stopped.Body.ThreadId)
	stopped, _ = c.DrainUntilStopped(t)
	c.Next(t, stopped.Body.ThreadId)
	stopped, stepOutputs := c.DrainUntilStopped(t)

	var logBuf strings.Builder
	for _, o := range stepOutputs {
		if o.Category == "console" {
			logBuf.WriteString(o.Output)
		}
	}
	if !strings.Contains(logBuf.String(), `{iter=0 end="}"}`) {
		t.Fatalf("stepping onto logpoint missed output: %q", logBuf.String())
	}

	// Continue until conditional+hitCount triggers at i == 3.
	c.Continue(t, stopped.Body.ThreadId)
	stopped, moreOutputs := c.DrainUntilStopped(t)
	for _, o := range moreOutputs {
		if o.Category == "console" {
			logBuf.WriteString(o.Output)
		}
	}
	st := c.StackTrace(t, stopped.Body.ThreadId)
	if evI := c.Evaluate(t, "i", st.Body.StackFrames[0].Id, "repl"); evI.Body.Result != "3" {
		t.Fatalf("conditional+hitCount stopped at i=%s, want 3", evI.Body.Result)
	}
	for _, want := range []string{`{iter=1 end="}"}`, `{iter=2 end="}"}`, `{iter=3 end="}"}`} {
		if !strings.Contains(logBuf.String(), want) {
			t.Fatalf("logpoint output %q missing %q", logBuf.String(), want)
		}
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}

func TestBreakpointSafetyHoverGuardShadowingAndTerminate(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "safety.star", strings.Join([]string{
		"x = 'global_x'",
		"def nested_bp():",
		"    breakpoint()",
		"    return 99",
		"def spin():",
		"    while True:",
		"        pass",
		"def inspect():",
		"    items = [10, 20, 30, 40]",
		"    cfg = struct(name='sky', count=4)",
		"    breakpoint()",
		"    x = 'local_x'",
		"    return x",
		"inspect()",
		"",
	}, "\n"))

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})

	// Repeated launch must be rejected.
	dupSeq := c.Send(t, &dap.LaunchRequest{
		Request:   dap.Request{Command: "launch"},
		Arguments: []byte(`{"program":"` + prog + `"}`),
	})
	c.ExpectErrorFor(t, dupSeq, "launch", true)

	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	st := c.StackTrace(t, stopped.Body.ThreadId)
	frameID := st.Body.StackFrames[0].Id

	// Uninitialized local x (assigned on line 12) must shadow global x and NOT leak "global_x".
	c.EvaluateError(t, "x", frameID, "hover", false)

	// Hover must reject mutating call expression, leaving items intact.
	c.EvaluateError(t, "items.pop()", frameID, "hover", false)
	if evLen := c.Evaluate(t, "len(items)", frameID, "repl"); evLen.Body.Result != "4" {
		t.Fatalf("items mutated by hover! len=%s", evLen.Body.Result)
	}

	// Evaluating a function that calls breakpoint() must NOT enter nested pauseLoop.
	if evNested := c.Evaluate(t, "nested_bp()", frameID, "repl"); evNested.Body.Result != "99" {
		t.Fatalf("nested_bp() = %q, want 99", evNested.Body.Result)
	}

	// Non-terminating expression in REPL must fail cleanly via scratch step limit.
	c.EvaluateError(t, "spin()", frameID, "repl", true)

	// Expand Locals -> page items[1:3] & expand cfg struct + Predeclared json module.
	scopes := c.Scopes(t, frameID)
	locals := c.Variables(t, scopes.Body.Scopes[0].VariablesReference, 0, 0)
	var itemsRef, cfgRef int
	for _, v := range locals.Body.Variables {
		switch v.Name {
		case "items":
			itemsRef = v.VariablesReference
		case "cfg":
			cfgRef = v.VariablesReference
		}
	}
	paged := c.Variables(t, itemsRef, 1, 2)
	if len(paged.Body.Variables) != 2 || paged.Body.Variables[0].Value != "20" || paged.Body.Variables[1].Value != "30" {
		t.Fatalf("paged items = %+v", paged.Body.Variables)
	}
	if fields := c.Variables(t, cfgRef, 0, 0); len(fields.Body.Variables) != 2 {
		t.Fatalf("cfg fields = %+v", fields.Body.Variables)
	}

	// :sky console commands.
	if srcOut := c.Evaluate(t, ":sky sources", frameID, "repl"); !strings.Contains(srcOut.Body.Result, "safety.star") {
		t.Fatalf(":sky sources = %q", srcOut.Body.Result)
	}
	if stepsOut := c.Evaluate(t, ":sky steps", frameID, "repl"); stepsOut.Body.Result == "" || stepsOut.Body.Result == "0" {
		t.Fatalf(":sky steps = %q", stepsOut.Body.Result)
	}

	// Pause while already paused must be a no-op (no stale pause).
	pauseSeq := c.Send(t, &dap.PauseRequest{Request: dap.Request{Command: "pause"}})
	pauseResp := daptest.ExpectType[*dap.PauseResponse](t, c)
	if pauseResp.RequestSeq != pauseSeq {
		t.Fatalf("Pause RequestSeq = %d, want %d", pauseResp.RequestSeq, pauseSeq)
	}

	// Explicit Terminate while paused must emit Exited + Terminated cleanly!
	termSeq := c.Send(t, &dap.TerminateRequest{Request: dap.Request{Command: "terminate"}})
	termResp := daptest.ExpectType[*dap.TerminateResponse](t, c)
	if termResp.RequestSeq != termSeq {
		t.Fatalf("Terminate RequestSeq = %d, want %d", termResp.RequestSeq, termSeq)
	}
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 1 {
		t.Fatalf("Terminate exitCode = %d, want 1", exitCode)
	}
	c.Disconnect(t, false)
}

func TestContinueImmediatePauseStress(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "spin.star", strings.Join([]string{
		"n = 0",
		"while True:",
		"    n += 1",
		"",
	}, "\n"))

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "stopOnEntry": true})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "entry" {
		t.Fatalf("expected initial entry stop, got %q", stopped.Body.Reason)
	}

	for iter := range 10 {
		c.Continue(t, stopped.Body.ThreadId)
		pauseSeq := c.Send(t, &dap.PauseRequest{Request: dap.Request{Command: "pause"}})
		// Drain ContinuedEvent (if already queued) until PauseResponse arrives.
		var gotPauseResp bool
		for !gotPauseResp {
			msg := c.ReadMessage(t)
			switch m := msg.(type) {
			case *dap.PauseResponse:
				if m.RequestSeq != pauseSeq || !m.Success {
					t.Fatalf("iter %d: unexpected PauseResponse: %+v", iter, m)
				}
				gotPauseResp = true
			case *dap.ContinuedEvent:
				// expected from Continue
			default:
				t.Fatalf("iter %d: unexpected message before PauseResponse: %T %+v", iter, msg, msg)
			}
		}

		stopped, _ = c.DrainUntilStopped(t)
		if stopped.Body.Reason != "pause" {
			t.Fatalf("iter %d: stopped reason = %q, want pause", iter, stopped.Body.Reason)
		}
	}

	termSeq := c.Send(t, &dap.TerminateRequest{Request: dap.Request{Command: "terminate"}})
	termResp := daptest.ExpectType[*dap.TerminateResponse](t, c)
	if termResp.RequestSeq != termSeq {
		t.Fatalf("Terminate RequestSeq = %d, want %d", termResp.RequestSeq, termSeq)
	}
	c.DrainUntilTerminated(t)
	c.Disconnect(t, false)
}

func TestEarlyBreakpointsSubstitutePathAndChangedEvent(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "early.star", strings.Join([]string{
		"# comment line 1",
		"x = 1",
		"y = x + 2",
		"",
	}, "\n"))
	virtualClientPath := "/virtual/client/early.star"

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)

	// Set breakpoint BEFORE Launch using an unmapped client path: initially unverified, with a stable ID.
	earlyResp := c.SetBreakpoints(t, virtualClientPath, dap.SourceBreakpoint{Line: 1})
	if len(earlyResp.Body.Breakpoints) != 1 {
		t.Fatalf("got %d breakpoints, want 1", len(earlyResp.Body.Breakpoints))
	}
	earlyBP := earlyResp.Body.Breakpoints[0]
	if earlyBP.Verified || earlyBP.Id == 0 {
		t.Fatalf("earlyBP = %+v, want unverified with non-zero Id", earlyBP)
	}

	// Launch supplies substitutePath mapping /virtual/client -> dir.
	c.Launch(t, map[string]any{
		"program": prog,
		"substitutePath": []map[string]string{
			{"from": "/virtual/client", "to": dir},
		},
	})

	// Launch must emit a BreakpointEvent ("changed") updating earlyBP.Id to verified at snapped line 2.
	changedEv := daptest.ExpectType[*dap.BreakpointEvent](t, c)
	if changedEv.Body.Reason != "changed" ||
		changedEv.Body.Breakpoint.Id != earlyBP.Id ||
		!changedEv.Body.Breakpoint.Verified ||
		changedEv.Body.Breakpoint.Line != 2 {
		t.Fatalf("unexpected BreakpointEvent: %+v", changedEv.Body)
	}

	c.ConfigurationDone(t)
	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "breakpoint" {
		t.Fatalf("stopped reason = %q, want breakpoint", stopped.Body.Reason)
	}
	st := c.StackTrace(t, stopped.Body.ThreadId)
	if len(st.Body.StackFrames) == 0 || st.Body.StackFrames[0].Line != 2 {
		t.Fatalf("unexpected stack frame: %+v", st.Body.StackFrames)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}

func TestExponentialDAGPreviewAndCapturedLocalSafety(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "edge.star", strings.Join([]string{
		"x = 'outer_global'",
		"later = 'outer_later'",
		"def outer():",
		"    dag = [1]",
		"    for _ in range(30):",
		"        dag = [dag, dag]",
		"    x = 42",
		"    breakpoint()",
		"    later = 'inner_later'",
		"    g = lambda: (x, later)",
		"    y = g()",
		"    return y",
		"outer()",
		"",
	}, "\n"))

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})
	// Conditional breakpoints on captured local `x`: line 9 (`x == 99`) must be
	// skipped, while line 11 (`x == 42`) must stop cleanly with no error output.
	c.SetBreakpoints(t, prog,
		dap.SourceBreakpoint{Line: 9, Condition: "x == 99"},
		dap.SourceBreakpoint{Line: 11, Condition: "x == 42"},
	)
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	st := c.StackTrace(t, stopped.Body.ThreadId)
	frameID := st.Body.StackFrames[0].Id

	// Evaluating 2^30-element shared DAG returns an O(1) preview instead of OOM/hanging.
	dagEval := c.Evaluate(t, "dag", frameID, "repl")
	if dagEval.Body.Result != "<list, len=2>" {
		t.Fatalf("eval(dag) = %q, want <list, len=2>", dagEval.Body.Result)
	}

	// Locals scope renders `dag` with O(1) preview and unwrapped captured local `x == 42`,
	// while omitting unassigned captured local `later`.
	scopes := c.Scopes(t, frameID)
	locals := c.Variables(t, scopes.Body.Scopes[0].VariablesReference, 0, 0)
	var sawDAG, sawX bool
	for _, v := range locals.Body.Variables {
		switch v.Name {
		case "dag":
			sawDAG = true
			if v.Value != "<list, len=2>" {
				t.Fatalf("Locals dag = %q, want <list, len=2>", v.Value)
			}
		case "x":
			sawX = true
			if v.Value != "42" {
				t.Fatalf("Locals x = %q, want 42", v.Value)
			}
		case "later":
			t.Fatalf("unassigned captured local `later` unexpectedly present in Locals: %+v", v)
		}
	}
	if !sawDAG || !sawX {
		t.Fatalf("missing expected locals (dag=%v, x=%v): %+v", sawDAG, sawX, locals.Body.Variables)
	}

	// Evaluating assigned captured local `x` and arithmetic on it works directly.
	if evX := c.Evaluate(t, "x", frameID, "repl"); evX.Body.Result != "42" {
		t.Fatalf("eval(x) = %q, want 42", evX.Body.Result)
	}
	if evX1 := c.Evaluate(t, "x + 1", frameID, "repl"); evX1.Body.Result != "43" {
		t.Fatalf("eval(x + 1) = %q, want 43", evX1.Body.Result)
	}

	// Evaluating unassigned captured local `later` must shadow outer global `outer_later`.
	c.EvaluateError(t, "later", frameID, "hover", false)

	// Continue: line 9 (`x == 99`) is skipped, line 11 (`x == 42`) stops with no error output.
	c.Continue(t, stopped.Body.ThreadId)
	stopped, outputs := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "breakpoint" {
		t.Fatalf("expected breakpoint stop on line 11, got %q", stopped.Body.Reason)
	}
	for _, o := range outputs {
		if strings.Contains(o.Output, "breakpoint condition error") {
			t.Fatalf("unexpected condition error output: %q", o.Output)
		}
	}
	st = c.StackTrace(t, stopped.Body.ThreadId)
	if len(st.Body.StackFrames) == 0 || st.Body.StackFrames[0].Line != 11 {
		t.Fatalf("stopped at %+v, want line 11", st.Body.StackFrames)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}

// A local that a nested function uses is shown by its value, both in the frame
// that owns it and in the nested frame, and is hidden until it is assigned.
func TestCapturedLocalValues(t *testing.T) {
	prog := writeStarFile(t, t.TempDir(), "captured.star", strings.Join([]string{
		"x = 'outer_global'",
		"def outer(p):",
		"    def g(ready):",
		"        y = 'inner'",
		"        def h():",
		"            return y",
		"        breakpoint()",
		"        if ready:",
		"            return x, p, h()",
		"    breakpoint()",
		"    g(False)",
		"    x = 42",
		"    breakpoint()",
		"    g(True)",
		"outer('arg')",
		"",
	}, "\n"))

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})
	c.ConfigurationDone(t)

	// want maps a name to its displayed value; "" means not assigned yet.
	for _, stop := range []struct {
		where string
		want  map[string]map[string]string // scope -> name -> value
	}{
		{"outer, unassigned", map[string]map[string]string{"Locals": {"p": `"arg"`, "x": ""}}},
		{"nested, unassigned", map[string]map[string]string{"Locals": {"y": `"inner"`}, "Free Vars": {"p": `"arg"`, "x": ""}}},
		{"outer, assigned", map[string]map[string]string{"Locals": {"p": `"arg"`, "x": "42"}}},
		{"nested, assigned", map[string]map[string]string{"Locals": {"y": `"inner"`}, "Free Vars": {"p": `"arg"`, "x": "42"}}},
	} {
		stopped, _ := c.DrainUntilStopped(t)
		frameID := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0].Id
		got := map[string]map[string]string{}
		for _, scope := range c.Scopes(t, frameID).Body.Scopes {
			values := map[string]string{}
			if scope.Name == "Locals" || scope.Name == "Free Vars" {
				for _, v := range c.Variables(t, scope.VariablesReference, 0, 0).Body.Variables {
					values[v.Name] = v.Value
				}
			}
			got[scope.Name] = values
		}
		for scope, names := range stop.want {
			for name, want := range names {
				value, shown := got[scope][name]
				if value != want || shown != (want != "") {
					t.Errorf("%s: %s[%s] = %q (shown %v), want %q", stop.where, scope, name, value, shown, want)
				}
				for _, evalContext := range []string{"repl", "hover"} {
					if want == "" {
						c.EvaluateError(t, name, frameID, evalContext, evalContext == "repl")
					} else if res := c.Evaluate(t, name, frameID, evalContext).Body.Result; res != want {
						t.Errorf("%s: %s(%s) = %q, want %q", stop.where, evalContext, name, res, want)
					}
				}
			}
		}
		c.Continue(t, stopped.Body.ThreadId)
	}
	if exitCode, _ := c.DrainUntilTerminated(t); exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}

func TestDebugTestModeSingleAndFailingTests(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "math_test.star", strings.Join([]string{
		"log = []",
		"def setup():",
		"    print('setup', len(log))",
		"def teardown():",
		"    print('teardown')",
		"def test_add():",
		"    res = 2 + 2",
		"    assert.eq(res, 4)",
		"def test_fail():",
		"    assert.eq(1, 2)",
		"",
	}, "\n"))

	// 1. Debug a single test (test_add) with a breakpoint inside it.
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{
		"program":  prog,
		"mode":     "test",
		"testName": "test_add",
	})
	c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 8})
	c.ConfigurationDone(t)

	stopped, before := c.DrainUntilStopped(t)
	st := c.StackTrace(t, stopped.Body.ThreadId)
	if len(st.Body.StackFrames) == 0 || st.Body.StackFrames[0].Name != "test_add" || st.Body.StackFrames[0].Line != 8 {
		t.Fatalf("expected stop inside test_add:8, got %+v", st.Body.StackFrames)
	}
	if evRes := c.Evaluate(t, "res", st.Body.StackFrames[0].Id, "repl"); evRes.Body.Result != "4" {
		t.Fatalf("eval(res) = %q, want 4", evRes.Body.Result)
	}
	if !slices.ContainsFunc(before, func(o dap.OutputEventBody) bool { return strings.Contains(o.Output, "setup 0") }) {
		t.Fatalf("expected setup() to have run before test_add; output = %+v", before)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, outputs := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("single passing test exitCode = %d, want 0 (outputs=%+v)", exitCode, outputs)
	}
	var stdout strings.Builder
	for _, o := range outputs {
		if o.Category == "stdout" {
			stdout.WriteString(o.Output)
		}
	}
	if !strings.Contains(stdout.String(), "PASS test_add") {
		t.Fatalf("stdout = %q, want PASS test_add", stdout.String())
	}
	c.Disconnect(t, false)

	// 2. Run all tests in mode="test": test_add passes, test_fail fails -> exitCode 1.
	c2 := daptest.StartPipe(t, debugger.NewAdapter())
	c2.Initialize(t)
	c2.ExpectInitialized(t)
	c2.Launch(t, map[string]any{"program": prog, "mode": "test"})
	c2.ConfigurationDone(t)

	exitCode2, outputs2 := c2.DrainUntilTerminated(t)
	if exitCode2 != 1 {
		t.Fatalf("all-tests exitCode = %d, want 1", exitCode2)
	}
	var allOut, allErr strings.Builder
	for _, o := range outputs2 {
		if o.Category == "stdout" {
			allOut.WriteString(o.Output)
		}
		if o.Category == "stderr" {
			allErr.WriteString(o.Output)
		}
	}
	if !strings.Contains(allOut.String(), "PASS test_add") || !strings.Contains(allOut.String(), "1 passed, 1 failed") {
		t.Fatalf("unexpected stdout: %q", allOut.String())
	}
	if !strings.Contains(allErr.String(), "FAIL test_fail") {
		t.Fatalf("unexpected stderr: %q", allErr.String())
	}
	c2.Disconnect(t, false)
}

// Test mode must not pass a file that skytest refuses or fails, and must run the same
// functions.
func TestDebugTestModeMatchesSkytest(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		exit int
		want string // in the output
		not  string // not in the output
	}{
		{"globals are frozen", "calls = []\ndef setup():\n    calls.clear()\ndef test_a():\n    calls.append(1)\n", 1, "cannot clear frozen list", "PASS"},
		{"top-level loop", "for x in [1]:\n    pass\ndef test_a():\n    pass\n", 1, "for loop not within a function", "PASS"},
		{"global assigned twice", "x = 1\nx = 2\ndef test_a():\n    pass\n", 1, "cannot reassign global x", "PASS"},
		{"while loop", "def test_a():\n    while False:\n        pass\n", 1, "does not support while loops", "PASS"},
		{"loaded setup and test", "load('lib.star', 'setup', 'test_shared')\ndef test_a():\n    setup\n", 0, "PASS test_a", "shared"},
		{"loaded name is not exported", "load('middle.star', 'helper')\ndef test_a():\n    pass\n", 1, "helper", "PASS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeStarFile(t, dir, "lib.star", "def setup():\n    print('shared setup')\ndef test_shared():\n    print('shared test')\ndef helper():\n    pass\n")
			writeStarFile(t, dir, "middle.star", "load('lib.star', 'helper')\n")
			prog := writeStarFile(t, dir, "a_test.star", tc.src)
			result, err := tester.New(tester.DefaultOptions()).RunFile(prog, []byte(tc.src))
			if failed := err != nil || result.HasFailures(); failed != (tc.exit != 0) {
				t.Errorf("skytest failed = %v (%v), want exit %d", failed, err, tc.exit)
			}

			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "mode": "test"})
			c.ConfigurationDone(t)
			exit, events := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, o := range events {
				output.WriteString(o.Output)
			}
			if exit != tc.exit || !strings.Contains(output.String(), tc.want) || strings.Contains(output.String(), tc.not) {
				t.Errorf("exit %d, output %q; want exit %d with %q and without %q", exit, output.String(), tc.exit, tc.want, tc.not)
			}
			c.Disconnect(t, false)
		})
	}
}

// Snapshots created in either runner belong to the same file and test function.
func TestDebugTestModeSnapshotsMatchSkytest(t *testing.T) {
	dir := t.TempDir()
	const first = "def test_a():\n    assert.snapshot(\"original\", \"shared\")\n"
	const second = "def test_b():\n    assert.snapshot(\"other\", \"shared\")\n"
	prog := writeStarFile(t, dir, "a_test.star", first)
	runSkytest := func(src string, fail bool) {
		t.Helper()
		result, err := tester.New(tester.DefaultOptions()).RunFile(prog, []byte(src))
		if err != nil || result.HasFailures() != fail {
			t.Fatalf("skytest: error %v, failures %v, want %v", err, err == nil && result.HasFailures(), fail)
		}
	}
	debug := func(name string, exitWant int, message string) {
		t.Helper()
		c := daptest.StartPipe(t, debugger.NewAdapter())
		c.Initialize(t)
		c.ExpectInitialized(t)
		c.Launch(t, map[string]any{"program": prog, "mode": "test", "testName": name})
		c.ConfigurationDone(t)
		exit, events := c.DrainUntilTerminated(t)
		var output strings.Builder
		for _, event := range events {
			output.WriteString(event.Output)
		}
		if exit != exitWant || !strings.Contains(output.String(), message) {
			t.Errorf("debug %s: exit %d, output %q; want %d and %q", name, exit, output.String(), exitWant, message)
		}
		c.Disconnect(t, false)
	}
	runSkytest(first, false)
	baseline := filepath.Join(dir, "__snapshots__", "a_test", "test_a__shared.snap")
	before, err := os.ReadFile(baseline)
	if err != nil {
		t.Fatal(err)
	}
	debug("test_a", 0, "PASS test_a")
	changed := strings.Replace(first, "original", "changed", 1)
	writeStarFile(t, dir, "a_test.star", changed)
	debug("test_a", 1, `snapshot "shared" does not match`)
	after, err := os.ReadFile(baseline)
	if err != nil || string(after) != string(before) {
		t.Fatalf("baseline changed: %q -> %q, error %v", before, after, err)
	}

	// A second test uses the same snapshot name but a separate baseline.
	writeStarFile(t, dir, "a_test.star", first+second)
	debug("test_b", 0, "PASS test_b")
	if _, err := os.Stat(filepath.Join(dir, "__snapshots__", "a_test", "test_b__shared.snap")); err != nil {
		t.Fatal(err)
	}
	debug("", 0, "2 passed, 0 failed")
	runSkytest(first+second, false)
	changedSecond := first + strings.Replace(second, "other", "different", 1)
	writeStarFile(t, dir, "a_test.star", changedSecond)
	runSkytest(changedSecond, true)
}

func TestDebugTestModeDefaultFixtureSafety(t *testing.T) {
	for _, tc := range []struct {
		name, conftest, source string
		exit                   int
		want                   string
	}{
		{"ordinary default", "", "def test_a(port = 80):\n    assert.eq(port, 80)\n", 0, "PASS test_a"},
		{"builtin mock", "", "def test_a(mock = None):\n    assert.ne(mock, None)\n", 1, "use skytest"},
		{"unrelated file fixture", "", "def fixture_other():\n    return 1\ndef test_a(port = 80):\n    assert.eq(port, 80)\n", 0, "PASS test_a"},
		{"file fixture", "", "def fixture_port():\n    return 9090\ndef test_a(port = 80):\n    assert.eq(port, 9090)\n", 1, "use skytest"},
		{"keyword-only fixture", "", "def fixture_port():\n    return 9090\ndef test_a(*, port = 80):\n    assert.eq(port, 9090)\n", 1, "use skytest"},
		{"unrelated conftest", "def fixture_other():\n    return 1\n", "def test_a(port = 80):\n    assert.eq(port, 80)\n", 1, "conftest.star may override test defaults"},
		{"keyword-only conftest fixture", "def fixture_port():\n    return 9090\n", "def test_a(*, port = 80):\n    assert.eq(port, 9090)\n", 1, "conftest.star may override test defaults"},
		{"conftest fixture", "def fixture_port():\n    return 9090\n", "def test_a(port = 80):\n    assert.eq(port, 9090)\n", 1, "use skytest"},
		{"file overrides conftest", "def fixture_port():\n    return 1\n", "def fixture_port():\n    return 9090\ndef test_a(port = 80):\n    assert.eq(port, 9090)\n", 1, "use skytest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeStarFile(t, dir, "sky.toml", "")
			if tc.conftest != "" {
				writeStarFile(t, dir, "conftest.star", tc.conftest)
			}
			prog := writeStarFile(t, dir, "a_test.star", tc.source)
			result, err := tester.New(tester.DefaultOptions()).RunFile(prog, []byte(tc.source))
			if err != nil || result.HasFailures() {
				t.Fatalf("skytest: %v, result %+v", err, result)
			}
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "mode": "test"})
			c.ConfigurationDone(t)
			exit, events := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, e := range events {
				output.WriteString(e.Output)
			}
			if exit != tc.exit || !strings.Contains(output.String(), tc.want) {
				t.Errorf("exit %d output %q; want %d and %q", exit, output.String(), tc.exit, tc.want)
			}
			c.Disconnect(t, false)
		})
	}
}

// The debugger must not execute conftest to decide whether a default is safe.
func TestDebugTestModeDoesNotExecuteConftest(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", "")
	writeStarFile(t, dir, "conftest.star", "fail(\"conftest executed\")\n")
	prog := writeStarFile(t, dir, "a_test.star", "def test_a(port = 80):\n    assert.eq(port, 80)\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "mode": "test", "useTestConfig": true, "cwd": dir})
	c.ConfigurationDone(t)
	exit, events := c.DrainUntilTerminated(t)
	var output strings.Builder
	for _, event := range events {
		output.WriteString(event.Output)
	}
	if exit != 1 || !strings.Contains(output.String(), "conftest.star may override test defaults") || strings.Contains(output.String(), "conftest executed") {
		t.Errorf("exit %d, output %q", exit, output.String())
	}
	c.Disconnect(t, false)
}

// The launch cwd bounds conftest discovery when there is no project marker.
func TestDebugTestModeConftestLaunchCwd(t *testing.T) {
	base := t.TempDir()
	writeStarFile(t, base, "conftest.star", "fail(\"outside boundary\")\n")
	project := filepath.Join(base, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStarFile(t, project, "a_test.star", "def test_a(port = 80):\n    pass\n")
	t.Chdir(project)
	client := filepath.Join(base, "client")
	for _, args := range []map[string]any{
		{"program": "a_test.star", "mode": "test", "cwd": "."},
		{
			"program": filepath.Join(client, "a_test.star"), "mode": "test", "cwd": client,
			"substitutePath": []map[string]string{{"from": client, "to": project}},
		},
	} {
		c := daptest.StartPipe(t, debugger.NewAdapter())
		c.Initialize(t)
		c.ExpectInitialized(t)
		c.Launch(t, args)
		c.ConfigurationDone(t)
		exit, events := c.DrainUntilTerminated(t)
		var output strings.Builder
		for _, event := range events {
			output.WriteString(event.Output)
		}
		if exit != 0 || !strings.Contains(output.String(), "PASS test_a") {
			t.Errorf("cwd %q: exit %d, output %q", args["cwd"], exit, output.String())
		}
		c.Disconnect(t, false)
	}
}

func TestDebugTestModeConftestBesideLink(t *testing.T) {
	base := t.TempDir()
	writeStarFile(t, base, "sky.toml", "")
	target := writeStarFile(t, base, "a_test.star", "def test_a(port = 80):\n    assert.eq(port, 80)\n")
	dir := filepath.Join(base, "suite")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "a_test.star")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	writeStarFile(t, dir, "conftest.star", "def fixture_port():\n    return 9090\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": "a_test.star", "mode": "test", "cwd": dir})
	c.ConfigurationDone(t)
	exit, events := c.DrainUntilTerminated(t)
	var output strings.Builder
	for _, event := range events {
		output.WriteString(event.Output)
	}
	if exit != 1 || !strings.Contains(output.String(), "conftest.star may override test defaults") {
		t.Errorf("exit %d, output %q", exit, output.String())
	}
	c.Disconnect(t, false)
}

// The skip and xfail marks must give the same result as in skytest.
func TestDebugTestModeHonoursTestMeta(t *testing.T) {
	const skip = "__test_meta__ = {'test_a': {'skip': 'later'}}\ndef test_a():\n    fail('ran')\n"
	const xfail = "__test_meta__ = {'test_a': {'xfail': 'bug 1'}}\n"
	for _, tc := range []struct {
		name string
		src  string
		only string // testName
		exit int
		want string // all output, or how it starts if the exit code is 1
	}{
		{"skip", skip + "def test_b():\n    pass\n", "", 0, "SKIP test_a: later\nPASS test_b\n1 passed, 0 failed, 1 skipped\n"},
		{"skip with a fixture", "__test_meta__ = {'test_a': {'skip': True}}\ndef test_a(x):\n    pass\n", "", 0, "SKIP test_a\n"},
		{"skipped test by name", skip, "test_a", 1, "skytest skips test_a: later\nFAIL test_a:"},
		{"xfail", xfail + "def test_a():\n    fail('known')\n", "", 0, "XFAIL test_a: bug 1\n"},
		{"xfail by name", xfail + "def test_a():\n    fail('known')\n", "test_a", 0, "XFAIL test_a: bug 1\n"},
		{"xfail that passes", xfail + "def test_a():\n    pass\n", "", 1, "XPASS test_a: bug 1\n"},
		{"xfail with a failing setup", xfail + "def setup():\n    fail('s')\ndef test_a():\n    fail('known')\n", "", 1, "FAIL test_a (setup):"},
		{"xfail with a failing teardown", xfail + "def teardown():\n    fail('t')\ndef test_a():\n    fail('known')\n", "", 1, "FAIL test_a:"},
		{"unknown test", "__test_meta__ = {'test_x': {'skip': True}}\ndef test_a():\n    pass\n", "", 1, "FAIL: __test_meta__: unknown test"},
		{"markers only", "__test_meta__ = {'test_a': {'markers': ['slow']}}\ndef test_a():\n    pass\n", "", 0, "PASS test_a\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prog := writeStarFile(t, t.TempDir(), "a_test.star", tc.src)
			if tc.only == "" {
				result, err := tester.New(tester.DefaultOptions()).RunFile(prog, []byte(tc.src))
				if failed := err != nil || result.HasFailures(); failed != (tc.exit != 0) {
					t.Errorf("skytest failed = %v (%v), want exit %d", failed, err, tc.exit)
				}
			}

			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "mode": "test", "testName": tc.only})
			c.ConfigurationDone(t)
			exit, events := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, o := range events {
				output.WriteString(o.Output)
			}
			got := output.String()
			if exit != tc.exit || !strings.HasPrefix(got, tc.want) || (exit == 0 && got != tc.want) {
				t.Errorf("exit %d, output %q; want exit %d, %q", exit, got, tc.exit, tc.want)
			}
			c.Disconnect(t, false)
		})
	}
}

// Using a placeholder is an error of the test setup, so an xfail mark does not expect it.
func TestDebugTestModeXFailDoesNotCoverStubs(t *testing.T) {
	dir := t.TempDir()
	stubs := writeStarFile(t, dir, "host.star", "unavailable = stub.value('rule', type = 'host')\n")
	prog := writeStarFile(t, dir, "a_test.star", "__test_meta__ = {'test_a': {'xfail': True}}\ndef test_a():\n    unavailable()\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "mode": "test", "stubs": []string{stubs}})
	c.ConfigurationDone(t)
	exit, events := c.DrainUntilTerminated(t)
	if exit != 1 || len(events) == 0 || !strings.HasPrefix(events[0].Output, "FAIL test_a:") {
		t.Errorf("exit %d, output %+v; want exit 1 with FAIL test_a", exit, events)
	}
	c.Disconnect(t, false)
}

// Loaded names stay visible in the debugger, and a test can still use recursion if the
// launch request allows it.
func TestDebugTestModeInspectsLoadedNames(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "lib.star", "limit = 7\n")
	prog := writeStarFile(t, dir, "a_test.star", "load('lib.star', 'limit')\ndef down(n):\n    return n and down(n - 1)\ndef test_a():\n    x = down(3)\n    pass\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "mode": "test", "recursion": true})
	c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 6})
	c.ConfigurationDone(t)
	stopped, _ := c.DrainUntilStopped(t)
	frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0].Id
	for expr, want := range map[string]string{"limit": "7", "x": "0", "len(set([1, 1]))": "1"} {
		if got := c.Evaluate(t, expr, frame, "repl").Body.Result; got != want {
			t.Errorf("%s = %q, want %q", expr, got, want)
		}
	}
	c.Continue(t, stopped.Body.ThreadId)
	if exit, _ := c.DrainUntilTerminated(t); exit != 0 {
		t.Errorf("exit %d, want 0", exit)
	}
	c.Disconnect(t, false)
}

func TestDebugTestModeValidationAndDualFailures(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "edge_test.star", strings.Join([]string{
		"def setup():",
		"    pass",
		"def teardown():",
		"    fail('teardown_boom')",
		"def test_both_fail():",
		"    assert.eq(1, 2)",
		"def test_needs_param(ctx):",
		"    pass",
		"",
	}, "\n"))

	// 1. Conflicting mode="run" with non-empty testName must be rejected at Launch.
	c1 := daptest.StartPipe(t, debugger.NewAdapter())
	c1.Initialize(t)
	c1.ExpectInitialized(t)
	badSeq := c1.Send(t, &dap.LaunchRequest{
		Request:   dap.Request{Command: "launch"},
		Arguments: []byte(`{"program":"` + prog + `","mode":"run","testName":"test_both_fail"}`),
	})
	c1.ExpectErrorFor(t, badSeq, "launch", true)
	c1.Disconnect(t, false)

	// 2. Named test selection rejects non-test_* names such as "setup" at Launch before running module code.
	c2 := daptest.StartPipe(t, debugger.NewAdapter())
	c2.Initialize(t)
	c2.ExpectInitialized(t)
	badNameSeq := c2.Send(t, &dap.LaunchRequest{
		Request:   dap.Request{Command: "launch"},
		Arguments: []byte(`{"program":"` + prog + `","mode":"test","testName":"setup"}`),
	})
	c2.ExpectErrorFor(t, badNameSeq, "launch", true)
	c2.Disconnect(t, false)

	// 3. Running all tests reports BOTH test body AND teardown failures plus parameterized-test diagnostic.
	c3 := daptest.StartPipe(t, debugger.NewAdapter())
	c3.Initialize(t)
	c3.ExpectInitialized(t)
	c3.Launch(t, map[string]any{"program": prog, "mode": "test"})
	c3.ConfigurationDone(t)
	exit3, out3 := c3.DrainUntilTerminated(t)
	if exit3 != 1 {
		t.Fatalf("dual-failure exitCode = %d, want 1", exit3)
	}
	var err3, std3 strings.Builder
	for _, o := range out3 {
		switch o.Category {
		case "stderr":
			err3.WriteString(o.Output)
		case "stdout":
			std3.WriteString(o.Output)
		}
	}
	for _, want := range []string{"FAIL test_both_fail:", "FAIL test_both_fail (teardown):", "teardown_boom", "FAIL test_needs_param: parameterized/fixture tests"} {
		if !strings.Contains(err3.String(), want) {
			t.Fatalf("stderr %q missing %q", err3.String(), want)
		}
	}
	if !strings.Contains(std3.String(), "0 passed, 2 failed") {
		t.Fatalf("stdout = %q, want 0 passed, 2 failed", std3.String())
	}
	c3.Disconnect(t, false)
}

func TestFunctionBreakpointsAndLoadedSources(t *testing.T) {
	dir := t.TempDir()
	libPath := writeStarFile(t, dir, "lib.bzl", `def compute(n):
    res = n * 10
    return res
`)
	unusedPath := writeStarFile(t, dir, "unused.star", `x = 1
`)
	mainPath := writeStarFile(t, dir, "main.star", `load(":lib.bzl", "compute")

def loop_sum(limit):
    total = 0
    i = 0
    while i < limit:
        total += i
        i += 1
    return total

a = compute(1)
b = compute(3)
c = loop_sum(4)
print(a, b, c)
`)

	c := daptest.StartPipe(t, debugger.NewAdapter())
	initResp := c.Initialize(t)
	if !initResp.Body.SupportsFunctionBreakpoints || !initResp.Body.SupportsLoadedSourcesRequest {
		t.Fatalf("expected function breakpoint and loadedSources capabilities: %+v", initResp.Body)
	}
	c.ExpectInitialized(t)

	// Set a breakpoint in an unrelated unimported file to verify it is NOT
	// leaked into loadedSources.
	c.SetBreakpoints(t, unusedPath, dap.SourceBreakpoint{Line: 1})

	// Set valid + invalid function breakpoints before Launch and before lib.bzl is loaded.
	fnSeq := c.Send(t, &dap.SetFunctionBreakpointsRequest{
		Request: dap.Request{Command: "setFunctionBreakpoints"},
		Arguments: dap.SetFunctionBreakpointsArguments{
			Breakpoints: []dap.FunctionBreakpoint{
				{Name: "lib.bzl:compute", Condition: "n == 3", HitCondition: "== 1"},
				{Name: "loop_sum"},
				{Name: ""},
				{Name: "bad_hit", HitCondition: "nope"},
				{Name: "sub/lib.bzl:compute"},
				{Name: "//pkg:lib.bzl:compute"},
			},
		},
	})
	fnMsg := c.ReadMessage(t)
	fnResp, ok := fnMsg.(*dap.SetFunctionBreakpointsResponse)
	if !ok || fnResp.RequestSeq != fnSeq || !fnResp.Success {
		t.Fatalf("unexpected setFunctionBreakpoints response: %T %#v", fnMsg, fnMsg)
	}
	if len(fnResp.Body.Breakpoints) != 6 {
		t.Fatalf("got %d function breakpoints, want 6", len(fnResp.Body.Breakpoints))
	}
	if !fnResp.Body.Breakpoints[0].Verified || !fnResp.Body.Breakpoints[1].Verified {
		t.Fatalf("expected valid function breakpoints to be verified: %+v", fnResp.Body.Breakpoints)
	}
	for _, idx := range []int{2, 3, 4, 5} {
		if fnResp.Body.Breakpoints[idx].Verified || fnResp.Body.Breakpoints[idx].Message == "" {
			t.Fatalf("expected invalid function breakpoint[%d] to be unverified with message: %+v", idx, fnResp.Body.Breakpoints[idx])
		}
	}

	c.Launch(t, map[string]any{"program": mainPath})
	c.ConfigurationDone(t)

	// First stop: lib.bzl:compute(3) (compute(1) skipped by condition n == 3).
	stopped1, _ := c.DrainUntilStopped(t)
	if stopped1.Body.Reason != "function breakpoint" {
		t.Fatalf("stop1 reason = %q, want %q", stopped1.Body.Reason, "function breakpoint")
	}
	st1 := c.StackTrace(t, 1)
	if len(st1.Body.StackFrames) == 0 || st1.Body.StackFrames[0].Name != "compute" || st1.Body.StackFrames[0].Line != 2 {
		t.Fatalf("unexpected stop1 stack: %+v", st1.Body.StackFrames)
	}
	evN := c.Evaluate(t, "n", st1.Body.StackFrames[0].Id, "watch")
	if evN.Body.Result != "3" {
		t.Fatalf("eval n = %q, want 3", evN.Body.Result)
	}

	// Verify loadedSources returns both main.star and lazily loaded lib.bzl.
	lsSeq := c.Send(t, &dap.LoadedSourcesRequest{
		Request: dap.Request{Command: "loadedSources"},
	})
	lsMsg := c.ReadMessage(t)
	lsResp, ok := lsMsg.(*dap.LoadedSourcesResponse)
	if !ok || lsResp.RequestSeq != lsSeq || !lsResp.Success {
		t.Fatalf("unexpected loadedSources response: %T %#v", lsMsg, lsMsg)
	}
	var loaded []string
	for _, s := range lsResp.Body.Sources {
		loaded = append(loaded, filepath.Base(s.Path))
	}
	joinedLoaded := strings.Join(loaded, ",")
	if !strings.Contains(joinedLoaded, filepath.Base(mainPath)) ||
		!strings.Contains(joinedLoaded, filepath.Base(libPath)) {
		t.Fatalf("loadedSources = %v, want both %s and %s", loaded, filepath.Base(mainPath), filepath.Base(libPath))
	}
	if strings.Contains(joinedLoaded, filepath.Base(unusedPath)) {
		t.Fatalf("loadedSources = %v must NOT include unimported file %s", loaded, filepath.Base(unusedPath))
	}

	// Second stop: loop_sum(4) triggers ONCE on entry (NOT on each while iteration).
	c.Continue(t, 1)
	stopped2, _ := c.DrainUntilStopped(t)
	if stopped2.Body.Reason != "function breakpoint" {
		t.Fatalf("stop2 reason = %q, want %q", stopped2.Body.Reason, "function breakpoint")
	}
	st2 := c.StackTrace(t, 1)
	if len(st2.Body.StackFrames) == 0 || st2.Body.StackFrames[0].Name != "loop_sum" || st2.Body.StackFrames[0].Line != 4 {
		t.Fatalf("unexpected stop2 stack: %+v", st2.Body.StackFrames)
	}

	// Continue must finish cleanly without re-triggering loop_sum inside the while loop.
	c.Continue(t, 1)
	exitCode, outputs := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0 (outputs=%+v)", exitCode, outputs)
	}
	c.Disconnect(t, false)
}

func TestAssertionExceptionBreakpointsAndExceptionInfo(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "exc_test.star", `def test_expected_fails():
    assert.fails(lambda: assert.eq(1, 2))
    assert.fails(lambda: assert.fails(lambda: None))

def test_outer_assert_fails_misses():
    assert.fails(lambda: None)

def test_real_failure():
    got = 4
    want = 5
    assert.eq(got, want)

def test_normal_stop():
    marker = 99
    assert.eq(marker, 99)
`)

	c := daptest.StartPipe(t, debugger.NewAdapter())
	initResp := c.Initialize(t)
	if !initResp.Body.SupportsExceptionInfoRequest || len(initResp.Body.ExceptionBreakpointFilters) == 0 {
		t.Fatalf("expected exception breakpoint capabilities: %+v", initResp.Body)
	}
	c.ExpectInitialized(t)

	c.Launch(t, map[string]any{"program": prog, "mode": "test"})

	// Enable the "assertion" exception breakpoint filter and set an ordinary
	// line breakpoint inside test_normal_stop (line 14).
	c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 14})
	excBPSeq := c.Send(t, &dap.SetExceptionBreakpointsRequest{
		Request: dap.Request{Command: "setExceptionBreakpoints"},
		Arguments: dap.SetExceptionBreakpointsArguments{
			Filters: []string{"assertion"},
		},
	})
	excBPMsg := c.ReadMessage(t)
	excBPResp, ok := excBPMsg.(*dap.SetExceptionBreakpointsResponse)
	if !ok || excBPResp.RequestSeq != excBPSeq || !excBPResp.Success {
		t.Fatalf("unexpected setExceptionBreakpoints response: %T %#v", excBPMsg, excBPMsg)
	}

	c.ConfigurationDone(t)

	// 1. test_expected_fails (including nested assert.fails) must NOT stop;
	// first stop must be test_normal_stop (alphabetical order: test_expected_fails,
	// test_normal_stop, test_outer_assert_fails_misses, test_real_failure).
	var allOutputs []dap.OutputEventBody
	stopNormal, outs0 := c.DrainUntilStopped(t)
	allOutputs = append(allOutputs, outs0...)
	if stopNormal.Body.Reason != "breakpoint" {
		t.Fatalf("stopNormal reason = %q, want %q", stopNormal.Body.Reason, "breakpoint")
	}
	// exceptionInfo on a normal (non-exception) stop must fail cleanly.
	nonExcSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 1},
	})
	c.ExpectErrorFor(t, nonExcSeq, "exceptionInfo", false)
	c.Continue(t, 1)

	// 2. test_outer_assert_fails_misses: outermost assert.fails itself fails and MUST stop.
	stopFails, outs1 := c.DrainUntilStopped(t)
	allOutputs = append(allOutputs, outs1...)
	if stopFails.Body.Reason != "exception" {
		t.Fatalf("stopFails reason = %q, want %q", stopFails.Body.Reason, "exception")
	}
	infoFailsSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 1},
	})
	infoFailsMsg := c.ReadMessage(t)
	infoFailsResp, ok := infoFailsMsg.(*dap.ExceptionInfoResponse)
	if !ok || infoFailsResp.RequestSeq != infoFailsSeq || infoFailsResp.Body.ExceptionId != "assert.fails" {
		t.Fatalf("unexpected assert.fails exceptionInfo: %T %#v", infoFailsMsg, infoFailsMsg)
	}
	c.Continue(t, 1)

	// 3. test_real_failure stops at assert.eq(got, want).
	stopped, outs2 := c.DrainUntilStopped(t)
	allOutputs = append(allOutputs, outs2...)
	if stopped.Body.Reason != "exception" {
		t.Fatalf("stopped reason = %q, want %q", stopped.Body.Reason, "exception")
	}
	st := c.StackTrace(t, 1)
	if len(st.Body.StackFrames) == 0 || st.Body.StackFrames[0].Name != "test_real_failure" || st.Body.StackFrames[0].Line != 11 {
		t.Fatalf("unexpected exception stack: %+v", st.Body.StackFrames)
	}

	// Inspect live locals before unwinding, and ensure scratch evaluation of a
	// failing assert does NOT nest a second exception pause.
	frameID := st.Body.StackFrames[0].Id
	if got := c.Evaluate(t, "got", frameID, "watch").Body.Result; got != "4" {
		t.Fatalf("eval got = %q, want 4", got)
	}
	if want := c.Evaluate(t, "want", frameID, "watch").Body.Result; want != "5" {
		t.Fatalf("eval want = %q, want 5", want)
	}
	c.EvaluateError(t, "assert.eq(1, 2)", frameID, "repl", true)

	// Invalid threadId in exceptionInfo must error while valid threadId=1 still succeeds.
	badThreadSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 99},
	})
	c.ExpectErrorFor(t, badThreadSeq, "exceptionInfo", false)

	infoSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 1},
	})
	infoMsg := c.ReadMessage(t)
	infoResp, ok := infoMsg.(*dap.ExceptionInfoResponse)
	if !ok || infoResp.RequestSeq != infoSeq || !infoResp.Success {
		t.Fatalf("unexpected exceptionInfo response: %T %#v", infoMsg, infoMsg)
	}
	if infoResp.Body.ExceptionId != "assert.eq" || infoResp.Body.Description == "" {
		t.Fatalf("unexpected exceptionInfo body: %+v", infoResp.Body)
	}

	// Resume: failures still propagate normally so both failing tests report FAIL and exit 1.
	c.Continue(t, 1)
	exitCode, outs3 := c.DrainUntilTerminated(t)
	allOutputs = append(allOutputs, outs3...)
	if exitCode != 1 {
		t.Fatalf("exitCode = %d, want 1", exitCode)
	}
	var stdout, stderr strings.Builder
	for _, o := range allOutputs {
		switch o.Category {
		case "stdout":
			stdout.WriteString(o.Output)
		case "stderr":
			stderr.WriteString(o.Output)
		}
	}
	if !strings.Contains(stdout.String(), "PASS test_expected_fails") ||
		!strings.Contains(stdout.String(), "PASS test_normal_stop") ||
		!strings.Contains(stderr.String(), "FAIL test_outer_assert_fails_misses:") ||
		!strings.Contains(stderr.String(), "FAIL test_real_failure:") {
		t.Fatalf("unexpected test outputs stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	// ExceptionInfo after termination must fail cleanly.
	staleSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 1},
	})
	c.ExpectErrorFor(t, staleSeq, "exceptionInfo", false)
	c.Disconnect(t, false)
}

func TestDebugTestStubs(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "first.star", "def provider(name):\n    return stub.record(name, fields = ['text'])\n")
	writeStarFile(t, dir, "second.star", "Greeting = provider('Greeting')\nunused = stub.value('unused', type = 'host')\n")
	helper := writeStarFile(t, dir, "helper.bzl", "def greet(name):\n    return Greeting(text = 'Hi ' + name)\n")
	prog := writeStarFile(t, dir, "greet_test.star", `load(":helper.bzl", "greet")

def test_greeting():
    assert.eq(greet("Al").text, "Hi Al")
    assert.eq(type(provider), "builtin_function_or_method")

def test_other():
    fail("not selected")
`)
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{
		"program": prog, "cwd": dir, "mode": "test", "testName": "test_greeting",
		"stubs": []string{"first.star", "second.star"},
	})
	// Replace a pending breakpoint before the environment is available.
	retired := c.SetBreakpoints(t, helper, dap.SourceBreakpoint{Line: 1}).Body.Breakpoints[0]
	pending := c.SetBreakpoints(t, helper, dap.SourceBreakpoint{Line: 2}).Body.Breakpoints[0]
	if retired.Id == pending.Id {
		t.Fatalf("replacement reused breakpoint %d", retired.Id)
	}
	if pending.Verified || !strings.Contains(pending.Message, "waiting") {
		t.Fatalf("expected pending breakpoint, got %+v", pending)
	}
	c.ConfigurationDone(t)
	changed, ok := c.ReadMessage(t).(*dap.BreakpointEvent)
	if !ok || !changed.Body.Breakpoint.Verified || changed.Body.Breakpoint.Id != pending.Id {
		t.Fatalf("breakpoint not re-verified: %+v", changed)
	}
	stopped, _ := c.DrainUntilStopped(t)
	frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
	if frame.Line != 2 || frame.Name != "greet" {
		t.Fatalf("stopped at %+v", frame)
	}
	if got := c.Evaluate(t, "name", frame.Id, "repl").Body.Result; got != `"Al"` {
		t.Fatalf("name = %s", got)
	}
	// Rendering a placeholder must not count as using it in the test.
	c.Evaluate(t, "unused", frame.Id, "repl")
	c.EvaluateError(t, "bool(unused)", frame.Id, "watch", false)
	c.Continue(t, stopped.Body.ThreadId)
	code, outputs := c.DrainUntilTerminated(t)
	if code != 0 {
		t.Fatalf("test with stubs exited %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugStubMisuseSurvivesInspection(t *testing.T) {
	dir := t.TempDir()
	stubs := writeStarFile(t, dir, "host.star", "unavailable = stub.value('rule', type = 'host')\n")
	prog := writeStarFile(t, dir, "host_test.star", `def test_branch():
    if unavailable:
        pass
    breakpoint()

def test_next():
    assert.eq(type(unavailable), "host")
`)
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "mode": "test", "stubs": []string{stubs}})
	c.ConfigurationDone(t)
	stopped, _ := c.DrainUntilStopped(t)
	frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
	c.Evaluate(t, "unavailable", frame.Id, "repl")
	c.Continue(t, stopped.Body.ThreadId)
	code, outputs := c.DrainUntilTerminated(t)
	var log strings.Builder
	for _, output := range outputs {
		log.WriteString(output.Output)
	}
	if code != 1 || !strings.Contains(log.String(), "FAIL test_branch: host stub rule") || !strings.Contains(log.String(), "PASS test_next") {
		t.Fatalf("exit %d: %s", code, log.String())
	}
	c.Disconnect(t, false)
}

func TestDebugStubInputs(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "main.star", "def test_run():\n    pass\n")
	stubs := writeStarFile(t, dir, "bad.star", "fail('broken stub')\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	for _, tc := range []struct{ mode, path string }{
		{"run", stubs}, {"test", dir}, {"test", stubs + ".missing"},
	} {
		args, err := json.Marshal(debugger.LaunchArgs{Program: prog, Mode: tc.mode, Stubs: []string{tc.path}})
		if err != nil {
			t.Fatal(err)
		}
		seq := c.Send(t, &dap.LaunchRequest{Request: dap.Request{Command: "launch"}, Arguments: args})
		c.ExpectErrorFor(t, seq, "launch", true)
	}
	c.Launch(t, map[string]any{"program": prog, "testName": "test_run", "stubs": []string{stubs}})
	c.ConfigurationDone(t)
	code, outputs := c.DrainUntilTerminated(t)
	if code != 1 || len(outputs) == 0 || !strings.Contains(outputs[0].Output, "broken stub") {
		t.Fatalf("bad stub exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugTestPreludes(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "stub.star", "def host():\n    return 7\n")
	writeStarFile(t, dir, "shared.bzl", "def shared():\n    return host()\n")
	writeStarFile(t, dir, "first.star", "load(':shared.bzl', 'shared')\nshared_fn = shared\nvalue = 'first'\noriginal = value\n")
	writeStarFile(t, dir, "second.star", "value = 'second'\nfrom_prelude = shared_fn\nstub_result = host()\n")
	prog := writeStarFile(t, dir, "main_test.star", `load(":shared.bzl", "shared")
def test_prelude():
    assert.eq(original, "first")
    assert.eq(value, "second")
    assert.eq(from_prelude, shared)
    assert.eq(shared(), 7)
    assert.eq(stub_result, 7)
`)
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{
		"program": prog, "cwd": dir, "mode": "test", "noDebug": true,
		"preludes": []string{"first.star", "second.star"}, "stubs": []string{"stub.star"},
	})
	c.ConfigurationDone(t)
	code, outputs := c.DrainUntilTerminated(t)
	if code != 0 {
		t.Fatalf("prelude test exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugTestPreludeFailures(t *testing.T) {
	for _, tc := range []struct {
		name, prelude, helper, test, want string
	}{
		{"isolation", "secret = 42\n", "result = secret\n", "load(':helper.bzl', 'result')\ndef test_run():\n    pass\n", "undefined: secret"},
		{"frozen", "items = []\n", "unused = 0\n", "def test_run():\n    items.append(1)\n", "frozen"},
		{"placeholder", "result = bool(host)\n", "unused = 0\n", "def test_run():\n    pass\n", "host stub rule"},
		{"execution", "fail('prelude failed')\n", "unused = 0\n", "def test_run():\n    pass\n", "prelude failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeStarFile(t, dir, "prelude.star", tc.prelude)
			writeStarFile(t, dir, "stub.star", "host = stub.value('rule', type = 'host')\n")
			writeStarFile(t, dir, "helper.bzl", tc.helper)
			prog := writeStarFile(t, dir, "main_test.star", tc.test)
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "noDebug": true, "stubs": []string{"stub.star"}, "preludes": []string{"prelude.star"}})
			c.ConfigurationDone(t)
			code, outputs := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, o := range outputs {
				output.WriteString(o.Output)
			}
			if code != 1 || !strings.Contains(output.String(), tc.want) {
				t.Fatalf("exit %d, output %q; want failure containing %q", code, output.String(), tc.want)
			}
			c.Disconnect(t, false)
		})
	}
}

func TestDebugPreludeBreakpoint(t *testing.T) {
	dir := t.TempDir()
	prelude := writeStarFile(t, dir, "prelude.star", "def helper():\n    return 42\n")
	prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    assert.eq(helper(), 42)\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "preludes": []string{"prelude.star"}})
	pending := c.SetBreakpoints(t, prelude, dap.SourceBreakpoint{Line: 2}).Body.Breakpoints[0]
	if pending.Verified {
		t.Fatalf("prelude breakpoint should be pending: %+v", pending)
	}
	c.ConfigurationDone(t)
	changed, ok := c.ReadMessage(t).(*dap.BreakpointEvent)
	if !ok || !changed.Body.Breakpoint.Verified || changed.Body.Breakpoint.Id != pending.Id {
		t.Fatalf("prelude breakpoint not re-verified: %+v", changed)
	}
	stopped, _ := c.DrainUntilStopped(t)
	frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
	if frame.Name != "helper" || frame.Line != 2 {
		t.Fatalf("stopped at %+v", frame)
	}
	c.Continue(t, stopped.Body.ThreadId)
	code, outputs := c.DrainUntilTerminated(t)
	if code != 0 {
		t.Fatalf("prelude breakpoint exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugPreludeLaunchAndTerminate(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    fail('must not run')\n")
	prelude := writeStarFile(t, dir, "setup.star", "breakpoint()\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	for _, tc := range []struct{ mode, path string }{
		{"run", prelude}, {"test", dir}, {"test", prelude + ".missing"},
	} {
		args, err := json.Marshal(debugger.LaunchArgs{Program: prog, Mode: tc.mode, Preludes: []string{tc.path}})
		if err != nil {
			t.Fatal(err)
		}
		seq := c.Send(t, &dap.LaunchRequest{Request: dap.Request{Command: "launch"}, Arguments: args})
		c.ExpectErrorFor(t, seq, "launch", true)
	}
	c.Launch(t, map[string]any{"program": prog, "testName": "test_run", "preludes": []string{prelude}})
	c.ConfigurationDone(t)
	stopped, _ := c.DrainUntilStopped(t)
	frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
	if frame.Source == nil || filepath.Base(frame.Source.Path) != "setup.star" {
		t.Fatalf("expected prelude frame, got %+v", frame)
	}
	c.Send(t, &dap.TerminateRequest{Request: dap.Request{Command: "terminate"}})
	daptest.ExpectType[*dap.TerminateResponse](t, c)
	code, outputs := c.DrainUntilTerminated(t)
	if code != 1 || len(outputs) != 0 {
		t.Fatalf("termination exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestPreloadedPreludeBreakpoints(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "first.star", "load(':second.star', 'item')\n")
	second := writeStarFile(t, dir, "second.star", "item = 1\nnext_item = 2\n")
	prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    assert.eq(next_item, 2)\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "preludes": []string{"first.star", "second.star"}})
	c.SetBreakpoints(t, second, dap.SourceBreakpoint{Line: 1}, dap.SourceBreakpoint{Line: 2, HitCondition: "== 2"})
	c.ConfigurationDone(t)
	for range 2 {
		if ev := daptest.ExpectType[*dap.BreakpointEvent](t, c); !ev.Body.Breakpoint.Verified {
			t.Fatalf("not verified: %+v", ev)
		}
	}
	// Line 1 runs first via load(), then at explicit initialization. Line
	// 2 should stop only on the second execution, with its hit count intact.
	for _, want := range []int{1, 1, 2} {
		stopped, _ := c.DrainUntilStopped(t)
		frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
		if frame.Line != want {
			t.Fatalf("stopped on %d, want %d", frame.Line, want)
		}
		c.Continue(t, stopped.Body.ThreadId)
	}
	code, outputs := c.DrainUntilTerminated(t)
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugTestConfigOptIn(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", "[test]\nprelude = ['old.star']\n")
	writeStarFile(t, dir, "new.star", "value = 'from config'\n")
	prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    assert.eq(value, 'from config')\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true, "noDebug": true})
	// Discovery must happen after configurationDone, not during launch.
	writeStarFile(t, dir, "sky.toml", "[test]\nprelude = ['new.star']\n")
	c.ConfigurationDone(t)
	code, outputs := c.DrainUntilTerminated(t)
	if code != 0 {
		t.Fatalf("configured test exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugTestConfigPrecedence(t *testing.T) {
	dir := t.TempDir()
	configDir := filepath.Join(dir, "config")
	if err := os.Mkdir(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SKY_CONFIG", "config/sky.toml")
	writeStarFile(t, configDir, "sky.toml", "[test]\nstubs = ['stub.star']\nprelude = ['prelude.star']\n")
	writeStarFile(t, configDir, "stub.star", "def host():\n    return 'config'\n")
	writeStarFile(t, configDir, "prelude.star", "base = 'config'\nvalue = 'original'\n")
	writeStarFile(t, dir, "stub.star", "def host():\n    return 'explicit'\n")
	writeStarFile(t, dir, "prelude.star", "value = base + '-explicit'\n")
	prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    assert.eq(host(), 'explicit')\n    assert.eq(value, 'config-explicit')\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true, "noDebug": true,
		"stubs": []string{"stub.star"}, "preludes": []string{"prelude.star"}})
	c.ConfigurationDone(t)
	code, outputs := c.DrainUntilTerminated(t)
	if code != 0 {
		t.Fatalf("config precedence exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugTestConfigOptOutAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name, config, env, mode, want string
		optIn                         bool
		conflict                      bool
	}{
		{name: "opt out", config: "invalid [toml", mode: "test"},
		{name: "malformed", config: "invalid [toml", mode: "test", optIn: true, want: "test config"},
		{name: "missing env", env: "missing.toml", mode: "test", optIn: true, want: "SKY_CONFIG"},
		{name: "conflict", config: "[test]\n", mode: "test", optIn: true, conflict: true, want: "config"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", tc.env)
			dir := t.TempDir()
			if tc.config != "" {
				writeStarFile(t, dir, "sky.toml", tc.config)
			}
			if tc.conflict {
				writeStarFile(t, dir, "config.sky", "def configure():\n    return {}\n")
			}
			prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    pass\n")
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": tc.mode, "useTestConfig": tc.optIn, "noDebug": true})
			c.ConfigurationDone(t)
			code, outputs := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, item := range outputs {
				output.WriteString(item.Output)
			}
			if tc.want == "" && code != 0 || tc.want != "" && (code != 1 || !strings.Contains(output.String(), tc.want)) {
				t.Fatalf("exit %d, output %q, want %q", code, output.String(), tc.want)
			}
			c.Disconnect(t, false)
		})
	}
}

func TestDebugTestConfigRejectsRunMode(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "main.star", "pass\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	args, err := json.Marshal(map[string]any{"program": prog, "mode": "run", "useTestConfig": true})
	if err != nil {
		t.Fatal(err)
	}
	seq := c.Send(t, &dap.LaunchRequest{Request: dap.Request{Command: "launch"}, Arguments: args})
	c.ExpectErrorFor(t, seq, "launch", true)
	c.Disconnect(t, false)
}

func TestDebugTestConfigFilesAndBreakpoint(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", "[test]\nprelude = ['helper.star']\n")
	writeStarFile(t, dir, "helper.star", "value = 42\n")
	prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    assert.eq(value, 42)\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true})
	pending := c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 2}).Body.Breakpoints[0]
	if pending.Verified || !strings.Contains(pending.Message, "config") {
		t.Fatalf("expected config-pending breakpoint: %+v", pending)
	}
	c.ConfigurationDone(t)
	verified := false
	for {
		msg := c.ReadMessage(t)
		switch event := msg.(type) {
		case *dap.BreakpointEvent:
			if event.Body.Breakpoint.Id == pending.Id && event.Body.Breakpoint.Verified {
				verified = true
			}
		case *dap.StoppedEvent:
			if !verified {
				t.Fatal("breakpoint stopped without re-verification")
			}
			c.Continue(t, event.Body.ThreadId)
			code, outputs := c.DrainUntilTerminated(t)
			if code != 0 {
				t.Fatalf("exit %d: %+v", code, outputs)
			}
			c.Disconnect(t, false)
			return
		default:
			t.Fatalf("unexpected message while waiting for breakpoint: %T", msg)
		}
	}
}

func TestDebugTestConfigRejectsInvalidFiles(t *testing.T) {
	for _, name := range []string{"missing.star", "."} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			dir := t.TempDir()
			writeStarFile(t, dir, "sky.toml", "[test]\nstubs = ['"+name+"']\n")
			prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    pass\n")
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true, "noDebug": true})
			c.ConfigurationDone(t)
			code, outputs := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, item := range outputs {
				output.WriteString(item.Output)
			}
			if code != 1 || !strings.Contains(output.String(), "regular file") {
				t.Fatalf("exit %d, output %q", code, output.String())
			}
			c.Disconnect(t, false)
		})
	}
}

func TestDebugTestStarlarkConfig(t *testing.T) {
	for _, name := range []string{"config.sky", "sky.star"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			dir := t.TempDir()
			writeStarFile(t, dir, name, "def configure():\n    return {'test': {'prelude': ['helper.star']}}\n")
			writeStarFile(t, dir, "helper.star", "value = 42\n")
			prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    assert.eq(value, 42)\n")
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true, "noDebug": true})
			c.ConfigurationDone(t)
			code, outputs := c.DrainUntilTerminated(t)
			if code != 0 {
				t.Fatalf("Starlark config exit %d: %+v", code, outputs)
			}
			c.Disconnect(t, false)
		})
	}
}

func TestDebugTestConfigCustomPrefix(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", "[test]\nprefix = \"check_\"\n")
	prog := writeStarFile(t, dir, "suite_test.star", "def check_one():\n    assert.eq(1, 1)\n\ndef test_ignored():\n    fail('must not run')\n")

	// Whole-file discovery runs check_one and skips test_ignored.
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true, "noDebug": true})
	c.ConfigurationDone(t)
	code, outputs := c.DrainUntilTerminated(t)
	var out strings.Builder
	for _, item := range outputs {
		out.WriteString(item.Output)
	}
	if code != 0 || !strings.Contains(out.String(), "PASS check_one") || strings.Contains(out.String(), "test_ignored") {
		t.Fatalf("all tests: exit %d, output %q", code, out.String())
	}
	c.Disconnect(t, false)

	// Single named selection honors configured prefix.
	c2 := daptest.StartPipe(t, debugger.NewAdapter())
	c2.Initialize(t)
	c2.ExpectInitialized(t)
	c2.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "testName": "check_one", "useTestConfig": true, "noDebug": true})
	c2.ConfigurationDone(t)
	code, outputs = c2.DrainUntilTerminated(t)
	out.Reset()
	for _, item := range outputs {
		out.WriteString(item.Output)
	}
	if code != 0 || !strings.Contains(out.String(), "PASS check_one") {
		t.Fatalf("named test: exit %d, output %q", code, out.String())
	}
	c2.Disconnect(t, false)

	// Named selection violating the configured prefix fails clearly.
	c3 := daptest.StartPipe(t, debugger.NewAdapter())
	c3.Initialize(t)
	c3.ExpectInitialized(t)
	c3.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "testName": "test_ignored", "useTestConfig": true, "noDebug": true})
	c3.ConfigurationDone(t)
	code, outputs = c3.DrainUntilTerminated(t)
	out.Reset()
	for _, item := range outputs {
		out.WriteString(item.Output)
	}
	if code != 1 || !strings.Contains(out.String(), `testName must begin with "check_"`) {
		t.Fatalf("wrong prefix: exit %d, output %q", code, out.String())
	}
	c3.Disconnect(t, false)
}

func TestDebugConfiguredRepos(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	pkg := filepath.Join(dir, "dependency", "pkg")
	if err := os.MkdirAll(pkg, 0o700); err != nil {
		t.Fatal(err)
	}
	writeStarFile(t, dir, "sky.toml", "[test]\nprefix = 'check_'\nprelude = ['prelude.star']\n[test.repos]\ntools = 'dependency'\n")
	writeStarFile(t, dir, "prelude.star", "load('@tools//pkg:helper.bzl', 'value')\nfrom_prelude = value\n")
	writeStarFile(t, pkg, "BUILD", "")
	writeStarFile(t, pkg, "inner.bzl", "def inner():\n    return 42\n")
	writeStarFile(t, pkg, "helper.bzl", "load(':inner.bzl', 'inner')\ndef value():\n    return inner()\n")
	prog := writeStarFile(t, dir, "main_test.star", "load('@tools//pkg:helper.bzl', 'value')\ndef check_run():\n    assert.eq(value(), 42)\n    assert.eq(from_prelude, value)\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true, "testName": "check_run", "noDebug": true})
	c.ConfigurationDone(t)
	code, outputs := c.DrainUntilTerminated(t)
	if code != 0 {
		t.Fatalf("mapped repository exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugConfiguredRepoFailures(t *testing.T) {
	for _, tc := range []struct {
		name, module, setup, want string
	}{
		{"unmapped", "@missing//:a.bzl", "", "has no local directory"},
		{"escape", "@tools//:escape.bzl", "escape", "outside"},
		{"cycle", "@tools//:a.bzl", "cycle", "load cycle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			dir := t.TempDir()
			repo := filepath.Join(dir, "repo")
			if err := os.Mkdir(repo, 0o700); err != nil {
				t.Fatal(err)
			}
			writeStarFile(t, dir, "MODULE.bazel", "")
			writeStarFile(t, dir, "sky.toml", "[test.repos]\ntools = 'repo'\n")
			switch tc.setup {
			case "escape":
				outsideDir := t.TempDir()
				outside := writeStarFile(t, outsideDir, "outside.bzl", "x = 1\n")
				if err := os.Symlink(outside, filepath.Join(repo, "escape.bzl")); err != nil {
					t.Fatal(err)
				}
			case "cycle":
				writeStarFile(t, repo, "a.bzl", "load(':b.bzl', 'x')\n")
				writeStarFile(t, repo, "b.bzl", "load(':a.bzl', 'x')\n")
			}
			prog := writeStarFile(t, dir, "main_test.star", "load('"+tc.module+"', 'x')\ndef test_run():\n    pass\n")
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true, "noDebug": true})
			c.ConfigurationDone(t)
			code, outputs := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, o := range outputs {
				output.WriteString(o.Output)
			}
			if code != 1 || !strings.Contains(output.String(), tc.want) {
				t.Fatalf("exit %d output %q; want %q", code, output.String(), tc.want)
			}
			c.Disconnect(t, false)
		})
	}
}

func TestDebugConfiguredRepoBreakpointAndTerminate(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	writeStarFile(t, dir, "sky.toml", "[test.repos]\ntools = 'repo'\n")
	helper := writeStarFile(t, repo, "helper.bzl", "def value():\n    return 42\n")
	realHelper, err := filepath.EvalSymlinks(helper)
	if err != nil {
		t.Fatal(err)
	}
	prog := writeStarFile(t, dir, "main_test.star", "load('@tools//:helper.bzl', 'value')\ndef test_run():\n    assert.eq(value(), 42)\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true})
	pending := c.SetBreakpoints(t, helper, dap.SourceBreakpoint{Line: 2}).Body.Breakpoints[0]
	if pending.Verified {
		t.Fatalf("expected pending breakpoint: %+v", pending)
	}
	c.ConfigurationDone(t)
	verified := false
	for {
		msg := c.ReadMessage(t)
		switch event := msg.(type) {
		case *dap.BreakpointEvent:
			if event.Body.Breakpoint.Id == pending.Id && event.Body.Breakpoint.Verified {
				verified = true
			}
		case *dap.StoppedEvent:
			frame := c.StackTrace(t, event.Body.ThreadId).Body.StackFrames[0]
			if !verified || frame.Source == nil || frame.Source.Path != realHelper || frame.Line != 2 {
				t.Fatalf("verified=%v frame=%+v", verified, frame)
			}
			seq := c.Send(t, &dap.LoadedSourcesRequest{Request: dap.Request{Command: "loadedSources"}})
			response, ok := c.ReadMessage(t).(*dap.LoadedSourcesResponse)
			if !ok || response.RequestSeq != seq {
				t.Fatalf("unexpected loaded sources response: %+v", response)
			}
			found := false
			for _, source := range response.Body.Sources {
				found = found || source.Path == realHelper
			}
			if !found {
				t.Fatalf("mapped source not listed: %+v", response.Body.Sources)
			}
			c.Send(t, &dap.TerminateRequest{Request: dap.Request{Command: "terminate"}})
			daptest.ExpectType[*dap.TerminateResponse](t, c)
			code, outputs := c.DrainUntilTerminated(t)
			if code != 1 {
				t.Fatalf("termination exit %d: %+v", code, outputs)
			}
			c.Disconnect(t, false)
			return
		default:
			t.Fatalf("unexpected message before stop: %T", msg)
		}
	}
}

func TestDebugConfiguredRepoValidation(t *testing.T) {
	for _, tc := range []struct{ name, mapping, want string }{
		{"invalid name", "'@bad' = '.'", "invalid repository name"},
		{"missing directory", "tools = 'missing'", "repository \"tools\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			dir := t.TempDir()
			writeStarFile(t, dir, "sky.toml", "[test.repos]\n"+tc.mapping+"\n")
			prog := writeStarFile(t, dir, "main_test.star", "def test_run():\n    pass\n")
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestConfig": true, "noDebug": true})
			c.ConfigurationDone(t)
			code, outputs := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, item := range outputs {
				output.WriteString(item.Output)
			}
			if code != 1 || !strings.Contains(output.String(), tc.want) {
				t.Fatalf("exit %d output %q; want %q", code, output.String(), tc.want)
			}
			c.Disconnect(t, false)
		})
	}
}

// Some editors on Windows save files with a byte order mark.
func TestDebugFilesWithAByteOrderMark(t *testing.T) {
	const bom = "\ufeff"
	dir := t.TempDir()
	lib := writeStarFile(t, dir, "lib.star", bom+"def double(n):\n    return n * 2\n")
	prog := writeStarFile(t, dir, "main.star", bom+"load(\"lib.star\", \"double\")\nx = double(21)\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})
	for file, line := range map[string]int{lib: 2, prog: 1} {
		bps := c.SetBreakpoints(t, file, dap.SourceBreakpoint{Line: line})
		if got := bps.Body.Breakpoints[0]; !got.Verified || got.Line != line {
			t.Errorf("breakpoint in %s = %+v, want verified at line %d", filepath.Base(file), got, line)
		}
	}
	c.ConfigurationDone(t)
	for _, want := range []int{1, 2} {
		stopped, _ := c.DrainUntilStopped(t)
		if got := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0].Line; got != want {
			t.Errorf("stopped at line %d, want %d", got, want)
		}
		c.Continue(t, stopped.Body.ThreadId)
	}
	if code, output := c.DrainUntilTerminated(t); code != 0 {
		t.Errorf("exit code %d, output %v", code, output)
	}
}

func TestDebugTrustedFixtures(t *testing.T) {
	root := t.TempDir()
	writeStarFile(t, root, "sky.toml", "")
	writeStarFile(t, root, "conftest.star", "def fixture_port(): return 1\ndef fixture_nearest(): return -1\ndef fixture_top(): return 4\n")
	suite := filepath.Join(root, "suite")
	if err := os.Mkdir(suite, 0o700); err != nil {
		t.Fatal(err)
	}
	writeStarFile(t, suite, "helper.star", "BASE = 3\n")
	conftest := writeStarFile(t, suite, "conftest.star", `load(":helper.star", "BASE")
__fixture_config__ = {"shared": "file"}
def fixture_port(): return 2
def fixture_nearest(): return BASE
def fixture_shared():
    print("FILE FIXTURE")
    return []
def fixture_single():
    print("TEST FIXTURE")
    return []
`)
	source := `__test_meta__ = {"test_skip": {"skip": "later"}}
def fixture_port(): return 9
def test_a(port = 80, *, nearest, top, shared, single, mock):
    assert.eq([port, nearest, top], [9, 3, 4])
    assert.eq(single, [])
    single.append(1)
    shared.append(1)
    wrapped = mock.wrap(len)
    assert.eq(wrapped([0]), 1)
    shared.append(wrapped)
def test_b(shared, single, mock):
    assert.eq(shared[0], 1)
    assert.eq(single, [])
    assert.eq(mock.call_count(shared[1]), 0)
def test_skip(missing):
    fail("SKIPPED BODY")
`
	prog := writeStarFile(t, suite, "a_test.star", source)
	ref, err := tester.New(tester.DefaultOptions()).RunFile(prog, []byte(source))
	if err != nil || ref.HasFailures() {
		t.Fatalf("skytest: %v %+v", err, ref)
	}
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "mode": "test", "useTestFixtures": true})
	pending := c.SetBreakpoints(t, conftest, dap.SourceBreakpoint{Line: 6}).Body.Breakpoints[0]
	c.ConfigurationDone(t)
	if bp := daptest.ExpectType[*dap.BreakpointEvent](t, c).Body.Breakpoint; bp.Id != pending.Id || !bp.Verified {
		t.Fatalf("fixture breakpoint was not verified: %+v", bp)
	}
	stopped, _ := c.DrainUntilStopped(t)
	frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
	if frame.Name != "fixture_shared" || frame.Line != 6 {
		t.Fatalf("fixture breakpoint: %+v", frame)
	}
	c.Continue(t, stopped.Body.ThreadId)
	exit, events := c.DrainUntilTerminated(t)
	var output strings.Builder
	for _, e := range events {
		output.WriteString(e.Output)
	}
	if exit != 0 || strings.Count(output.String(), "FILE FIXTURE") != 1 || strings.Count(output.String(), "TEST FIXTURE") != 2 || !strings.Contains(output.String(), "2 passed, 0 failed, 1 skipped") {
		t.Errorf("exit %d, output %q", exit, output.String())
	}
	c.Disconnect(t, false)
}

func TestDebugTestModeDeclaredCases(t *testing.T) {
	const cases = `__test_params__ = {"test_case": [{"name": "first"}]}
def test_case(case = None):
    print("CASE BODY")
    assert.eq(case, None)
def test_plain(value = 80):
    assert.eq(value, 80)
`
	for _, tc := range []struct {
		name, source, selected string
		exit                   int
		want                   string
	}{
		{"optional argument", cases, "test_case", 1, "FAIL test_case: parameterized cases"},
		{"unrelated default", cases, "test_plain", 0, "PASS test_plain"},
		{"skipped case", cases + `__test_meta__ = {"test_case": {"skip": True}}`, "", 0, "SKIP test_case"},
		{"invalid metadata", strings.Replace(cases, `[{"name": "first"}]`, "[]", 1), "", 1, "empty case list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeStarFile(t, dir, "sky.toml", "")
			prog := writeStarFile(t, dir, "a_test.star", tc.source)
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "mode": "test", "testName": tc.selected})
			c.ConfigurationDone(t)
			exit, events := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, event := range events {
				output.WriteString(event.Output)
			}
			if got := output.String(); exit != tc.exit || !strings.Contains(got, tc.want) || strings.Contains(got, "CASE BODY") {
				t.Errorf("exit %d, output %q, want exit %d containing %q without running a case", exit, got, tc.exit, tc.want)
			}
			c.Disconnect(t, false)
		})
	}
}

func TestDebugTrustedFixtureFailure(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", "")
	prog := writeStarFile(t, dir, "a_test.star", `__test_meta__ = {"test_a": {"xfail": True}, "test_b": {"xfail": True}, "test_case": {"xfail": True}}
__test_params__ = {"test_case": [{"name": "first"}]}
def setup(): print("SETUP")
def teardown(): print("TEARDOWN")
def fixture_bad(): fail("fixture error")
def test_a(bad): print("WRONG BODY")
def test_b(): fail("expected body failure")
def test_case(case = None): print("WRONG BODY")
`)
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	for _, invalid := range []map[string]any{
		{"program": prog, "mode": "run", "useTestFixtures": true},
		{"program": prog, "mode": "test", "UseTestFixtures": true},
		{"program": prog, "mode": "test", "useTestFixtures": false, "usetestfixtures": true},
	} {
		args, err := json.Marshal(invalid)
		if err != nil {
			t.Fatal(err)
		}
		seq := c.Send(t, &dap.LaunchRequest{Request: dap.Request{Command: "launch"}, Arguments: args})
		c.ExpectErrorFor(t, seq, "launch", true)
	}
	c.Launch(t, map[string]any{"program": prog, "mode": "test", "useTestFixtures": true})
	c.ConfigurationDone(t)
	exit, events := c.DrainUntilTerminated(t)
	var output strings.Builder
	for _, e := range events {
		output.WriteString(e.Output)
	}
	got := output.String()
	if exit != 1 || !strings.Contains(got, "FAIL test_a (fixture)") || !strings.Contains(got, "fixture error") || !strings.Contains(got, "XFAIL test_b") || !strings.Contains(got, "FAIL test_case: parameterized cases") || strings.Contains(got, "WRONG BODY") || strings.Count(got, "TEARDOWN") != 2 {
		t.Errorf("exit %d, output %q", exit, got)
	}
	c.Disconnect(t, false)
}

func TestDebugTrustedFixturePaths(t *testing.T) {
	for _, scenario := range []string{"mapped cwd and linked test", "linked conftest", "external unmarked test"} {
		t.Run(scenario, func(t *testing.T) {
			base := t.TempDir()
			project := filepath.Join(base, "suite")
			if err := os.Mkdir(project, 0o700); err != nil {
				t.Fatal(err)
			}
			prog := writeStarFile(t, base, "selected.star", "def test_a(x): assert.eq(x, 42)\n")
			client := filepath.Join(base, "client")
			args := map[string]any{"program": "selected.star", "cwd": client, "mode": "test", "useTestFixtures": true,
				"substitutePath": []map[string]string{{"from": client, "to": project}}}
			link := func(from, to string) {
				t.Helper()
				if err := os.Symlink(from, to); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			}
			want, code := "PASS test_a", 0
			switch scenario {
			case "mapped cwd and linked test":
				writeStarFile(t, base, "conftest.star", "fail('OUTSIDE EXECUTED')\n")
				writeStarFile(t, project, "conftest.star", "def fixture_x(): return 42\n")
				link(prog, filepath.Join(project, "selected.star"))
			case "linked conftest":
				link(prog, filepath.Join(project, "selected.star"))
				outside := writeStarFile(t, base, "outside.star", "fail('OUTSIDE EXECUTED')\n")
				link(outside, filepath.Join(project, "conftest.star"))
				want, code = "reading conftest", 1
			case "external unmarked test":
				writeStarFile(t, base, "conftest.star", "fail('OUTSIDE EXECUTED')\n")
				args["program"] = prog
				want, code = "set cwd to the test project", 1
			}
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, args)
			c.ConfigurationDone(t)
			exit, events := c.DrainUntilTerminated(t)
			var output strings.Builder
			for _, e := range events {
				output.WriteString(e.Output)
			}
			if got := output.String(); exit != code || !strings.Contains(got, want) || strings.Contains(got, "OUTSIDE EXECUTED") {
				t.Fatalf("exit %d, output %q", exit, got)
			}
			c.Disconnect(t, false)
		})
	}
}

func TestDebugTrustedFixtureTerminate(t *testing.T) {
	dir := t.TempDir()
	conftest := writeStarFile(t, dir, "conftest.star", "def fixture_value():\n    return 42\n")
	prog := writeStarFile(t, dir, "a_test.star", "def test_a(value): print('BODY RAN')\n")
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "cwd": dir, "mode": "test", "useTestFixtures": true})
	c.SetBreakpoints(t, conftest, dap.SourceBreakpoint{Line: 2})
	c.ConfigurationDone(t)
	daptest.ExpectType[*dap.BreakpointEvent](t, c)
	stop, _ := c.DrainUntilStopped(t)
	if f := c.StackTrace(t, stop.Body.ThreadId).Body.StackFrames[0]; f.Name != "fixture_value" {
		t.Fatalf("expected fixture frame, got %+v", f)
	}
	c.Send(t, &dap.TerminateRequest{Request: dap.Request{Command: "terminate"}})
	daptest.ExpectType[*dap.TerminateResponse](t, c)
	code, outputs := c.DrainUntilTerminated(t)
	if code != 1 || slices.ContainsFunc(outputs, func(o dap.OutputEventBody) bool { return strings.Contains(o.Output, "BODY RAN") }) {
		t.Fatalf("exit %d, output %+v", code, outputs)
	}
	c.Disconnect(t, false)
}
