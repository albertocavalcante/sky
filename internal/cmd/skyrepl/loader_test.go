package skyrepl

import (
	"context"
	"errors"
	"fmt"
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

func TestEditedFileLoadsAtNextCommand(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	load := func(name, symbol string) string {
		return fmt.Sprintf("load(%q, %q)\n", filepath.ToSlash(filepath.Join(dir, name)), symbol)
	}
	run, globals, _ := prompt(t, t.Context())

	write("lib.star", "A = 1\n")
	write("user.star", load("lib.star", "A")+"B = A\n")
	write("other.star", "C = []\n")
	for _, line := range []string{load("user.star", "B"), load("other.star", "C"), "OLD = C\n"} {
		if err := run(line); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(load("lib.star", "Z")); err == nil {
		t.Fatal("a missing name loaded")
	}

	write("lib.star", "A = 2\nZ = 1\n")
	for _, line := range []string{"KEPT = B\n", load("lib.star", "Z"), load("user.star", "B"), load("other.star", "C")} {
		if err := run(line); err != nil {
			t.Fatalf("%s after the edit: %v", line, err)
		}
	}
	for name, want := range map[string]int{"Z": 1, "KEPT": 1, "B": 2} {
		if globals[name] != starlark.MakeInt(want) {
			t.Errorf("%s = %v, want %d", name, globals[name], want)
		}
	}
	if globals["C"] != globals["OLD"] {
		t.Error("an unchanged file ran again")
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
