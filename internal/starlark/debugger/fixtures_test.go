package debugger_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/sky/internal/starlark/tester"
	"github.com/google/go-dap"
)

func TestDebugTestModeDefaultFixtureSafety(t *testing.T) {
	tests := []struct {
		name     string
		conftest string
		source   string
		exit     int
		want     string
	}{
		{
			name: "ordinary default",
			source: dedent(`
				def test_a(port = 80):
				    assert.eq(port, 80)
			`),
			exit: 0,
			want: "PASS test_a",
		},
		{
			name: "builtin mock",
			source: dedent(`
				def test_a(mock = None):
				    assert.ne(mock, None)
			`),
			exit: 1,
			want: "use skytest",
		},
		{
			name: "unrelated file fixture",
			source: dedent(`
				def fixture_other():
				    return 1
				def test_a(port = 80):
				    assert.eq(port, 80)
			`),
			exit: 0,
			want: "PASS test_a",
		},
		{
			name: "file fixture",
			source: dedent(`
				def fixture_port():
				    return 9090
				def test_a(port = 80):
				    assert.eq(port, 9090)
			`),
			exit: 1,
			want: "use skytest",
		},
		{
			name: "keyword-only fixture",
			source: dedent(`
				def fixture_port():
				    return 9090
				def test_a(*, port = 80):
				    assert.eq(port, 9090)
			`),
			exit: 1,
			want: "use skytest",
		},
		{
			name: "unrelated conftest",
			conftest: dedent(`
				def fixture_other():
				    return 1
			`),
			source: dedent(`
				def test_a(port = 80):
				    assert.eq(port, 80)
			`),
			exit: 1,
			want: "conftest.star may override test defaults",
		},
		{
			name: "keyword-only conftest fixture",
			conftest: dedent(`
				def fixture_port():
				    return 9090
			`),
			source: dedent(`
				def test_a(*, port = 80):
				    assert.eq(port, 9090)
			`),
			exit: 1,
			want: "conftest.star may override test defaults",
		},
		{
			name: "conftest fixture",
			conftest: dedent(`
				def fixture_port():
				    return 9090
			`),
			source: dedent(`
				def test_a(port = 80):
				    assert.eq(port, 9090)
			`),
			exit: 1,
			want: "use skytest",
		},
		{
			name: "file overrides conftest",
			conftest: dedent(`
				def fixture_port():
				    return 1
			`),
			source: dedent(`
				def fixture_port():
				    return 9090
				def test_a(port = 80):
				    assert.eq(port, 9090)
			`),
			exit: 1,
			want: "use skytest",
		},
	}

	for _, tc := range tests {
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

			exit, events := runSession(t, map[string]any{
				"program": prog,
				"mode":    "test",
			})
			got := joinOutputs(events)
			if exit != tc.exit || !strings.Contains(got, tc.want) {
				t.Errorf("exit %d output %q; want %d and %q", exit, got, tc.exit, tc.want)
			}
		})
	}
}

// The debugger must not execute conftest to decide whether a default is safe.
func TestDebugTestModeDoesNotExecuteConftest(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", "")
	writeStarFile(t, dir, "conftest.star", `fail("conftest executed")`+"\n")
	prog := writeStarFile(t, dir, "a_test.star", dedent(`
		def test_a(port = 80):
		    assert.eq(port, 80)
	`))

	exit, events := runSession(t, map[string]any{
		"program":       prog,
		"mode":          "test",
		"useTestConfig": true,
		"cwd":           dir,
	})
	got := joinOutputs(events)
	if exit != 1 || !strings.Contains(got, "conftest.star may override test defaults") || strings.Contains(got, "conftest executed") {
		t.Errorf("exit %d, output %q", exit, got)
	}
}

// The launch cwd bounds conftest discovery when there is no project marker.
func TestDebugTestModeConftestLaunchCwd(t *testing.T) {
	base := t.TempDir()
	writeStarFile(t, base, "conftest.star", `fail("outside boundary")`+"\n")

	project := filepath.Join(base, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStarFile(t, project, "a_test.star", dedent(`
		def test_a(port = 80):
		    pass
	`))
	t.Chdir(project)

	client := filepath.Join(base, "client")
	launchCases := []map[string]any{
		{
			"program": "a_test.star",
			"mode":    "test",
			"cwd":     ".",
		},
		{
			"program": filepath.Join(client, "a_test.star"),
			"mode":    "test",
			"cwd":     client,
			"substitutePath": []map[string]string{
				{"from": client, "to": project},
			},
		},
	}

	for _, args := range launchCases {
		exit, events := runSession(t, args)
		got := joinOutputs(events)
		if exit != 0 || !strings.Contains(got, "PASS test_a") {
			t.Errorf("cwd %q: exit %d, output %q", args["cwd"], exit, got)
		}
	}
}

func TestDebugTestModeConftestBesideLink(t *testing.T) {
	base := t.TempDir()
	writeStarFile(t, base, "sky.toml", "")
	target := writeStarFile(t, base, "a_test.star", dedent(`
		def test_a(port = 80):
		    assert.eq(port, 80)
	`))

	dir := filepath.Join(base, "suite")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "a_test.star")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	writeStarFile(t, dir, "conftest.star", dedent(`
		def fixture_port():
		    return 9090
	`))

	exit, events := runSession(t, map[string]any{
		"program": "a_test.star",
		"mode":    "test",
		"cwd":     dir,
	})
	got := joinOutputs(events)
	if exit != 1 || !strings.Contains(got, "conftest.star may override test defaults") {
		t.Errorf("exit %d, output %q", exit, got)
	}
}

