package skyrepl

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// prompt returns a function that runs one line as if typed at the prompt.
func prompt(t *testing.T, ctx context.Context) (run func(line string) error, globals starlark.StringDict, running *interrupts) {
	t.Helper()
	running = &interrupts{}
	opts := &syntax.FileOptions{LoadBindsGlobally: true}
	files := newLoader(ctx, opts, nil, running)
	thread := &starlark.Thread{Name: "REPL", Load: files.load}
	running.add(thread)
	globals = starlark.StringDict{}
	return func(line string) error {
		file, err := opts.Parse("<stdin>", line, 0)
		if err != nil {
			t.Fatal(err)
		}
		return runCommand(file, thread, files, globals, io.Discard)
	}, globals, running
}

func TestFixedFileLoadsAtNextCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lib.star")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run, globals, _ := prompt(t, t.Context())
	load := "load(\"" + filepath.ToSlash(path) + "\", \"X\")\n"

	write("X = 1 +\n")
	if err := run(load); err == nil {
		t.Fatal("the broken file loaded")
	}
	write("X = 1\n")
	if err := run(load); err != nil {
		t.Fatalf("after the fix: %v", err)
	}
	if got := globals["X"]; got != starlark.MakeInt(1) {
		t.Errorf("X = %v, want 1", got)
	}
}

func TestInterruptBetweenCommandsIsForgotten(t *testing.T) {
	run, globals, running := prompt(t, t.Context())
	running.interrupt()
	if err := run("X = 1\n"); err != nil {
		t.Fatalf("an interrupt at the prompt cancelled the next command: %v", err)
	}
	if got := globals["X"]; got != starlark.MakeInt(1) {
		t.Errorf("X = %v, want 1", got)
	}
}

func TestCancelledContextStopsNextCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	run, globals, _ := prompt(t, ctx)
	cancel()
	if err := run("X = 1\n"); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if globals.Has("X") {
		t.Error("the command ran after cancellation")
	}
}
