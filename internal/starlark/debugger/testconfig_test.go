package debugger_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-dap"
)

func TestDebugTestConfigOptIn(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", dedent(`
		[test]
		prelude = ['old.star']
	`))
	writeStarFile(t, dir, "new.star", "value = 'from config'\n")
	prog := writeStarFile(t, dir, "main_test.star", dedent(`
		def test_run():
		    assert.eq(value, 'from config')
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":       prog,
		"cwd":           dir,
		"mode":          "test",
		"useTestConfig": true,
		"noDebug":       true,
	})

	// Discovery must happen after configurationDone, not during launch.
	writeStarFile(t, dir, "sky.toml", dedent(`
		[test]
		prelude = ['new.star']
	`))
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
	writeStarFile(t, configDir, "sky.toml", dedent(`
		[test]
		stubs = ['stub.star']
		prelude = ['prelude.star']
	`))
	writeStarFile(t, configDir, "stub.star", dedent(`
		def host():
		    return 'config'
	`))
	writeStarFile(t, configDir, "prelude.star", dedent(`
		base = 'config'
		value = 'original'
	`))
	writeStarFile(t, dir, "stub.star", dedent(`
		def host():
		    return 'explicit'
	`))
	writeStarFile(t, dir, "prelude.star", "value = base + '-explicit'\n")
	prog := writeStarFile(t, dir, "main_test.star", dedent(`
		def test_run():
		    assert.eq(host(), 'explicit')
		    assert.eq(value, 'config-explicit')
	`))

	code, outputs := runSession(t, map[string]any{
		"program":       prog,
		"cwd":           dir,
		"mode":          "test",
		"useTestConfig": true,
		"noDebug":       true,
		"stubs":         []string{"stub.star"},
		"preludes":      []string{"prelude.star"},
	})
	if code != 0 {
		t.Fatalf("config precedence exit %d: %+v", code, outputs)
	}
}

func TestDebugTestConfigOptOutAndErrors(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		env      string
		mode     string
		want     string
		optIn    bool
		conflict bool
	}{
		{
			name:   "opt out",
			config: "invalid [toml",
			mode:   "test",
		},
		{
			name:   "malformed",
			config: "invalid [toml",
			mode:   "test",
			optIn:  true,
			want:   "test config",
		},
		{
			name:  "missing env",
			env:   "missing.toml",
			mode:  "test",
			optIn: true,
			want:  "SKY_CONFIG",
		},
		{
			name:     "conflict",
			config:   "[test]\n",
			mode:     "test",
			optIn:    true,
			conflict: true,
			want:     "config",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", tc.env)
			dir := t.TempDir()
			if tc.config != "" {
				writeStarFile(t, dir, "sky.toml", tc.config)
			}
			if tc.conflict {
				writeStarFile(t, dir, "config.sky", dedent(`
					def configure():
					    return {}
				`))
			}
			prog := writeStarFile(t, dir, "main_test.star", dedent(`
				def test_run():
				    pass
			`))

			code, outputs := runSession(t, map[string]any{
				"program":       prog,
				"cwd":           dir,
				"mode":          tc.mode,
				"useTestConfig": tc.optIn,
				"noDebug":       true,
			})
			got := joinOutputs(outputs)
			if tc.want == "" {
				if code != 0 {
					t.Fatalf("exit %d, output %q, want success", code, got)
				}
				return
			}
			if code != 1 || !strings.Contains(got, tc.want) {
				t.Fatalf("exit %d, output %q, want %q", code, got, tc.want)
			}
		})
	}
}

func TestDebugTestConfigRejectsRunMode(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "main.star", "pass\n")

	c := startClient(t)
	expectLaunchError(t, c, map[string]any{
		"program":       prog,
		"mode":          "run",
		"useTestConfig": true,
	})
	c.Disconnect(t, false)
}

