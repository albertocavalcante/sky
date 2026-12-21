package skyrepl

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	gosystime "time"

	"github.com/chzyer/readline"

	"go.starlark.net/lib/json"
	"go.starlark.net/lib/math"
	"go.starlark.net/lib/time"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
	"golang.org/x/term"

	"github.com/albertocavalcante/sky/internal/version"
)

// Run executes skyrepl with the given arguments.
// Returns exit code.
func Run(args []string) int {
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing. A non-terminal reader must
// return from Read for cancellation to take effect; RunWithIO never closes it.
func RunWithIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		execExpr    string
		preloadFlag string
		showEnv     bool
		recursion   bool
		versionFlag bool
	)

	fs := flag.NewFlagSet("skyrepl", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&execExpr, "e", "", "evaluate `expr` and exit")
	fs.StringVar(&preloadFlag, "preload", "", "comma-separated files to preload")
	fs.BoolVar(&showEnv, "showenv", false, "print final environment on exit")
	fs.BoolVar(&recursion, "recursion", false, "allow recursion and while statements")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")

	fs.Usage = func() {
		writeln(stderr, "Usage: skyrepl [flags] [file]")
		writeln(stderr)
		writeln(stderr, "Interactive Starlark REPL.")
		writeln(stderr)
		writeln(stderr, "With no arguments, starts an interactive read-eval-print loop.")
		writeln(stderr, "With a file argument, executes the file and exits.")
		writeln(stderr)
		writeln(stderr, "Built-in modules: json, math, time")
		writeln(stderr)
		writeln(stderr, "Flags:")
		fs.PrintDefaults()
		writeln(stderr)
		writeln(stderr, "Examples:")
		writeln(stderr, "  skyrepl                     # Start interactive REPL")
		writeln(stderr, "  skyrepl script.star         # Execute file")
		writeln(stderr, "  skyrepl -e '1 + 1'          # Evaluate expression")
		writeln(stderr, "  skyrepl -preload lib.star   # Preload file, then start REPL")
		writeln(stderr)
		writeln(stderr, "REPL shortcuts:")
		writeln(stderr, "  _                           # Value of last expression")
		writeln(stderr, "  Ctrl-C                      # Cancel current input")
		writeln(stderr, "  Ctrl-D                      # Exit REPL")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if versionFlag {
		writef(stdout, "skyrepl %s\n", version.String())
		return 0
	}

	if err := ctx.Err(); err != nil {
		writeln(stderr, err.Error())
		return 1
	}
	opts := &syntax.FileOptions{Recursion: recursion, While: recursion, TopLevelControl: recursion}
	modules := starlark.StringDict{"json": json.Module, "time": time.Module, "math": math.Module}
	globals := starlark.StringDict{"json": json.Module, "time": time.Module, "math": math.Module}
	thread := &starlark.Thread{Load: makeLoader(ctx, opts, modules), Print: func(_ *starlark.Thread, msg string) { writeln(stdout, msg) }}
	thread.SetLocal("context", ctx)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			thread.Cancel(ctx.Err().Error())
		case <-done:
		}
	}()

	// Preload files
	if preloadFlag != "" {
		for _, file := range strings.Split(preloadFlag, ",") {
			file = strings.TrimSpace(file)
			if file == "" {
				continue
			}
			thread.Name = "exec " + file
			fileGlobals, err := starlark.ExecFileOptions(opts, thread, file, nil, globals)
			if err != nil {
				printError(stderr, err)
				return 1
			}
			// Merge into globals
			for k, v := range fileGlobals {
				globals[k] = v
			}
		}
	}

	// Mode: execute expression (-e flag), including an explicitly empty value.
	exprSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "e" {
			exprSet = true
		}
	})
	if exprSet {
		thread.Name = "eval"
		v, err := starlark.EvalOptions(opts, thread, "<expr>", execExpr, globals)
		if err != nil {
			printError(stderr, err)
			return 1
		}
		if v != starlark.None {
			writeln(stdout, v.String())
		}
		if showEnv {
			printEnv(stdout, globals)
		}
		return 0
	}

	// Mode: execute file
	if fs.NArg() == 1 {
		filename := fs.Arg(0)
		thread.Name = "exec " + filename
		var err error
		fileGlobals, err := starlark.ExecFileOptions(opts, thread, filename, nil, globals)
		if err != nil {
			printError(stderr, err)
			return 1
		}
		for k, v := range fileGlobals {
			globals[k] = v
		}
		if showEnv {
			printEnv(stdout, globals)
		}
		return 0
	}

	// Mode: too many args
	if fs.NArg() > 1 {
		writeln(stderr, "skyrepl: expected at most one file argument")
		return 2
	}

	// Use readline for the real terminal, and the supplied reader for embedded use.
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	terminal := false
	if f, ok := stdin.(*os.File); ok {
		terminal = f == os.Stdin && term.IsTerminal(int(f.Fd()))
	}
	if terminal {
		writef(stdout, "skyrepl %s (Starlark REPL)\n", version.String())
		writeln(stdout, "Type expressions to evaluate. Use Ctrl-D or exit() to exit.")
	}
	var rl *readline.Instance
	var cancelInput *readline.CancelableStdin
	var closeOnce sync.Once
	closeTerminal := func() {
		closeOnce.Do(func() {
			if cancelInput != nil {
				_ = cancelInput.Close()
			}
			if rl != nil {
				_ = rl.Close()
			}
		})
	}
	if terminal {
		var err error
		cancelInput = readline.NewCancelableStdin(stdin)
		rl, err = readline.NewEx(&readline.Config{Prompt: ">>> ", Stdin: cancelInput, Stdout: stdout, Stderr: stderr})
		if err != nil {
			_ = cancelInput.Close()
			printError(stderr, err)
			return 1
		}
		defer closeTerminal()
		stopClose := context.AfterFunc(ctx, closeTerminal)
		defer stopClose()
	}
	exitRequested := &atomic.Bool{}
	if terminal {
		sigChan := make(chan os.Signal, 2)
		signal.Notify(sigChan, os.Interrupt)
		signalDone := make(chan struct{})
		signalExited := make(chan struct{})
		defer func() { signal.Stop(sigChan); close(signalDone); <-signalExited }()
		go func() {
			defer close(signalExited)
			var last gosystime.Time
			for {
				select {
				case <-signalDone:
					return
				case <-sigChan:
					now := gosystime.Now()
					if now.Sub(last) < 500*gosystime.Millisecond {
						exitRequested.Store(true)
						closeTerminal()
					}
					last = now
					thread.Cancel("interrupted")
				}
			}
		}()
	}

	exitFn := starlark.NewBuiltin("exit", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		if err := starlark.UnpackArgs("exit", args, kwargs); err != nil {
			return nil, err
		}
		return nil, errExitREPL
	})
	globals["exit"], globals["quit"] = exitFn, exitFn
	reader := bufio.NewReader(stdin)
	var lastReadInterrupt gosystime.Time
	opts.LoadBindsGlobally = true
	thread.Name = "REPL"
	for !exitRequested.Load() && ctx.Err() == nil {
		thread.Uncancel()
		eof := false
		first := true
		interrupted := false
		f, err := opts.ParseCompoundStmt("<stdin>", func() ([]byte, error) {
			if terminal {
				if first {
					rl.SetPrompt(">>> ")
				} else {
					rl.SetPrompt("... ")
				}
				first = false
				line, readErr := rl.Readline()
				if errors.Is(readErr, readline.ErrInterrupt) {
					interrupted = true
					now := gosystime.Now()
					if now.Sub(lastReadInterrupt) < 500*gosystime.Millisecond {
						exitRequested.Store(true)
					}
					lastReadInterrupt = now
				}
				if readErr == io.EOF {
					eof = true
				}
				if readErr != nil {
					return nil, readErr
				}
				return []byte(line + "\n"), nil
			}
			first = false
			line, readErr := reader.ReadString('\n')
			if readErr == io.EOF {
				eof = true
				if line != "" {
					return []byte(line + "\n"), nil
				}
			}
			return []byte(line), readErr
		})
		if interrupted {
			continue
		}

		if exitRequested.Load() || ctx.Err() != nil {
			break
		}
		if err != nil {
			if eof {
				break
			}
			printError(stderr, err)
			continue
		}
		if len(f.Stmts) == 1 {
			if expr, ok := f.Stmts[0].(*syntax.ExprStmt); ok {
				v, evalErr := starlark.EvalExprOptions(f.Options, thread, expr.X, globals)
				if errors.Is(evalErr, errExitREPL) {
					break
				}
				if evalErr != nil {
					printError(stderr, evalErr)
				} else {
					globals["_"] = v
					if v != starlark.None {
						writeln(stdout, v.String())
					}
				}
				continue
			}
		}
		if err := starlark.ExecREPLChunk(f, thread, globals); errors.Is(err, errExitREPL) {
			break
		} else if err != nil {
			printError(stderr, err)
		}
	}
	if showEnv {
		printEnv(stdout, globals)
	}
	if ctx.Err() != nil {
		printError(stderr, ctx.Err())
		return 1
	}
	return 0
}

