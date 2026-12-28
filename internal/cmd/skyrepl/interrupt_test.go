package skyrepl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// loadInterrupted loads main.star, which loads slow.star. While slow.star runs
// for the first time, the user presses Ctrl-C.
func loadInterrupted(t *testing.T) (running *interrupts, load func() (starlark.StringDict, error)) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(path)
	}
	slow := write("slow.star", "ctrl_c()\ndef f():\n    n = 0\n    for i in range(1000):\n        n += 1\n    return n\nX = f()\n")
	main := write("main.star", "load(\""+slow+"\", \"X\")\nY = X\n")

	running = &interrupts{}
	pressed := false
	modules := starlark.StringDict{"ctrl_c": starlark.NewBuiltin("ctrl_c",
		func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
			if !pressed {
				pressed = true
				running.interrupt()
			}
			return starlark.None, nil
		})}
	thread := &starlark.Thread{Name: "REPL"}
	running.add(thread)
	loader := makeLoader(t.Context(), &syntax.FileOptions{}, modules, running)
	return running, func() (starlark.StringDict, error) { return loader(thread, main) }
}

func TestInterruptStopsLoadedModules(t *testing.T) {
	_, load := loadInterrupted(t)
	globals, err := load()
	if err == nil {
		t.Fatalf("the modules ran to the end after an interrupt: %v", globals)
	}
	if !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("error = %v, want it to say interrupted", err)
	}
}

func TestInterruptedLoadRunsAgain(t *testing.T) {
	running, load := loadInterrupted(t)
	if _, err := load(); err == nil {
		t.Fatal("the first load was not interrupted")
	}
	running.reset()
	globals, err := load()
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	if got := globals["Y"]; got == nil || got.String() != "1000" {
		t.Errorf("Y = %v, want 1000", got)
	}
}

func TestLoadStartedAfterInterruptStops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.star")
	if err := os.WriteFile(path, []byte("X = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	running := &interrupts{}
	loader := makeLoader(t.Context(), &syntax.FileOptions{}, nil, running)
	running.interrupt()
	if globals, err := loader(&starlark.Thread{}, path); err == nil {
		t.Fatalf("module ran after an interrupt: %v", globals)
	}
	running.reset()
	if _, err := loader(&starlark.Thread{}, path); err != nil {
		t.Fatalf("load after reset: %v", err)
	}
}
