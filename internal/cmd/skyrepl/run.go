package skyrepl

import (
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

	"github.com/albertocavalcante/sky/internal/cli"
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
	fs.BoolVar(&recursion, "recursion", false, "allow recursion, and while statements (a starlark-go extension, not in the Starlark spec)")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skyrepl [flags] [file]")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Interactive Starlark REPL.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "With no arguments, starts an interactive read-eval-print loop.")
		cli.Writeln(stderr, "With a file argument, executes the file and exits.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Built-in modules: json, math, time")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Flags:")
		fs.PrintDefaults()
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Examples:")
		cli.Writeln(stderr, "  skyrepl                     # Start interactive REPL")
		cli.Writeln(stderr, "  skyrepl script.star         # Execute file")
		cli.Writeln(stderr, "  skyrepl -e '1 + 1'          # Evaluate expression")
		cli.Writeln(stderr, "  skyrepl -preload lib.star   # Preload file, then start REPL")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "REPL shortcuts:")
		cli.Writeln(stderr, "  _                           # Value of last expression")
		cli.Writeln(stderr, "  Ctrl-C                      # Cancel current input")
		cli.Writeln(stderr, "  Ctrl-D                      # Exit REPL")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if versionFlag {
		cli.Writef(stdout, "skyrepl %s\n", version.String())
		return 0
	}

	if err := ctx.Err(); err != nil {
		cli.Writeln(stderr, err.Error())
		return 1
	}
	opts := &syntax.FileOptions{Recursion: recursion, While: recursion}
	modules := starlark.StringDict{"json": json.Module, "time": time.Module, "math": math.Module}
	globals := starlark.StringDict{"json": json.Module, "time": time.Module, "math": math.Module}
	running := &interrupts{}
	thread := &starlark.Thread{Load: makeLoader(ctx, opts, modules, running), Print: func(_ *starlark.Thread, msg string) { cli.Writeln(stdout, msg) }}
	thread.SetLocal("context", ctx)
	running.add(thread)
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
			cli.Writeln(stdout, v.String())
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
		cli.Writeln(stderr, "skyrepl: expected at most one file argument")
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
	exitFn := starlark.NewBuiltin("exit", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		if err := starlark.UnpackArgs("exit", args, kwargs); err != nil {
			return nil, err
		}
		return nil, errExitREPL
	})
	globals["exit"], globals["quit"] = exitFn, exitFn
	replOpts := *opts
	replOpts.LoadBindsGlobally = true
	thread.Name = "REPL"
	if !terminal {
		err := runBatch(ctx, &replOpts, thread, globals, stdin, stdout)
		if err != nil {
			printError(stderr, err)
			return 1
		}
		if showEnv {
			printEnv(stdout, globals)
		}
		return 0
	}
	cli.Writef(stdout, "skyrepl %s (Starlark REPL)\n", version.String())
	cli.Writeln(stdout, "Type expressions to evaluate. Use Ctrl-D or exit() to exit.")
	cancelInput := readline.NewCancelableStdin(stdin)
	rl, err := readline.NewEx(&readline.Config{Prompt: ">>> ", Stdin: cancelInput, Stdout: stdout, Stderr: stderr})
	if err != nil {
		_ = cancelInput.Close()
		printError(stderr, err)
		return 1
	}
	var closeOnce sync.Once
	closeTerminal := func() {
		closeOnce.Do(func() {
			_ = cancelInput.Close()
			_ = rl.Close()
		})
	}
	defer closeTerminal()
	stopClose := context.AfterFunc(ctx, closeTerminal)
	defer stopClose()

	exitRequested := &atomic.Bool{}
	sigChan := make(chan os.Signal, 2)
	signal.Notify(sigChan, os.Interrupt)
	signalDone := make(chan struct{})
	signalExited := make(chan struct{})
	defer func() {
		signal.Stop(sigChan)
		close(signalDone)
		<-signalExited
	}()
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
				running.interrupt()
			}
		}
	}()

	var lastReadInterrupt gosystime.Time
	for !exitRequested.Load() && ctx.Err() == nil {
		running.reset()
		eof := false
		first := true
		interrupted := false
		f, err := replOpts.ParseCompoundStmt("<stdin>", func() ([]byte, error) {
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
		if err := runChunk(f, thread, globals, stdout); errors.Is(err, errExitREPL) {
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

// runBatch parses and resolves the complete stream as one file, allowing
// forward references and retaining REPL expression output and reassignment.
func runBatch(ctx context.Context, opts *syntax.FileOptions, thread *starlark.Thread, globals starlark.StringDict, stdin io.Reader, stdout io.Writer) error {
	batchOpts := *opts
	batchOpts.GlobalReassign = true
	file, err := batchOpts.Parse("<stdin>", stdin, 0)
	if err != nil {
		return err
	}
	// Choose a private helper name that cannot collide with user code.
	names := make(map[string]bool)
	syntax.Walk(file, func(node syntax.Node) bool {
		if ident, ok := node.(*syntax.Ident); ok {
			names[ident.Name] = true
		}
		return true
	})
	emit := "__skyrepl_expression"
	for names[emit] || globals.Has(emit) {
		emit += "_"
	}
	globals[emit] = starlark.NewBuiltin(emit, func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		value := args[0]
		if value != starlark.None {
			cli.Writeln(stdout, value.String())
		}
		return value, nil
	})
	defer delete(globals, emit)
	// Replace each top-level expression with an assignment of its displayed
	// value to _, so later statements see the same last result as in the REPL.
	for i, stmt := range file.Stmts {
		if expr, ok := stmt.(*syntax.ExprStmt); ok {
			start, end := expr.Span()
			file.Stmts[i] = &syntax.AssignStmt{
				OpPos: start, Op: syntax.EQ,
				LHS: &syntax.Ident{NamePos: start, Name: "_"},
				RHS: &syntax.CallExpr{
					Fn:     &syntax.Ident{NamePos: start, Name: emit},
					Lparen: start, Args: []syntax.Expr{expr.X}, Rparen: end,
				},
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := starlark.ExecREPLChunk(file, thread, globals); err != nil && !errors.Is(err, errExitREPL) {
		return err
	}
	return ctx.Err()
}

func runChunk(file *syntax.File, thread *starlark.Thread, globals starlark.StringDict, stdout io.Writer) error {
	if len(file.Stmts) == 1 {
		if expr, ok := file.Stmts[0].(*syntax.ExprStmt); ok {
			value, err := starlark.EvalExprOptions(file.Options, thread, expr.X, globals)
			if err != nil {
				return err
			}
			globals["_"] = value
			if value != starlark.None {
				cli.Writeln(stdout, value.String())
			}
			return nil
		}
	}
	return starlark.ExecREPLChunk(file, thread, globals)
}

// makeLoader keeps module state local to one invocation and propagates IO and
// cancellation. A module stopped by an interrupt runs again when next loaded.
func makeLoader(ctx context.Context, opts *syntax.FileOptions, modules starlark.StringDict, running *interrupts) func(*starlark.Thread, string) (starlark.StringDict, error) {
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
		running.add(child)
		globals, err := starlark.ExecFileOptions(opts, child, name, nil, modules)
		interrupted := running.remove(child)
		stop()
		if err != nil && interrupted {
			delete(cache, name)
			return nil, err
		}
		cache[name] = &entry{globals: globals, err: err}
		return globals, err
	}
	return load
}

var errExitREPL = errors.New("exit REPL")

func printError(w io.Writer, err error) {
	var evalErr *starlark.EvalError
	if errors.As(err, &evalErr) {
		cli.Writeln(w, evalErr.Backtrace())
		return
	}
	cli.Writeln(w, err.Error())
}

func printEnv(w io.Writer, globals starlark.StringDict) {
	for _, name := range globals.Keys() {
		value := globals[name]
		builtinModule := (name == "json" && value == json.Module) || (name == "time" && value == time.Module) || (name == "math" && value == math.Module)
		if !strings.HasPrefix(name, "_") && !builtinModule && name != "exit" && name != "quit" {
			cli.Writef(w, "%s = %s\n", name, globals[name])
		}
	}
}
