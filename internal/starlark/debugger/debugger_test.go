package debugger_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/sky/internal/starlark/debugger"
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

	// Place breakpoint on comment line 1 -> must snap to line 3 ("x = 10"),
	// and line 99 -> must be unverified.
	bpResp := c.SetBreakpoints(t, prog,
		dap.SourceBreakpoint{Line: 1},
		dap.SourceBreakpoint{Line: 99},
	)
	if len(bpResp.Body.Breakpoints) != 2 {
		t.Fatalf("got %d breakpoints, want 2", len(bpResp.Body.Breakpoints))
	}
	if !bpResp.Body.Breakpoints[0].Verified || bpResp.Body.Breakpoints[0].Line != 3 {
		t.Fatalf("bp[0] = %+v, want verified at line 3", bpResp.Body.Breakpoints[0])
	}
	if bpResp.Body.Breakpoints[1].Verified {
		t.Fatalf("bp[1] = %+v, want unverified", bpResp.Body.Breakpoints[1])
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
	helper := writeStarFile(t, dir, "helper.star", strings.Join([]string{
		"def double(n):",
		"    out = n * 2",
		"    return out",
		"",
	}, "\n"))
	prog := writeStarFile(t, dir, "main.star", strings.Join([]string{
		`load("helper.star", "double")`,
		"a = 21",
		"b = double(a)",
		"c = b + 1",
		"",
	}, "\n"))
	_ = helper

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
	ev0 := c.Evaluate(t, "n", st.Body.StackFrames[0].Id, "repl")
	if ev0.Body.Result != "21" {
		t.Fatalf("frame 0 eval(n) = %q, want 21", ev0.Body.Result)
	}
	ev1 := c.Evaluate(t, "a", st.Body.StackFrames[1].Id, "repl")
	if ev1.Body.Result != "21" {
		t.Fatalf("frame 1 eval(a) = %q, want 21", ev1.Body.Result)
	}

	// Hover miss must return ShowUser=false.
	c.EvaluateError(t, "does_not_exist", st.Body.StackFrames[0].Id, "hover", false)

	// Step out back to main.star line 4 ("c = b + 1").
	c.StepOut(t, stopped.Body.ThreadId)
	stopped, _ = c.DrainUntilStopped(t)
	st = c.StackTrace(t, stopped.Body.ThreadId)
	if !strings.HasSuffix(st.Body.StackFrames[0].Source.Path, "main.star") || st.Body.StackFrames[0].Line != 4 {
		t.Fatalf("StepOut landed at %+v, want main.star:4", st.Body.StackFrames[0])
	}

	evB := c.Evaluate(t, "b", st.Body.StackFrames[0].Id, "repl")
	if evB.Body.Result != "42" {
		t.Fatalf("eval(b) = %q, want 42", evB.Body.Result)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}

func TestConditionalHitCountAndLogpoints(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "loop.star", strings.Join([]string{
		"total = 0",
		"for i in range(6):",
		"    total += i",
		"    tag = 'v' + str(i)",
		"",
	}, "\n"))

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})

	// Line 3: logpoint every iteration (no pause).
	// Line 4: conditional breakpoint only when i >= 2 AND 2nd matching hit (i == 3).
	c.SetBreakpoints(t, prog,
		dap.SourceBreakpoint{Line: 3, LogMessage: "iter={i}"},
		dap.SourceBreakpoint{Line: 4, Condition: "i >= 2", HitCondition: "== 2"},
	)
	c.ConfigurationDone(t)

	stopped, outputs := c.DrainUntilStopped(t)
	st := c.StackTrace(t, stopped.Body.ThreadId)
	if st.Body.StackFrames[0].Line != 4 {
		t.Fatalf("stopped at line %d, want 4", st.Body.StackFrames[0].Line)
	}
	evI := c.Evaluate(t, "i", st.Body.StackFrames[0].Id, "repl")
	if evI.Body.Result != "3" {
		t.Fatalf("conditional+hitCount stopped at i=%s, want 3", evI.Body.Result)
	}

	var logBuf strings.Builder
	for _, o := range outputs {
		if o.Category == "console" {
			logBuf.WriteString(o.Output)
		}
	}
	for _, want := range []string{"iter=0", "iter=1", "iter=2", "iter=3"} {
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

func TestBreakpointBuiltinVariablesAndConsoleCommands(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "vars.star", strings.Join([]string{
		"def inspect():",
		"    items = [10, 20, 30, 40]",
		"    cfg = struct(name='sky', count=4)",
		"    breakpoint()",
		"    return len(items)",
		"inspect()",
		"",
	}, "\n"))

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "breakpoint" {
		t.Fatalf("reason = %q, want breakpoint", stopped.Body.Reason)
	}

	st := c.StackTrace(t, stopped.Body.ThreadId)
	if st.Body.StackFrames[0].Name != "inspect" || st.Body.StackFrames[0].Line != 4 {
		t.Fatalf("breakpoint() top frame = %+v, want inspect:4", st.Body.StackFrames[0])
	}

	// Expand Locals -> find items & cfg -> page items[1:3].
	scopes := c.Scopes(t, st.Body.StackFrames[0].Id)
	if len(scopes.Body.Scopes) == 0 || scopes.Body.Scopes[0].Name != "Locals" {
		t.Fatalf("unexpected scopes: %+v", scopes.Body.Scopes)
	}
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
	if itemsRef == 0 || cfgRef == 0 {
		t.Fatalf("expected non-zero variable refs for items/cfg: %+v", locals.Body.Variables)
	}

	paged := c.Variables(t, itemsRef, 1, 2)
	if len(paged.Body.Variables) != 2 || paged.Body.Variables[0].Value != "20" || paged.Body.Variables[1].Value != "30" {
		t.Fatalf("paged items[1:3] = %+v, want [20, 30]", paged.Body.Variables)
	}

	cfgFields := c.Variables(t, cfgRef, 0, 0)
	if len(cfgFields.Body.Variables) != 2 {
		t.Fatalf("cfg struct fields = %+v, want 2 fields", cfgFields.Body.Variables)
	}

	// Debug Console :sky meta-commands.
	srcOut := c.Evaluate(t, ":sky sources", st.Body.StackFrames[0].Id, "repl")
	if !strings.Contains(srcOut.Body.Result, "vars.star") {
		t.Fatalf(":sky sources = %q, want vars.star", srcOut.Body.Result)
	}
	stepsOut := c.Evaluate(t, ":sky steps", st.Body.StackFrames[0].Id, "repl")
	if stepsOut.Body.Result == "" || stepsOut.Body.Result == "0" {
		t.Fatalf(":sky steps = %q, want non-zero", stepsOut.Body.Result)
	}

	// Disconnect while paused must terminate cleanly with zero races.
	c.Disconnect(t, true)
}

func TestStopOnEntry(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "entry.star", "x = 1\ny = 2\n")

	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "stopOnEntry": true})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "entry" {
		t.Fatalf("reason = %q, want entry", stopped.Body.Reason)
	}
	st := c.StackTrace(t, stopped.Body.ThreadId)
	if st.Body.StackFrames[0].Line != 1 {
		t.Fatalf("stopOnEntry line = %d, want 1", st.Body.StackFrames[0].Line)
	}
	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}
