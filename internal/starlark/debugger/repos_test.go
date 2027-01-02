package debugger_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-dap"
)

func TestDebugConfiguredRepos(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	pkg := filepath.Join(dir, "dependency", "pkg")
	if err := os.MkdirAll(pkg, 0o700); err != nil {
		t.Fatal(err)
	}

	writeStarFile(t, dir, "sky.toml", dedent(`
		[test]
		prefix = 'check_'
		prelude = ['prelude.star']
		[test.repos]
		tools = 'dependency'
	`))
	writeStarFile(t, dir, "prelude.star", dedent(`
		load('@tools//pkg:helper.bzl', 'value')
		from_prelude = value
	`))
	writeStarFile(t, pkg, "BUILD", "")
	writeStarFile(t, pkg, "inner.bzl", dedent(`
		def inner():
		    return 42
	`))
	writeStarFile(t, pkg, "helper.bzl", dedent(`
		load(':inner.bzl', 'inner')
		def value():
		    return inner()
	`))
	prog := writeStarFile(t, dir, "main_test.star", dedent(`
		load('@tools//pkg:helper.bzl', 'value')
		def check_run():
		    assert.eq(value(), 42)
		    assert.eq(from_prelude, value)
	`))

	code, outputs := runSession(t, map[string]any{
		"program":       prog,
		"cwd":           dir,
		"mode":          "test",
		"useTestConfig": true,
		"testName":      "check_run",
		"noDebug":       true,
	})
	if code != 0 {
		t.Fatalf("mapped repository exit %d: %+v", code, outputs)
	}
}

func TestDebugConfiguredRepoFailures(t *testing.T) {
	tests := []struct {
		name   string
		module string
		setup  string
		want   string
	}{
		{name: "unmapped", module: "@missing//:a.bzl", want: "has no local directory"},
		{name: "escape", module: "@tools//:escape.bzl", setup: "escape", want: "outside"},
		{name: "cycle", module: "@tools//:a.bzl", setup: "cycle", want: "load cycle"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			dir := t.TempDir()
			repo := filepath.Join(dir, "repo")
			if err := os.Mkdir(repo, 0o700); err != nil {
				t.Fatal(err)
			}

			writeStarFile(t, dir, "MODULE.bazel", "")
			writeStarFile(t, dir, "sky.toml", dedent(`
				[test.repos]
				tools = 'repo'
			`))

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

			code, outputs := runSession(t, map[string]any{
				"program":       prog,
				"cwd":           dir,
				"mode":          "test",
				"useTestConfig": true,
				"noDebug":       true,
			})
			got := joinOutputs(outputs)
			if code != 1 || !strings.Contains(got, tc.want) {
				t.Fatalf("exit %d output %q; want %q", code, got, tc.want)
			}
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

	writeStarFile(t, dir, "sky.toml", dedent(`
		[test.repos]
		tools = 'repo'
	`))
	helper := writeStarFile(t, repo, "helper.bzl", dedent(`
		def value():
		    return 42
	`))
	realHelper, err := filepath.EvalSymlinks(helper)
	if err != nil {
		t.Fatal(err)
	}
	prog := writeStarFile(t, dir, "main_test.star", dedent(`
		load('@tools//:helper.bzl', 'value')
		def test_run():
		    assert.eq(value(), 42)
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":       prog,
		"cwd":           dir,
		"mode":          "test",
		"useTestConfig": true,
	})

	pending := c.SetBreakpoints(t, helper, dap.SourceBreakpoint{Line: 2}).Body.Breakpoints[0]
	if pending.Verified {
		t.Fatalf("expected pending breakpoint: %+v", pending)
	}
	c.ConfigurationDone(t)

	stopped := waitForVerifiedBreakpointStop(t, c, pending.Id)
	frame := c.StackTrace(t, stopped.Body.ThreadId).Body.StackFrames[0]
	if frame.Source == nil || frame.Source.Path != realHelper || frame.Line != 2 {
		t.Fatalf("unexpected frame=%+v, want %s:2", frame, realHelper)
	}

	seq := c.Send(t, &dap.LoadedSourcesRequest{
		Request: dap.Request{Command: "loadedSources"},
	})
	response, ok := c.ReadMessage(t).(*dap.LoadedSourcesResponse)
	if !ok || response.RequestSeq != seq {
		t.Fatalf("unexpected loaded sources response: %+v", response)
	}
	if !slices.ContainsFunc(response.Body.Sources, func(s dap.Source) bool { return s.Path == realHelper }) {
		t.Fatalf("mapped source not listed: %+v", response.Body.Sources)
	}

	code, outputs := terminateSession(t, c)
	if code != 1 {
		t.Fatalf("termination exit %d: %+v", code, outputs)
	}
	c.Disconnect(t, false)
}

func TestDebugConfiguredRepoValidation(t *testing.T) {
	tests := []struct {
		name    string
		mapping string
		want    string
	}{
		{name: "invalid name", mapping: "'@bad' = '.'", want: "invalid repository name"},
		{name: "missing directory", mapping: "tools = 'missing'", want: `repository "tools"`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			dir := t.TempDir()
			writeStarFile(t, dir, "sky.toml", "[test.repos]\n"+tc.mapping+"\n")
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
			if code != 1 || !strings.Contains(got, tc.want) {
				t.Fatalf("exit %d output %q; want %q", code, got, tc.want)
			}
		})
	}
}
