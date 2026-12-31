package debugger_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/sky/internal/starlark/debugger"
	"github.com/google/go-dap"
)

// Each program stops at the line that ends in "# stop". want is the value of x in
// the named frame, as the program itself sees it at that point.
func TestEvaluateUsesTheVariableInScope(t *testing.T) {
	const helper = "def stop(v):\n    return v # stop\n\n"
	tests := []struct {
		name, src, frame, want string
	}{
		{"before a comprehension", `
def f(x):
    y = 1 # stop
    return [x for x in [1, 2]]
f("param")
`, "f", `"param"`},
		{"after a comprehension", `
def f(x):
    r = [x for x in [1, 2]]
    return r # stop
f("param")
`, "f", `"param"`},
		{"statement starts with a comprehension", `
def f(x):
    [x for x in [1, 2]] # stop
f("param")
`, "f", `"param"`},
		{"in the body", helper + `
def f(x):
    return [stop(x) for x in [1, 2]]
f("param")
`, "f", "1"},
		{"in a condition", helper + `
def f(x):
    return [x for x in [1, 2] if stop(x)]
f("param")
`, "f", "1"},
		{"in the first operand", helper + `
def f(x):
    return [x for x in stop([x])]
f("param")
`, "f", `"param"`},
		{"in a later operand", helper + `
def f(x):
    return [y for x in [1, 2] for y in stop([x])]
f("param")
`, "f", "1"},
		{"in a nested comprehension", helper + `
def f(x):
    return [[stop(x) for x in [x + 10]] for x in [1, 2]]
f("param")
`, "f", "11"},
		{"function variable assigned later", helper + `
def f():
    r = [stop(x) for x in [1, 2]]
    x = "later"
    return r, x
f()
`, "f", "1"},
		{"tuple of variables in a dict", helper + `
def f(x):
    return {k: stop(x) for (k, x) in [("a", 1)]}
f("param")
`, "f", "1"},
		{"global after a comprehension at top level", `
x = "global"
r = [x for x in [1, 2]]
y = 1 # stop
`, "<toplevel>", `"global"`},
		{"captured variable", `
def f(x):
    def g():
        r = [x for x in [1, 2]], x
        return r # stop
    return g()
f("param")
`, "g", `"param"`},
		{"breakpoint() in the body", `
def f(x):
    return [breakpoint() for x in [1]] # stop
f("param")
`, "f", "1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			line := strings.Count(tt.src[:strings.Index(tt.src, "# stop")], "\n") + 1
			prog := writeStarFile(t, t.TempDir(), "main.star", tt.src)
			c := daptest.StartPipe(t, debugger.NewAdapter())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog})
			if !strings.Contains(tt.src, "breakpoint()") {
				c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: line})
			}
			c.ConfigurationDone(t)
			stopped, _ := c.DrainUntilStopped(t)

			for _, frame := range c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames {
				if frame.Name != tt.frame {
					continue
				}
				if got := c.Evaluate(t, "x", frame.Id, "repl").Body.Result; got != tt.want {
					t.Errorf("x = %s, want %s", got, tt.want)
				}
				var listed []string
				for _, scope := range c.Scopes(t, frame.Id).Body.Scopes {
					if scope.Name != "Locals" {
						continue
					}
					vars := c.Variables(t, scope.VariablesReference, 0, 0).Body.Variables
					if scope.NamedVariables < len(vars) {
						t.Errorf("the Locals scope announces %d variables and has %d", scope.NamedVariables, len(vars))
					}
					for _, v := range vars {
						if v.Name == "x" {
							listed = append(listed, v.Value)
						}
					}
				}
				isLocal := tt.frame == "f"
				if isLocal && (len(listed) != 1 || listed[0] != tt.want) || !isLocal && len(listed) != 0 {
					t.Errorf("the Locals scope lists x as %v, want %s", listed, tt.want)
				}
				return
			}
			t.Fatalf("no frame %q", tt.frame)
		})
	}
}

// Conditions and logpoints read the same variables.
func TestConditionsAndLogpointsUseTheVariableInScope(t *testing.T) {
	const src = `
def f(x):
    r = [x for x in [1, 2]]
    r = r + [3]
    return r
f("param")
`
	prog := writeStarFile(t, t.TempDir(), "main.star", src)
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})
	c.SetBreakpoints(t, prog,
		dap.SourceBreakpoint{Line: 4, LogMessage: "x is {x}"},
		dap.SourceBreakpoint{Line: 4, Condition: `x == "param"`})
	c.ConfigurationDone(t)
	stopped, output := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "breakpoint" {
		t.Errorf("stopped for %q, want breakpoint", stopped.Body.Reason)
	}
	if text := fmt.Sprint(output); !strings.Contains(text, "x is param") {
		t.Errorf("output = %s, want x is param", text)
	}
}

// Package tester compiles stub files, not the debugger.
func TestEvaluateInAStubUsesTheVariableInScope(t *testing.T) {
	dir := t.TempDir()
	// The debugger must not trip over a byte order mark either.
	stubs := writeStarFile(t, dir, "host.star", "\ufeffdef apply(f, x):\n    return [f(x) for x in [1]]\n")
	prog := writeStarFile(t, dir, "a_test.star", `
def stop(v):
    return v
def test_a():
    apply(stop, "param")
`)
	c := daptest.StartPipe(t, debugger.NewAdapter())
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog, "mode": "test", "stubs": []string{stubs}})
	c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 3})
	c.ConfigurationDone(t)
	var stopped *dap.StoppedEvent
	for stopped == nil { // skip the event for the breakpoint, which is verified late
		stopped, _ = c.ReadMessage(t).(*dap.StoppedEvent)
	}
	for _, frame := range c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames {
		if frame.Name == "apply" {
			if got := c.Evaluate(t, "x", frame.Id, "repl").Body.Result; got != "1" {
				t.Errorf("x = %s, want 1", got)
			}
			return
		}
	}
	t.Fatal("no frame apply")
}
