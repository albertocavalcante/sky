package skytest

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeTree writes files, named by slash paths, below a new directory.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The example of issue #458, and the other spellings of a local label.
func TestLabelLoadsFromWorkspaceRoot(t *testing.T) {
	for _, label := range []string{"//:lib.bzl", ":lib.bzl", "@//:lib.bzl", "@@//:lib.bzl", "lib.bzl", "//pkg:sub/inner.bzl"} {
		t.Run(label, func(t *testing.T) {
			dir := writeTree(t, map[string]string{
				"MODULE.bazel":      "",
				"lib.bzl":           "def f():\n    return 1\n",
				"pkg/sub/inner.bzl": "load(\"//:lib.bzl\", _f = \"f\")\nf = _f\n",
				"x_test.star":       "load(\"" + label + "\", \"f\")\ndef test_f():\n    assert.eq(f(), 1)\n",
			})
			code, out, errOut := runSkytest(t, dir)
			if code != exitOK || !strings.Contains(out, "PASS  test_f") {
				t.Fatalf("exit %d\n%s%s", code, out, errOut)
			}
		})
	}
}

const depTest = "load(\"@dep//:x.bzl\", \"x\")\ndef test_x():\n    assert.eq(x, \"%s\")\n"

func TestRepoMapping(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"ws/MODULE.bazel":      "",
		"ws/sky.toml":          "[test.repos]\ndep = \"../dep\"\n",
		"ws/config.star":       "def configure():\n    return {\"test\": {\"repos\": {\"dep\": \"../dep\"}}}\n",
		"ws/sub/dep_test.star": strings.ReplaceAll(depTest, "%s", "config"),
		"ws/cli_test.star":     strings.ReplaceAll(depTest, "%s", "flag"),
		"dep/x.bzl":            "x = \"config\"\n",
		"dep=2/x.bzl":          "x = \"flag\"\n",
		"file":                 "",
	})
	ws := filepath.Join(dir, "ws")
	t.Chdir(filepath.Join(ws, "sub"))

	// Config directories are relative to the file, not to the caller.
	for _, args := range [][]string{{"dep_test.star"}, {"-config", "../config.star", "dep_test.star"}} {
		if code, out, errOut := runSkytest(t, args...); code != exitOK {
			t.Errorf("%v: exit %d\n%s%s", args, code, out, errOut)
		}
	}
	// Flags are relative to the caller and win.
	t.Chdir(ws)
	if code, out, errOut := runSkytest(t, "-repo", "dep=../dep=2", "cli_test.star"); code != exitOK {
		t.Errorf("flag: exit %d\n%s%s", code, out, errOut)
	}
	if code, out, errOut := runSkytest(t, "-j", "2", "-repo", "dep=../dep=2", "cli_test.star", "cli_test.star"); code != exitOK {
		t.Errorf("parallel: exit %d\n%s%s", code, out, errOut)
	}

	// An empty configured directory is a mistake, not the config's directory.
	addConfig := filepath.Join(dir, "empty.toml")
	if err := os.WriteFile(addConfig, []byte("[test.repos]\nx = \"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		want string
		args []string
	}{
		{`repository "x"`, []string{"-config", addConfig}},
		{`coverage repository "x" has no mapping`, []string{"-coverage-repo", "x"}},
		{`"dep" is mapped twice`, []string{"-repo", "dep=.", "-repo", "dep=.."}},
		{"want NAME=DIR", []string{"-repo", "dep"}},
		{`invalid repository name "@dep"`, []string{"-repo", "@dep=."}},
		{`invalid repository name ""`, []string{"-repo", "=."}},
		{`repository "x": stat ../missing`, []string{"-repo", "x=../missing"}},
		{`repository "x"`, []string{"-repo", "x="}},
		{"is not a directory", []string{"-repo", "x=../file"}},
	} {
		code, _, errOut := runSkytest(t, append(tc.args, "cli_test.star")...)
		if code != exitError || !strings.Contains(filepath.ToSlash(errOut), tc.want) {
			t.Errorf("%v: exit %d, stderr %q, want %q", tc.args, code, errOut, tc.want)
		}
	}
}

// fail_under does not count mapped repositories, except the named ones.
func TestCoverageRepos(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"ws/MODULE.bazel": "",
		"ws/x_test.star":  "load(\"@dep//:x.bzl\", \"used\")\ndef test_x():\n    assert.eq(used(), 0)\n",
		"dep/x.bzl":       "def used():\n    return len([])\n\ndef unused():\n    return len([1])\n",
		"off.toml":        "[test.repos]\ndep = \"dep\"\n[test.coverage]\nenabled = true\nfail_under = 100\n",
		"on.toml":         "[test.repos]\ndep = \"dep\"\n[test.coverage]\nenabled = true\nfail_under = 100\nrepos = [\"dep\"]\n",
	})
	out := filepath.Join(dir, "c.json")
	for _, tc := range []struct {
		want int
		args []string
	}{
		{exitOK, []string{"-config", filepath.Join(dir, "off.toml")}},
		{exitFailed, []string{"-config", filepath.Join(dir, "on.toml")}},
		{exitFailed, []string{"-config", filepath.Join(dir, "off.toml"), "-coverage-repo", "dep"}},
	} {
		code, _, errOut := runSkytest(t, append(tc.args, "-coverprofile", out, filepath.Join(dir, "ws", "x_test.star"))...)
		if code != tc.want {
			t.Errorf("%v: exit %d, want %d: %s", tc.args, code, tc.want, errOut)
		}
	}
}

// Watch mode must get the same mapping as the runner.
func TestWatchFollowsMappedRepository(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"ws/MODULE.bazel": "",
		"ws/x_test.star":  strings.ReplaceAll(depTest, "%s", "old"),
		"dep/x.bzl":       "x = \"old\"\n",
	})
	reader, writer := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- RunWithIO(ctx, []string{"-watch", "-affected-only", "-repo", "dep=" + filepath.Join(dir, "dep"), filepath.Join(dir, "ws", "x_test.star")}, nil, writer, io.Discard)
		_ = writer.Close()
	}()
	timeout := time.AfterFunc(30*time.Second, func() { _ = reader.CloseWithError(errors.New("no rerun within 30 seconds")) })
	defer timeout.Stop()
	edited, rerun := false, false
	lines := bufio.NewScanner(reader)
	for !rerun && lines.Scan() {
		switch line := lines.Text(); {
		case !edited && strings.Contains(line, "1 passed"):
			edited = true
			if err := os.WriteFile(filepath.Join(dir, "dep", "x.bzl"), []byte("x = \"changed\"\n"), 0o644); err != nil {
				t.Error(err)
			}
		case edited && strings.Contains(line, "1 failed"):
			rerun = true
		}
	}
	if !rerun {
		t.Errorf("editing a file of a mapped repository did not rerun the test: %v", lines.Err())
	}
	cancel()
	go func() { _, _ = io.Copy(io.Discard, reader) }()
	<-done
}
