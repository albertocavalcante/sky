package debugger_test

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-dap"
)

func TestBreakpointSafetyHoverGuardShadowingAndTerminate(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "safety.star", dedent(`
		x = 'global_x'
		def nested_bp():
		    breakpoint()
		    return 99
		def spin():
		    while True:
		        pass
		def inspect():
		    items = [10, 20, 30, 40]
		    cfg = struct(name='sky', count=4)
		    breakpoint()
		    x = 'local_x'
		    return x
		inspect()
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{"program": prog})

	// Repeated launch must be rejected.
	expectLaunchError(t, c, map[string]any{"program": prog})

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
	gotPaged := make([]string, len(paged.Body.Variables))
	for i, v := range paged.Body.Variables {
		gotPaged[i] = v.Value
	}
	wantPaged := []string{"20", "30"}
	if diff := cmp.Diff(wantPaged, gotPaged); diff != "" {
		t.Fatalf("paged items mismatch (-want +got):\n%s\nvariables: %+v", diff, paged.Body.Variables)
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
	pauseSeq := c.Send(t, &dap.PauseRequest{
		Request: dap.Request{Command: "pause"},
	})
	pauseResp := daptest.ExpectType[*dap.PauseResponse](t, c)
	if pauseResp.RequestSeq != pauseSeq {
		t.Fatalf("Pause RequestSeq = %d, want %d", pauseResp.RequestSeq, pauseSeq)
	}

	// Explicit Terminate while paused must emit Exited + Terminated cleanly!
	exitCode, _ := terminateSession(t, c)
	if exitCode != 1 {
		t.Fatalf("Terminate exitCode = %d, want 1", exitCode)
	}
	c.Disconnect(t, false)
}

func TestExponentialDAGPreviewAndCapturedLocalSafety(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "edge.star", dedent(`
		x = 'outer_global'
		later = 'outer_later'
		def outer():
		    dag = [1]
		    for _ in range(30):
		        dag = [dag, dag]
		    x = 42
		    breakpoint()
		    later = 'inner_later'
		    g = lambda: (x, later)
		    y = g()
		    return y
		outer()
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{"program": prog})

	// Conditional breakpoints on captured local `x`: line 9 (`x == 99`) must be
	// skipped, while line 11 (`x == 42`) must stop cleanly with no error output.
	c.SetBreakpoints(
		t,
		prog,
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
	prog := writeStarFile(t, t.TempDir(), "captured.star", dedent(`
		x = 'outer_global'
		def outer(p):
		    def g(ready):
		        y = 'inner'
		        def h():
		            return y
		        breakpoint()
		        if ready:
		            return x, p, h()
		    breakpoint()
		    g(False)
		    x = 42
		    breakpoint()
		    g(True)
		outer('arg')
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{"program": prog})
	c.ConfigurationDone(t)

	// want maps a name to its displayed value; "" means not assigned yet.
	stops := []struct {
		where string
		want  map[string]map[string]string // scope -> name -> value
	}{
		{
			where: "outer, unassigned",
			want: map[string]map[string]string{
				"Locals": {"p": `"arg"`, "x": ""},
			},
		},
		{
			where: "nested, unassigned",
			want: map[string]map[string]string{
				"Locals":    {"y": `"inner"`},
				"Free Vars": {"p": `"arg"`, "x": ""},
			},
		},
		{
			where: "outer, assigned",
			want: map[string]map[string]string{
				"Locals": {"p": `"arg"`, "x": "42"},
			},
		},
		{
			where: "nested, assigned",
			want: map[string]map[string]string{
				"Locals":    {"y": `"inner"`},
				"Free Vars": {"p": `"arg"`, "x": "42"},
			},
		},
	}

	for _, stop := range stops {
		stopped, _ := c.DrainUntilStopped(t)
		st := c.StackTrace(t, stopped.Body.ThreadId)
		frameID := st.Body.StackFrames[0].Id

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
						continue
					}
					if res := c.Evaluate(t, name, frameID, evalContext).Body.Result; res != want {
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
