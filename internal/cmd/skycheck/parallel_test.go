package skycheck

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
)

// manyFiles changes into a Bazel repository whose files load each other, have
// findings of several kinds and, in the middle, cannot be parsed.
func manyFiles(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	write := func(name, content string) {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("MODULE.bazel", "module(name = \"m\")\n")
	write("BUILD.bazel", "")
	write("lib.bzl", "load(\":f00.bzl\", \"f0\")\n\ndef lib(a):\n    return f0(a)\n")
	for i := range 40 {
		// f00 and lib form a cycle, which the others reach.
		content := fmt.Sprintf("load(\":lib.bzl\", \"lib\", \"missing\")\n\ndef f%d(a):\n    unused = 1\n    return lib(a, nothing) + missing\n", i)
		if i == 20 {
			content = "def (:\n"
		}
		write(fmt.Sprintf("f%02d.bzl", i), content)
	}
}

func TestSameOutputWithOneAndManyWorkers(t *testing.T) {
	old := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(old) })
	manyFiles(t)
	// The second name is that of a file that cannot be read.
	args := []string{"missing.bzl", "."}

	for _, format := range []string{"text", "rich", "json", "sarif"} {
		run := func(workers int) string {
			runtime.GOMAXPROCS(workers)
			var out, errOut bytes.Buffer
			code := RunWithIO(t.Context(), append([]string{"--format=" + format}, args...), nil, &out, &errOut)
			return fmt.Sprintf("exit %d\nstdout:\n%sstderr:\n%s", code, &out, &errOut)
		}
		one := run(1)
		for range 5 {
			if many := run(8); one != many {
				t.Fatalf("%s: 1 worker:\n%s\n8 workers:\n%s", format, one, many)
			}
		}
		for _, want := range []string{"missing.bzl", "f20.bzl"} {
			if !strings.Contains(one, want) {
				t.Errorf("%s: no report of %s:\n%s", format, want, one)
			}
		}
	}
}

// cancelOnWrite cancels when the first output arrives.
type cancelOnWrite struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelOnWrite) Write(p []byte) (int, error) {
	w.cancel()
	return w.Buffer.Write(p)
}

func TestCanceledBetweenFiles(t *testing.T) {
	manyFiles(t)
	ctx, cancel := context.WithCancel(t.Context())
	errOut := &cancelOnWrite{cancel: cancel}
	var out bytes.Buffer
	// The first file cannot be read, which is reported while the others wait.
	if err := os.WriteFile("a.bzl", nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile("a.bzl"); err == nil {
		t.Skip("cannot make a file unreadable")
	}
	code := RunWithIO(ctx, []string{"a.bzl", "f01.bzl", "f02.bzl"}, nil, &out, errOut)
	lines := strings.Split(strings.TrimSuffix(errOut.String(), "\n"), "\n")
	if code != exitError || out.Len() != 0 || len(lines) != 2 ||
		!strings.Contains(lines[0], "a.bzl") || lines[1] != "skycheck: context canceled" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}
