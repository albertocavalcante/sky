package debugger_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/tester"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-dap"
)

func TestDebugTestModeSingleAndFailingTests(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "math_test.star", dedent(`
		log = []
		def setup():
		    print('setup', len(log))
		def teardown():
		    print('teardown')
		def test_add():
		    res = 2 + 2
		    assert.eq(res, 4)
		def test_fail():
		    assert.eq(1, 2)
	`))

	// 1. Debug a single test (test_add) with a breakpoint inside it.
	c := startClient(t)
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
	if stdout := joinOutputCategory(outputs, "stdout"); !strings.Contains(stdout, "PASS test_add") {
		t.Fatalf("stdout = %q, want PASS test_add", stdout)
	}
	c.Disconnect(t, false)

	// 2. Run all tests in mode="test": test_add passes, test_fail fails -> exitCode 1.
	exitCode2, outputs2 := runSession(t, map[string]any{
		"program": prog,
		"mode":    "test",
	})
	if exitCode2 != 1 {
		t.Fatalf("all-tests exitCode = %d, want 1", exitCode2)
	}

	allOut := joinOutputCategory(outputs2, "stdout")
	allErr := joinOutputCategory(outputs2, "stderr")
	if !strings.Contains(allOut, "PASS test_add") || !strings.Contains(allOut, "1 passed, 1 failed") {
		t.Fatalf("unexpected stdout: %q", allOut)
	}
	if !strings.Contains(allErr, "FAIL test_fail") {
		t.Fatalf("unexpected stderr: %q", allErr)
	}
}

// Test mode must not pass a file that skytest refuses or fails, and must run the same
// functions.
func TestDebugTestModeMatchesSkytest(t *testing.T) {
	tests := []struct {
		name string
		src  string
		exit int
		want string // in the output
		not  string // not in the output
	}{
		{
			name: "globals are frozen",
			src: dedent(`
				calls = []
				def setup():
				    calls.clear()
				def test_a():
				    calls.append(1)
			`),
			exit: 1,
			want: "cannot clear frozen list",
			not:  "PASS",
		},
		{
			name: "top-level loop",
			src: dedent(`
				for x in [1]:
				    pass
				def test_a():
				    pass
			`),
			exit: 1,
			want: "for loop not within a function",
			not:  "PASS",
		},
		{
			name: "global assigned twice",
			src: dedent(`
				x = 1
				x = 2
				def test_a():
				    pass
			`),
			exit: 1,
			want: "cannot reassign global x",
			not:  "PASS",
		},
		{
			name: "while loop",
			src: dedent(`
				def test_a():
				    while False:
				        pass
			`),
			exit: 1,
			want: "does not support while loops",
			not:  "PASS",
		},
		{
			name: "loaded setup and test",
			src: dedent(`
				load('lib.star', 'setup', 'test_shared')
				def test_a():
				    setup
			`),
			exit: 0,
			want: "PASS test_a",
			not:  "shared",
		},
		{
			name: "loaded name is not exported",
			src: dedent(`
				load('middle.star', 'helper')
				def test_a():
				    pass
			`),
			exit: 1,
			want: "helper",
			not:  "PASS",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeStarFile(t, dir, "lib.star", dedent(`
				def setup():
				    print('shared setup')
				def test_shared():
				    print('shared test')
				def helper():
				    pass
			`))
			writeStarFile(t, dir, "middle.star", "load('lib.star', 'helper')\n")
			prog := writeStarFile(t, dir, "a_test.star", tc.src)

			result, err := tester.New(tester.DefaultOptions()).RunFile(prog, []byte(tc.src))
			if failed := err != nil || result.HasFailures(); failed != (tc.exit != 0) {
				t.Errorf("skytest failed = %v (%v), want exit %d", failed, err, tc.exit)
			}

			exit, events := runSession(t, map[string]any{
				"program": prog,
				"mode":    "test",
			})
			got := joinOutputs(events)
			if exit != tc.exit || !strings.Contains(got, tc.want) || strings.Contains(got, tc.not) {
				t.Errorf("exit %d, output %q; want exit %d with %q and without %q", exit, got, tc.exit, tc.want, tc.not)
			}
		})
	}
}