func TestDebugTestConfigFilesAndBreakpoint(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", dedent(`
		[test]
		prelude = ['helper.star']
	`))
	writeStarFile(t, dir, "helper.star", "value = 42\n")
	prog := writeStarFile(t, dir, "main_test.star", dedent(`
		def test_run():
		    assert.eq(value, 42)
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":       prog,
		"cwd":           dir,
		"mode":          "test",
		"useTestConfig": true,
	})

	pending := c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 2}).Body.Breakpoints[0]
	if pending.Verified || !strings.Contains(pending.Message, "config") {
		t.Fatalf("expected config-pending breakpoint: %+v", pending)
	}
	c.ConfigurationDone(t)

	stopped := waitForVerifiedBreakpointStop(t, c, pending.Id)
	c.Continue(t, stopped.Body.ThreadId)

	code, outputs := c.DrainUntilTerminated(t)
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugTestConfigRejectsInvalidFiles(t *testing.T) {
	for _, name := range []string{"missing.star", "."} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			dir := t.TempDir()
			writeStarFile(t, dir, "sky.toml", "[test]\nstubs = ['"+name+"']\n")
			prog := writeStarFile(t, dir, "main_test.star", dedent(`
				def test_run():
				    pass
			`))

			code, outputs := runSession(t, map[string]any{
				"program":       prog,
				"cwd":           dir,
				"mode":          "test",
				"useTestConfig": true,
				"noDebug":       true,
			})
			got := joinOutputs(outputs)
			if code != 1 || !strings.Contains(got, "regular file") {
				t.Fatalf("exit %d, output %q", code, got)
			}
		})
	}
}

func TestDebugTestStarlarkConfig(t *testing.T) {
	for _, name := range []string{"config.sky", "sky.star"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			dir := t.TempDir()
			writeStarFile(t, dir, name, dedent(`
				def configure():
				    return {'test': {'prelude': ['helper.star']}}
			`))
			writeStarFile(t, dir, "helper.star", "value = 42\n")
			prog := writeStarFile(t, dir, "main_test.star", dedent(`
				def test_run():
				    assert.eq(value, 42)
			`))

			code, outputs := runSession(t, map[string]any{
				"program":       prog,
				"cwd":           dir,
				"mode":          "test",
				"useTestConfig": true,
				"noDebug":       true,
			})
			if code != 0 {
				t.Fatalf("Starlark config exit %d: %+v", code, outputs)
			}
		})
	}
}

func TestDebugTestConfigCustomPrefix(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	writeStarFile(t, dir, "sky.toml", dedent(`
		[test]
		prefix = "check_"
	`))
	prog := writeStarFile(t, dir, "suite_test.star", dedent(`
		def check_one():
		    assert.eq(1, 1)

		def test_ignored():
		    fail('must not run')
	`))

	// Whole-file discovery runs check_one and skips test_ignored.
	code, outputs := runSession(t, map[string]any{
		"program":       prog,
		"cwd":           dir,
		"mode":          "test",
		"useTestConfig": true,
		"noDebug":       true,
	})
	got := joinOutputs(outputs)
	if code != 0 || !strings.Contains(got, "PASS check_one") || strings.Contains(got, "test_ignored") {
		t.Fatalf("all tests: exit %d, output %q", code, got)
	}

	// Single named selection honors configured prefix.
	code, outputs = runSession(t, map[string]any{
		"program":       prog,
		"cwd":           dir,
		"mode":          "test",
		"testName":      "check_one",
		"useTestConfig": true,
		"noDebug":       true,
	})
	got = joinOutputs(outputs)
	if code != 0 || !strings.Contains(got, "PASS check_one") {
		t.Fatalf("named test: exit %d, output %q", code, got)
	}

	// Named selection violating the configured prefix fails clearly.
	code, outputs = runSession(t, map[string]any{
		"program":       prog,
		"cwd":           dir,
		"mode":          "test",
		"testName":      "test_ignored",
		"useTestConfig": true,
		"noDebug":       true,
	})
	got = joinOutputs(outputs)
	if code != 1 || !strings.Contains(got, `testName must begin with "check_"`) {
		t.Fatalf("wrong prefix: exit %d, output %q", code, got)
	}
}

// The debugger shows what skytest gives: a list in Bazel and an opaque value elsewhere.
func TestDebugStringElemsFollowTheHost(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for marker, want := range map[string]string{"MODULE.bazel": "list", ".buckconfig": "string.elems"} {
		for _, option := range []string{"useTestConfig", "useTestFixtures"} {
			t.Run(marker+" "+option, func(t *testing.T) {
				dir := t.TempDir()
				writeStarFile(t, dir, marker, "")
				stubs := writeStarFile(t, dir, "stubs.star", "stubbed = type('ab'.elems())\n")
				writeStarFile(t, dir, "lib.bzl", "loaded = type('ab'.elems())\n")
				prog := writeStarFile(t, dir, "main_test.star", dedent(`
					load('lib.bzl', 'loaded')
					def test_run():
					    assert.eq([stubbed, loaded, type('ab'.elems())], ['`+want+`'] * 3)
				`))
				code, outputs := runSession(t, map[string]any{
					"program": prog, "cwd": dir, "mode": "test", "noDebug": true,
					"stubs": []string{stubs}, option: true,
				})
				if code != 0 {
					t.Errorf("exit %d: %+v", code, outputs)
				}
			})
		}
	}
}
