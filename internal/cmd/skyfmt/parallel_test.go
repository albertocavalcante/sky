package skyfmt

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// manyFiles writes files to format, files that are formatted and, in the middle,
// one that does not parse.
func manyFiles(t *testing.T) (dir string, files []string) {
	t.Helper()
	dir = t.TempDir()
	for i := range 40 {
		content := fmt.Sprintf("x%d=1\n", i)
		switch {
		case i == 20:
			content = "def (:\n"
		case i%3 == 0:
			content = fmt.Sprintf("x%d = 1\n", i)
		}
		path := filepath.Join(dir, fmt.Sprintf("f%02d.star", i))
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
	}
	return dir, files
}

func TestSameOutputWithOneAndManyWorkers(t *testing.T) {
	old := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(old) })

	for _, flag := range []string{"", "--check", "-d", "-w"} {
		run := func(workers int) string {
			runtime.GOMAXPROCS(workers)
			dir, files := manyFiles(t)
			args := []string{dir}
			if flag != "" {
				args = []string{flag, dir}
			}
			var out, errOut bytes.Buffer
			code := RunWithIO(t.Context(), args, nil, &out, &errOut)
			all := fmt.Sprintf("exit %d\nstdout:\n%sstderr:\n%s", code, &out, &errOut)
			for _, file := range files {
				content, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				all += string(content)
			}
			return strings.ReplaceAll(all, dir, "DIR")
		}
		one, many := run(1), run(8)
		if one != many {
			t.Errorf("%q: 1 worker:\n%s\n8 workers:\n%s", flag, one, many)
		}
		if !strings.HasPrefix(one, "exit 2\n") || !strings.Contains(one, "f20.star") {
			t.Errorf("%q: the file that does not parse is not reported:\n%s", flag, one)
		}
	}
}

// Two names of one file give the same output as one after the other.
func TestWriteThroughSymlinkAndTarget(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "a.star"), filepath.Join(dir, "b.star")
	if err := os.WriteFile(target, []byte("x=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	var out, errOut bytes.Buffer
	if code := RunWithIO(t.Context(), []string{"-w", target, link}, nil, &out, &errOut); code != exitOK || errOut.Len() != 0 {
		t.Errorf("exit %d, stderr %q", code, &errOut)
	}
	assertContent(t, link, "x = 1\n")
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
	_, files := manyFiles(t)
	ctx, cancel := context.WithCancel(t.Context())
	out := &cancelOnWrite{cancel: cancel}
	var errOut bytes.Buffer
	code := RunWithIO(ctx, append([]string{"--check"}, files...), nil, out, &errOut)
	if code != exitError || errOut.String() != "skyfmt: context canceled\n" || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), &errOut)
	}
}

// cancelingEngine cancels while it formats one file.
type cancelingEngine struct {
	formatter.Engine
	at     string
	cancel context.CancelFunc
}

func (e cancelingEngine) Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
	if filepath.Base(path) == e.at {
		e.cancel()
	}
	return e.Engine.Format(src, path, kind)
}

func TestCanceledWriteStops(t *testing.T) {
	_, files := manyFiles(t)
	ctx, cancel := context.WithCancel(t.Context())
	var out, errOut bytes.Buffer
	code := formatPathsWith(ctx, cancelingEngine{formatter.Buildtools, "f10.star", cancel}, files, &out, &errOut,
		func(string) rule { return rule{kind: filekind.KindStarlark} },
		func(string) bool { return true }, true, false, false)
	if code != exitError || !strings.HasSuffix(errOut.String(), "skyfmt: context canceled\n") {
		t.Errorf("exit %d, stderr %q", code, &errOut)
	}
	// Nothing is written once the cancellation is seen: not the file that was
	// being formatted and none after it.
	for i, file := range files[10:] {
		if i+10 == 20 || (i+10)%3 == 0 {
			continue
		}
		assertContent(t, file, fmt.Sprintf("x%d=1\n", i+10))
	}
}