// Snapshots created in either runner belong to the same file and test function.
func TestDebugTestModeSnapshotsMatchSkytest(t *testing.T) {
	dir := t.TempDir()
	first := dedent(`
		def test_a():
		    assert.snapshot("original", "shared")
	`)
	second := dedent(`
		def test_b():
		    assert.snapshot("other", "shared")
	`)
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

		exit, events := runSession(t, map[string]any{
			"program":  prog,
			"mode":     "test",
			"testName": name,
		})
		got := joinOutputs(events)
		if exit != exitWant || !strings.Contains(got, message) {
			t.Errorf("debug %s: exit %d, output %q; want %d and %q", name, exit, got, exitWant, message)
		}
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

// The skip and xfail marks must give the same result as in skytest.
func TestDebugTestModeHonoursTestMeta(t *testing.T) {
	skip := dedent(`
		__test_meta__ = {'test_a': {'skip': 'later'}}
		def test_a():
		    fail('ran')
	`)
	xfail := "__test_meta__ = {'test_a': {'xfail': 'bug 1'}}\n"

	tests := []struct {
		name string
		src  string
		only string // testName
		exit int
		want string // all output, or how it starts if the exit code is 1
	}{
		{
			name: "skip",
			src: skip + dedent(`
				def test_b():
				    pass
			`),
			exit: 0,
			want: "SKIP test_a: later\nPASS test_b\n1 passed, 0 failed, 1 skipped\n",
		},
		{
			name: "skip with a fixture",
			src: dedent(`
				__test_meta__ = {'test_a': {'skip': True}}
				def test_a(x):
				    pass
			`),
			exit: 0,
			want: "SKIP test_a\n",
		},
		{
			name: "skipped test by name",
			src:  skip,
			only: "test_a",
			exit: 1,
			want: "skytest skips test_a: later\nFAIL test_a:",
		},
		{
			name: "xfail",
			src: xfail + dedent(`
				def test_a():
				    fail('known')
			`),
			exit: 0,
			want: "XFAIL test_a: bug 1\n",
		},
		{
			name: "xfail by name",
			src: xfail + dedent(`
				def test_a():
				    fail('known')
			`),
			only: "test_a",
			exit: 0,
			want: "XFAIL test_a: bug 1\n",
		},
		{
			name: "xfail that passes",
			src: xfail + dedent(`
				def test_a():
				    pass
			`),
			exit: 1,
			want: "XPASS test_a: bug 1\n",
		},
		{
			name: "xfail with a failing setup",
			src: xfail + dedent(`
				def setup():
				    fail('s')
				def test_a():
				    fail('known')
			`),
			exit: 1,
			want: "FAIL test_a (setup):",
		},
		{
			name: "xfail with a failing teardown",
			src: xfail + dedent(`
				def teardown():
				    fail('t')
				def test_a():
				    fail('known')
			`),
			exit: 1,
			want: "FAIL test_a:",
		},
		{
			name: "unknown test",
			src: dedent(`
				__test_meta__ = {'test_x': {'skip': True}}
				def test_a():
				    pass
			`),
			exit: 1,
			want: "FAIL: __test_meta__: unknown test",
		},
		{
			name: "markers only",
			src: dedent(`
				__test_meta__ = {'test_a': {'markers': ['slow']}}
				def test_a():
				    pass
			`),
			exit: 0,
			want: "PASS test_a\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prog := writeStarFile(t, t.TempDir(), "a_test.star", tc.src)
			if tc.only == "" {
				result, err := tester.New(tester.DefaultOptions()).RunFile(prog, []byte(tc.src))
				if failed := err != nil || result.HasFailures(); failed != (tc.exit != 0) {
					t.Errorf("skytest failed = %v (%v), want exit %d", failed, err, tc.exit)
				}
			}

			exit, events := runSession(t, map[string]any{
				"program":  prog,
				"mode":     "test",
				"testName": tc.only,
			})
			got := joinOutputs(events)
			if exit != tc.exit {
				t.Errorf("exit %d, want %d (output %q)", exit, tc.exit, got)
			}
			if exit == 0 {
				if diff := cmp.Diff(tc.want, got); diff != "" {
					t.Errorf("output mismatch (-want +got):\n%s", diff)
				}
			} else if !strings.HasPrefix(got, tc.want) {
				t.Errorf("output %q does not start with %q", got, tc.want)
			}
		})
	}
}

// Using a placeholder is an error of the test setup, so an xfail mark does not expect it.
func TestDebugTestModeXFailDoesNotCoverStubs(t *testing.T) {
	dir := t.TempDir()
	stubs := writeStarFile(t, dir, "host.star", "unavailable = stub.value('rule', type = 'host')\n")
	prog := writeStarFile(t, dir, "a_test.star", dedent(`
		__test_meta__ = {'test_a': {'xfail': True}}
		def test_a():
		    unavailable()
	`))

	exit, events := runSession(t, map[string]any{
		"program": prog,
		"mode":    "test",
		"stubs":   []string{stubs},
	})
	if exit != 1 || len(events) == 0 || !strings.HasPrefix(events[0].Output, "FAIL test_a:") {
		t.Errorf("exit %d, output %+v; want exit 1 with FAIL test_a", exit, events)
	}
}

