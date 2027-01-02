package debugger_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/sky/internal/starlark/debugger"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-dap"
)

func TestDebugTestStubs(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "first.star", dedent(`
		def provider(name):
		    return stub.record(name, fields = ['text'])
	`))
	writeStarFile(t, dir, "second.star", dedent(`
		Greeting = provider('Greeting')
		unused = stub.value('unused', type = 'host')
	`))
	helper := writeStarFile(t, dir, "helper.bzl", dedent(`
		def greet(name):
		    return Greeting(text = 'Hi ' + name)
	`))
	prog := writeStarFile(t, dir, "greet_test.star", dedent(`
		load(":helper.bzl", "greet")

		def test_greeting():
		    assert.eq(greet("Al").text, "Hi Al")
		    assert.eq(type(provider), "builtin_function_or_method")

		def test_other():
		    fail("not selected")
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":  prog,
		"cwd":      dir,
		"mode":     "test",
		"testName": "test_greeting",
		"stubs":    []string{"first.star", "second.star"},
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
	prog := writeStarFile(t, dir, "host_test.star", dedent(`
		def test_branch():
		    if unavailable:
		        pass
		    breakpoint()

		def test_next():
		    assert.eq(type(unavailable), "host")
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program": prog,
		"mode":    "test",
		"stubs":   []string{stubs},
	})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
	c.Evaluate(t, "unavailable", frame.Id, "repl")

	c.Continue(t, stopped.Body.ThreadId)
	code, outputs := c.DrainUntilTerminated(t)
	log := joinOutputs(outputs)
	if code != 1 || !strings.Contains(log, "FAIL test_branch: host stub rule") || !strings.Contains(log, "PASS test_next") {
		t.Fatalf("exit %d: %s", code, log)
	}
	c.Disconnect(t, false)
}

