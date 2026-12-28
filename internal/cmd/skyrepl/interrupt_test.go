package skyrepl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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
	files := newLoader(t.Context(), &syntax.FileOptions{}, modules, running)
	return running, func() (starlark.StringDict, error) { return files.load(thread, main) }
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
	files := newLoader(t.Context(), &syntax.FileOptions{}, nil, running)
	running.interrupt()
	if globals, err := files.load(&starlark.Thread{}, path); err == nil {
		t.Fatalf("module ran after an interrupt: %v", globals)
	}
	running.reset()
	if _, err := files.load(&starlark.Thread{}, path); err != nil {
		t.Fatalf("load after reset: %v", err)
	}
}

func TestSignalStopsRunningModule(t *testing.T) {
	path := filepath.Join(t.TempDir(), "endless.star")
	if err := os.WriteFile(path, []byte("started()\nwhile True:\n    pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	signals, done := make(chan os.Signal, 1), make(chan struct{})
	defer close(done)
	running := &interrupts{}
	go handleInterrupts(signals, done, running, func() { t.Error("one signal asked to exit") })

	modules := starlark.StringDict{"started": starlark.NewBuiltin("started",
		func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
			signals <- os.Interrupt
			return starlark.None, nil
		})}
	opts := &syntax.FileOptions{While: true, TopLevelControl: true}
	_, err := newLoader(t.Context(), opts, modules, running).load(&starlark.Thread{}, path)
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("error = %v, want it to say interrupted", err)
	}
}

func TestSecondQuickSignalExits(t *testing.T) {
	for _, test := range []struct {
		pause time.Duration
		want  int
	}{{100 * time.Millisecond, 1}, {time.Second, 0}} {
		synctest.Test(t, func(t *testing.T) {
			signals, done := make(chan os.Signal), make(chan struct{})
			exits := 0
			go handleInterrupts(signals, done, &interrupts{}, func() { exits++ })
			signals <- os.Interrupt
			time.Sleep(test.pause)
			signals <- os.Interrupt
			synctest.Wait()
			close(done)
			if exits != test.want {
				t.Errorf("exits = %d after a pause of %v, want %d", exits, test.pause, test.want)
			}
		})
	}
}

func TestFailedModuleRunsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.star")
	if err := os.WriteFile(path, []byte("ran()\nfail(\"bad\")\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runs := 0
	modules := starlark.StringDict{"ran": starlark.NewBuiltin("ran",
		func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
			runs++
			return starlark.None, nil
		})}
	files := newLoader(t.Context(), &syntax.FileOptions{}, modules, &interrupts{})
	for range 2 {
		if _, err := files.load(&starlark.Thread{}, path); err == nil {
			t.Fatal("load succeeded, want an error")
		}
	}
	if runs != 1 {
		t.Errorf("the module ran %d times, want 1", runs)
	}
}