// makeLoader keeps module state local to one invocation and propagates IO and cancellation.
func makeLoader(ctx context.Context, opts *syntax.FileOptions, modules starlark.StringDict) func(*starlark.Thread, string) (starlark.StringDict, error) {
	type entry struct {
		globals starlark.StringDict
		err     error
	}
	cache := make(map[string]*entry)
	var load func(*starlark.Thread, string) (starlark.StringDict, error)
	load = func(parent *starlark.Thread, name string) (starlark.StringDict, error) {
		if cached, exists := cache[name]; exists {
			if cached == nil {
				return nil, fmt.Errorf("cycle in load graph: %s", name)
			}
			return cached.globals, cached.err
		}
		cache[name] = nil
		child := &starlark.Thread{Name: "exec " + name, Load: load, Print: parent.Print}
		child.SetLocal("context", ctx)
		stop := context.AfterFunc(ctx, func() { child.Cancel(ctx.Err().Error()) })
		globals, err := starlark.ExecFileOptions(opts, child, name, nil, modules)
		stop()
		cache[name] = &entry{globals: globals, err: err}
		return globals, err
	}
	return load
}

var errExitREPL = errors.New("exit REPL")

func printError(w io.Writer, err error) {
	var evalErr *starlark.EvalError
	if errors.As(err, &evalErr) {
		writeln(w, evalErr.Backtrace())
		return
	}
	writeln(w, err.Error())
}

func printEnv(w io.Writer, globals starlark.StringDict) {
	for _, name := range globals.Keys() {
		value := globals[name]
		builtinModule := (name == "json" && value == json.Module) || (name == "time" && value == time.Module) || (name == "math" && value == math.Module)
		if !strings.HasPrefix(name, "_") && !builtinModule && name != "exit" && name != "quit" {
			writef(w, "%s = %s\n", name, globals[name])
		}
	}
}

// Helper functions for writing output.
// Write errors are intentionally ignored because:
//  1. These functions write to stdout/stderr where there's no reasonable recovery
//     if the terminal/pipe is broken (EPIPE, etc.)
//  2. If we can't write error messages, we can't report the write failure either
//  3. The exit code still reflects the actual operation status
func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func writeln(w io.Writer, args ...any) {
	_, _ = fmt.Fprintln(w, args...)
}