func TestDebugStubInputs(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "main.star", dedent(`
		def test_run():
		    pass
	`))
	stubs := writeStarFile(t, dir, "bad.star", "fail('broken stub')\n")

	c := startClient(t)
	invalidCases := []struct {
		mode string
		path string
	}{
		{mode: "run", path: stubs},
		{mode: "test", path: dir},
		{mode: "test", path: stubs + ".missing"},
	}
	for _, tc := range invalidCases {
		expectLaunchError(t, c, debugger.LaunchArgs{
			Program: prog,
			Mode:    tc.mode,
			Stubs:   []string{tc.path},
		})
	}

	c.Launch(t, map[string]any{
		"program":  prog,
		"testName": "test_run",
		"stubs":    []string{stubs},
	})
	c.ConfigurationDone(t)

	code, outputs := c.DrainUntilTerminated(t)
	if code != 1 || len(outputs) == 0 || !strings.Contains(outputs[0].Output, "broken stub") {
		t.Fatalf("bad stub exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugTestPreludes(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "stub.star", dedent(`
		def host():
		    return 7
	`))
	writeStarFile(t, dir, "shared.bzl", dedent(`
		def shared():
		    return host()
	`))
	writeStarFile(t, dir, "first.star", dedent(`
		load(':shared.bzl', 'shared')
		shared_fn = shared
		value = 'first'
		original = value
	`))
	writeStarFile(t, dir, "second.star", dedent(`
		value = 'second'
		from_prelude = shared_fn
		stub_result = host()
	`))
	prog := writeStarFile(t, dir, "main_test.star", dedent(`
		load(":shared.bzl", "shared")
		def test_prelude():
		    assert.eq(original, "first")
		    assert.eq(value, "second")
		    assert.eq(from_prelude, shared)
		    assert.eq(shared(), 7)
		    assert.eq(stub_result, 7)
	`))

	code, outputs := runSession(t, map[string]any{
		"program":  prog,
		"cwd":      dir,
		"mode":     "test",
		"noDebug":  true,
		"preludes": []string{"first.star", "second.star"},
		"stubs":    []string{"stub.star"},
	})
	if code != 0 {
		t.Fatalf("prelude test exit %d: %+v", code, outputs)
	}
}

func TestDebugTestPreludeFailures(t *testing.T) {
	tests := []struct {
		name    string
		prelude string
		helper  string
		test    string
		want    string
	}{
		{
			name:    "isolation",
			prelude: "secret = 42\n",
			helper:  "result = secret\n",
			test: dedent(`
				load(':helper.bzl', 'result')
				def test_run():
				    pass
			`),
			want: "undefined: secret",
		},
		{
			name:    "frozen",
			prelude: "items = []\n",
			helper:  "unused = 0\n",
			test: dedent(`
				def test_run():
				    items.append(1)
			`),
			want: "frozen",
		},
		{
			name:    "placeholder",
			prelude: "result = bool(host)\n",
			helper:  "unused = 0\n",
			test: dedent(`
				def test_run():
				    pass
			`),
			want: "host stub rule",
		},
		{
			name:    "execution",
			prelude: "fail('prelude failed')\n",
			helper:  "unused = 0\n",
			test: dedent(`
				def test_run():
				    pass
			`),
			want: "prelude failed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeStarFile(t, dir, "prelude.star", tc.prelude)
			writeStarFile(t, dir, "stub.star", "host = stub.value('rule', type = 'host')\n")
			writeStarFile(t, dir, "helper.bzl", tc.helper)
			prog := writeStarFile(t, dir, "main_test.star", tc.test)

			code, outputs := runSession(t, map[string]any{
				"program":  prog,
				"cwd":      dir,
				"mode":     "test",
				"noDebug":  true,
				"stubs":    []string{"stub.star"},
				"preludes": []string{"prelude.star"},
			})
			got := joinOutputs(outputs)
			if code != 1 || !strings.Contains(got, tc.want) {
				t.Fatalf("exit %d, output %q; want failure containing %q", code, got, tc.want)
			}
		})
	}
}

func TestDebugPreludeBreakpoint(t *testing.T) {
	dir := t.TempDir()
	prelude := writeStarFile(t, dir, "prelude.star", dedent(`
		def helper():
		    return 42
	`))
	prog := writeStarFile(t, dir, "main_test.star", dedent(`
		def test_run():
		    assert.eq(helper(), 42)
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":  prog,
		"cwd":      dir,
		"mode":     "test",
		"preludes": []string{"prelude.star"},
	})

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
	prog := writeStarFile(t, dir, "main_test.star", dedent(`
		def test_run():
		    fail('must not run')
	`))
	prelude := writeStarFile(t, dir, "setup.star", "breakpoint()\n")

	c := startClient(t)
	invalidCases := []struct {
		mode string
		path string
	}{
		{mode: "run", path: prelude},
		{mode: "test", path: dir},
		{mode: "test", path: prelude + ".missing"},
	}
	for _, tc := range invalidCases {
		expectLaunchError(t, c, debugger.LaunchArgs{
			Program:  prog,
			Mode:     tc.mode,
			Preludes: []string{tc.path},
		})
	}

	c.Launch(t, map[string]any{
		"program":  prog,
		"testName": "test_run",
		"preludes": []string{prelude},
	})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
	if frame.Source == nil || filepath.Base(frame.Source.Path) != "setup.star" {
		t.Fatalf("expected prelude frame, got %+v", frame)
	}

	code, outputs := terminateSession(t, c)
	if code != 1 || len(outputs) != 0 {
		t.Fatalf("termination exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestPreloadedPreludeBreakpoints(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "first.star", "load(':second.star', 'item')\n")
	second := writeStarFile(t, dir, "second.star", dedent(`
		item = 1
		next_item = 2
	`))
	prog := writeStarFile(t, dir, "main_test.star", dedent(`
		def test_run():
		    assert.eq(next_item, 2)
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":  prog,
		"cwd":      dir,
		"mode":     "test",
		"preludes": []string{"first.star", "second.star"},
	})
	c.SetBreakpoints(
		t,
		second,
		dap.SourceBreakpoint{Line: 1},
		dap.SourceBreakpoint{Line: 2, HitCondition: "== 2"},
	)
	c.ConfigurationDone(t)

	for range 2 {
		if ev := daptest.ExpectType[*dap.BreakpointEvent](t, c); !ev.Body.Breakpoint.Verified {
			t.Fatalf("not verified: %+v", ev)
		}
	}

	// Line 1 runs first via load(), then at explicit initialization. Line
	// 2 should stop only on the second execution, with its hit count intact.
	wantLines := []int{1, 1, 2}
	gotLines := make([]int, 0, len(wantLines))
	for range wantLines {
		stopped, _ := c.DrainUntilStopped(t)
		frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
		gotLines = append(gotLines, frame.Line)
		c.Continue(t, stopped.Body.ThreadId)
	}
	if diff := cmp.Diff(wantLines, gotLines); diff != "" {
		t.Fatalf("stopped lines mismatch (-want +got):\n%s", diff)
	}

	code, outputs := c.DrainUntilTerminated(t)
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}
