package skytest

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/starlark/tester"
	"go.starlark.net/starlark"
)

func TestRunWithIOCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	if got := RunWithIO(ctx, []string{"missing.star"}, strings.NewReader(""), &out, &errOut); got != exitError {
		t.Fatalf("exit = %d, stderr=%q", got, errOut.String())
	}
	if out.Len() != 0 || !strings.Contains(errOut.String(), "context canceled") {
		t.Fatalf("stdout=%q stderr=%q", out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if got := RunWithIO(ctx, []string{"--version"}, strings.NewReader(""), &out, &errOut); got != exitOK || out.Len() == 0 {
		t.Fatalf("version exit=%d stdout=%q stderr=%q", got, out.String(), errOut.String())
	}
}

func TestCanceledWatchStillRejectsCoverage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	file := filepath.Join(dir, "test_a.star")
	report := filepath.Join(dir, "coverage.json")
	if err := os.WriteFile(file, []byte("def test_a(): pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(report, []byte("previous"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	got := RunWithIO(ctx, []string{"--watch", "--coverage", "--coverprofile=" + report, file}, strings.NewReader(""), &out, &errOut)
	if got != exitError || !strings.Contains(errOut.String(), "coverage") {
		t.Fatalf("exit=%d stderr=%q", got, errOut.String())
	}
	if data, err := os.ReadFile(report); err != nil || string(data) != "previous" {
		t.Fatalf("coverage=%q err=%v", data, err)
	}
}

type watchReadyWriter struct {
	ready chan struct{}
	once  sync.Once
}

func (w *watchReadyWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("Results:")) {
		w.once.Do(func() { close(w.ready) })
	}
	return len(p), nil
}

func TestWatchInterruptDuringRerun(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test_a.star")
	if err := os.WriteFile(file, []byte("def test_a():\n    pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	var startedOnce sync.Once
	opts := tester.DefaultOptions()
	opts.Timeout = 0
	opts.Predeclared["started"] = starlark.NewBuiltin("started", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		startedOnce.Do(func() { close(started) })
		return starlark.None, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &watchReadyWriter{ready: make(chan struct{})}
	done := make(chan int, 1)
	go func() {
		done <- runWatchMode(ctx, []string{file}, opts, selectionInput{Files: []string{file}}, &tester.TextReporter{}, false, writer, io.Discard)
	}()
	select {
	case <-writer.ready:
	case <-time.After(10 * time.Second):
		t.Fatal("initial run did not finish")
	}
	if err := os.WriteFile(file, []byte("def test_a():\n    started()\n    for i in range(1000000000):\n        pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("rerun did not start")
	}
	if runtime.GOOS == "windows" {
		cancel()
	} else {
		proc, err := os.FindProcess(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		if err := proc.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("exit=%d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not stop during rerun")
	}
}
