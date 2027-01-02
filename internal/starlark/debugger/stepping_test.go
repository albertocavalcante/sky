package debugger_test

import (
	"strings"
	"testing"

	"github.com/google/go-dap"
)

func TestStepInOutOverAcrossLoad(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "helper.star", dedent(`
		def double(n):
		    out = n * 2
		    return out
	`))
	prog := writeStarFile(t, dir, "main.star", dedent(`
		load("helper.star", "double")
		a = 21
		b = double(a)
		c = double(b)
		d = c + 1
	`))

	c := startClient(t)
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
	frame := st.Body.StackFrames[0]
	if !strings.HasSuffix(frame.Source.Path, "helper.star") || frame.Line != 2 {
		t.Fatalf("StepIn landed at %+v, want helper.star:2", frame)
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
	frame = st.Body.StackFrames[0]
	if !strings.HasSuffix(frame.Source.Path, "main.star") || frame.Line != 4 {
		t.Fatalf("StepOut landed at %+v, want main.star:4", frame)
	}

	// Step OVER double(b) -> lands directly on main.star line 5 ("d = c + 1").
	c.Next(t, stopped.Body.ThreadId)
	stopped, _ = c.DrainUntilStopped(t)
	st = c.StackTrace(t, stopped.Body.ThreadId)
	frame = st.Body.StackFrames[0]
	if !strings.HasSuffix(frame.Source.Path, "main.star") || frame.Line != 5 {
		t.Fatalf("Next over call landed at %+v, want main.star:5", frame)
	}
	if evC := c.Evaluate(t, "c", frame.Id, "repl"); evC.Body.Result != "84" {
		t.Fatalf("eval(c) = %q, want 84", evC.Body.Result)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}

func TestContinueImmediatePauseStress(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "spin.star", dedent(`
		n = 0
		while True:
		    n += 1
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":     prog,
		"stopOnEntry": true,
	})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "entry" {
		t.Fatalf("expected initial entry stop, got %q", stopped.Body.Reason)
	}

	for iter := range 10 {
		c.Continue(t, stopped.Body.ThreadId)
		pauseSeq := c.Send(t, &dap.PauseRequest{
			Request: dap.Request{Command: "pause"},
		})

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

	terminateSession(t, c)
	c.Disconnect(t, false)
}