// Loaded names stay visible in the debugger, and a test can still use recursion if the
// launch request allows it.
func TestDebugTestModeInspectsLoadedNames(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "lib.star", "limit = 7\n")
	prog := writeStarFile(t, dir, "a_test.star", dedent(`
		load('lib.star', 'limit')
		def down(n):
		    return n and down(n - 1)
		def test_a():
		    x = down(3)
		    pass
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":   prog,
		"mode":      "test",
		"recursion": true,
	})
	c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 6})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	st := c.StackTrace(t, stopped.Body.ThreadId)
	frame := st.Body.StackFrames[0].Id

	wantEval := map[string]string{
		"limit":            "7",
		"x":                "0",
		"len(set([1, 1]))": "1",
	}
	for expr, want := range wantEval {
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
	prog := writeStarFile(t, dir, "edge_test.star", dedent(`
		def setup():
		    pass
		def teardown():
		    fail('teardown_boom')
		def test_both_fail():
		    assert.eq(1, 2)
		def test_needs_param(ctx):
		    pass
	`))

	// 1. Conflicting mode="run" with non-empty testName must be rejected at Launch.
	c1 := startClient(t)
	expectLaunchError(t, c1, map[string]any{
		"program":  prog,
		"mode":     "run",
		"testName": "test_both_fail",
	})
	c1.Disconnect(t, false)

	// 2. Named test selection rejects non-test_* names such as "setup" at Launch before running module code.
	c2 := startClient(t)
	expectLaunchError(t, c2, map[string]any{
		"program":  prog,
		"mode":     "test",
		"testName": "setup",
	})
	c2.Disconnect(t, false)

	// 3. Running all tests reports BOTH test body AND teardown failures plus parameterized-test diagnostic.
	exit3, out3 := runSession(t, map[string]any{
		"program": prog,
		"mode":    "test",
	})
	if exit3 != 1 {
		t.Fatalf("dual-failure exitCode = %d, want 1", exit3)
	}

	err3 := joinOutputCategory(out3, "stderr")
	std3 := joinOutputCategory(out3, "stdout")
	wantStderr := []string{
		"FAIL test_both_fail:",
		"FAIL test_both_fail (teardown):",
		"teardown_boom",
		"FAIL test_needs_param: parameterized/fixture tests",
	}
	for _, want := range wantStderr {
		if !strings.Contains(err3, want) {
			t.Fatalf("stderr %q missing %q", err3, want)
		}
	}
	if !strings.Contains(std3, "0 passed, 2 failed") {
		t.Fatalf("stdout = %q, want 0 passed, 2 failed", std3)
	}
}

func TestDebugTestModeDeclaredCases(t *testing.T) {
	cases := dedent(`
		__test_params__ = {"test_case": [{"name": "first"}]}
		def test_case(case = None):
		    print("CASE BODY")
		    assert.eq(case, None)
		def test_plain(value = 80):
		    assert.eq(value, 80)
	`)

	tests := []struct {
		name     string
		source   string
		selected string
		exit     int
		want     string
	}{
		{
			name:     "optional argument",
			source:   cases,
			selected: "test_case",
			exit:     1,
			want:     "FAIL test_case: parameterized cases",
		},
		{
			name:     "unrelated default",
			source:   cases,
			selected: "test_plain",
			exit:     0,
			want:     "PASS test_plain",
		},
		{
			name:   "skipped case",
			source: cases + `__test_meta__ = {"test_case": {"skip": True}}` + "\n",
			exit:   0,
			want:   "SKIP test_case",
		},
		{
			name:   "invalid metadata",
			source: strings.Replace(cases, `[{"name": "first"}]`, "[]", 1),
			exit:   1,
			want:   "empty case list",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeStarFile(t, dir, "sky.toml", "")
			prog := writeStarFile(t, dir, "a_test.star", tc.source)

			exit, events := runSession(t, map[string]any{
				"program":  prog,
				"mode":     "test",
				"testName": tc.selected,
			})
			got := joinOutputs(events)
			if exit != tc.exit || !strings.Contains(got, tc.want) || strings.Contains(got, "CASE BODY") {
				t.Errorf("exit %d, output %q, want exit %d containing %q without running a case", exit, got, tc.exit, tc.want)
			}
		})
	}
}