func TestDebugTrustedFixtures(t *testing.T) {
	root := t.TempDir()
	writeStarFile(t, root, "sky.toml", "")
	writeStarFile(t, root, "conftest.star", dedent(`
		def fixture_port(): return 1
		def fixture_nearest(): return -1
		def fixture_top(): return 4
	`))

	suite := filepath.Join(root, "suite")
	if err := os.Mkdir(suite, 0o700); err != nil {
		t.Fatal(err)
	}
	writeStarFile(t, suite, "helper.star", "BASE = 3\n")
	conftest := writeStarFile(t, suite, "conftest.star", dedent(`
		load(":helper.star", "BASE")
		__fixture_config__ = {"shared": "file"}
		def fixture_port(): return 2
		def fixture_nearest(): return BASE
		def fixture_shared():
		    print("FILE FIXTURE")
		    return []
		def fixture_single():
		    print("TEST FIXTURE")
		    return []
	`))

	source := dedent(`
		__test_meta__ = {"test_skip": {"skip": "later"}}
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
	`)
	prog := writeStarFile(t, suite, "a_test.star", source)

	ref, err := tester.New(tester.DefaultOptions()).RunFile(prog, []byte(source))
	if err != nil || ref.HasFailures() {
		t.Fatalf("skytest: %v %+v", err, ref)
	}

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":         prog,
		"mode":            "test",
		"useTestFixtures": true,
	})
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
	got := joinOutputs(events)
	resultOK := exit == 0 &&
		strings.Count(got, "FILE FIXTURE") == 1 &&
		strings.Count(got, "TEST FIXTURE") == 2 &&
		strings.Contains(got, "2 passed, 0 failed, 1 skipped")
	if !resultOK {
		t.Errorf("exit %d, output %q", exit, got)
	}
	c.Disconnect(t, false)
}

func TestDebugTrustedFixtureFailure(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", "")
	prog := writeStarFile(t, dir, "a_test.star", dedent(`
		__test_meta__ = {"test_a": {"xfail": True}, "test_b": {"xfail": True}, "test_case": {"xfail": True}}
		__test_params__ = {"test_case": [{"name": "first"}]}
		def setup(): print("SETUP")
		def teardown(): print("TEARDOWN")
		def fixture_bad(): fail("fixture error")
		def test_a(bad): print("WRONG BODY")
		def test_b(): fail("expected body failure")
		def test_case(case = None): print("WRONG BODY")
	`))

	c := startClient(t)
	invalidArgs := []map[string]any{
		{
			"program":         prog,
			"mode":            "run",
			"useTestFixtures": true,
		},
		{
			"program":         prog,
			"mode":            "test",
			"UseTestFixtures": true,
		},
		{
			"program":         prog,
			"mode":            "test",
			"useTestFixtures": false,
			"usetestfixtures": true,
		},
	}
	for _, invalid := range invalidArgs {
		expectLaunchError(t, c, invalid)
	}

	c.Launch(t, map[string]any{
		"program":         prog,
		"mode":            "test",
		"useTestFixtures": true,
	})
	c.ConfigurationDone(t)

	exit, events := c.DrainUntilTerminated(t)
	got := joinOutputs(events)
	resultOK := exit == 1 &&
		strings.Contains(got, "FAIL test_a (fixture)") &&
		strings.Contains(got, "fixture error") &&
		strings.Contains(got, "XFAIL test_b") &&
		strings.Contains(got, "FAIL test_case: parameterized cases") &&
		!strings.Contains(got, "WRONG BODY") &&
		strings.Count(got, "TEARDOWN") == 2
	if !resultOK {
		t.Errorf("exit %d, output %q", exit, got)
	}
	c.Disconnect(t, false)
}

func TestDebugTrustedFixturePaths(t *testing.T) {
	scenarios := []string{
		"mapped cwd and linked test",
		"linked conftest",
		"external unmarked test",
	}

	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			base := t.TempDir()
			project := filepath.Join(base, "suite")
			if err := os.Mkdir(project, 0o700); err != nil {
				t.Fatal(err)
			}

			prog := writeStarFile(t, base, "selected.star", "def test_a(x): assert.eq(x, 42)\n")
			client := filepath.Join(base, "client")
			args := map[string]any{
				"program":         "selected.star",
				"cwd":             client,
				"mode":            "test",
				"useTestFixtures": true,
				"substitutePath": []map[string]string{
					{"from": client, "to": project},
				},
			}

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

			exit, events := runSession(t, args)
			got := joinOutputs(events)
			if exit != code || !strings.Contains(got, want) || strings.Contains(got, "OUTSIDE EXECUTED") {
				t.Fatalf("exit %d, output %q", exit, got)
			}
		})
	}
}

func TestDebugTrustedFixtureTerminate(t *testing.T) {
	dir := t.TempDir()
	conftest := writeStarFile(t, dir, "conftest.star", dedent(`
		def fixture_value():
		    return 42
	`))
	prog := writeStarFile(t, dir, "a_test.star", "def test_a(value): print('BODY RAN')\n")

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":         prog,
		"cwd":             dir,
		"mode":            "test",
		"useTestFixtures": true,
	})
	c.SetBreakpoints(t, conftest, dap.SourceBreakpoint{Line: 2})
	c.ConfigurationDone(t)

	daptest.ExpectType[*dap.BreakpointEvent](t, c)
	stop, _ := c.DrainUntilStopped(t)
	if f := c.StackTrace(t, stop.Body.ThreadId).Body.StackFrames[0]; f.Name != "fixture_value" {
		t.Fatalf("expected fixture frame, got %+v", f)
	}

	code, outputs := terminateSession(t, c)
	if code != 1 || slices.ContainsFunc(outputs, func(o dap.OutputEventBody) bool { return strings.Contains(o.Output, "BODY RAN") }) {
		t.Fatalf("exit %d, output %+v", code, outputs)
	}
	c.Disconnect(t, false)
}
