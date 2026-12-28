package skyls

import (
	"context"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/lsp"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/version"
)

// Exit codes
const (
	exitOK    = 0
	exitError = 1
)

// reserve is never read or written. It normally takes address space and no memory.
var reserve []byte

// reserveHeap makes the garbage collector run less often. A cycle starts when the heap
// has doubled since the last one. For the few megabytes that a small workspace needs,
// that is several times per edit. The reserve counts as part of the heap, so each cycle
// waits for 8 MB more garbage. Someone who sets GOGC or GOMEMLIMIT gets what they asked
// for, without the reserve.
var reserveHeap = sync.OnceFunc(func() {
	if os.Getenv("GOGC") == "" && os.Getenv("GOMEMLIMIT") == "" {
		allocateAfterCollection(&reserve, 8<<20)
	}
})

// allocateAfterCollection allocates a block after the next garbage collection. The block
// starts a collection itself, and the server usually answers "initialize" before the
// first one.
func allocateAfterCollection(block *[]byte, size int) {
	type cycle struct{ _ [16]byte }
	runtime.SetFinalizer(&cycle{}, func(*cycle) { *block = make([]byte, size) })
}

// Run executes skyls with the given arguments.
func Run(args []string) int {
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for testing.
func RunWithIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		versionFlag bool
		verboseFlag bool
	)

	fs := flag.NewFlagSet("skyls", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")
	fs.BoolVar(&verboseFlag, "v", false, "verbose logging to stderr")

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skyls [flags]")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Starlark Language Server Protocol (LSP) implementation.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "The server communicates over stdio using JSON-RPC 2.0.")
		cli.Writeln(stderr, "Configure your editor to launch this binary as an LSP server.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Features:")
		cli.Writeln(stderr, "  - Hover documentation")
		cli.Writeln(stderr, "  - Go to definition")
		cli.Writeln(stderr, "  - Document symbols")
		cli.Writeln(stderr, "  - Code completion")
		cli.Writeln(stderr, "  - Formatting (via skyfmt)")
		cli.Writeln(stderr, "  - Diagnostics (via skylint, skycheck)")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Flags:")
		fs.PrintDefaults()
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Editor Configuration:")
		cli.Writeln(stderr, "  VS Code:  Install Starlark extension, set skyls as server")
		cli.Writeln(stderr, "  Neovim:   Use nvim-lspconfig with custom server config")
		cli.Writeln(stderr, "  Helix:    Add to languages.toml")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if versionFlag {
		cli.Writef(stdout, "skyls %s\n", version.String())
		return exitOK
	}

	reserveHeap()

	// Logging is scoped to this invocation, including server and transport.
	logWriter := io.Writer(io.Discard)
	if verboseFlag {
		logWriter = stderr
	}
	logger := log.New(logWriter, "", log.Ltime|log.Lshortfile)
	// A canceled diagnostic may still unwind after the connection returns.
	// SetOutput synchronizes with any in-flight log write and disconnects the
	// caller-owned stream before RunWithIO returns.
	defer logger.SetOutput(io.Discard)

	// Create context with cancellation for clean shutdown
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Create server
	server, err := lsp.NewProjectServer(cancel, dialects.NewProvider(), logger)
	if err != nil {
		cli.Writef(stderr, "skyls: %v\n", err)
		return exitError
	}

	// Create stdio connection
	rwc := &stdioConn{
		Reader: stdin,
		Writer: stdout,
	}

	conn := lsp.NewConnWithLogger(rwc, server, logger)
	server.SetConn(conn)

	logger.Printf("skyls: starting server")

	// Run the server
	// Run returns on EOF, error, or when "exit" cancels ctx, and waits for
	// in-flight handlers before returning.
	err = conn.Run(ctx)
	server.StopBackground()

	// Undelivered output (client not reading, broken pipe) is always a
	// failure, even after a clean exit handshake.
	if errors.Is(err, lsp.ErrOutput) {
		cli.Writef(stderr, "skyls: %v\n", err)
		return exitError
	}

	// Per the LSP spec, exit after shutdown is 0, otherwise 1.
	if code, exited := server.ExitStatus(); exited {
		logger.Printf("skyls: server stopped (exit code %d)", code)
		return code
	}
	if err != nil && ctx.Err() == nil {
		cli.Writef(stderr, "skyls: %v\n", err)
		return exitError
	}

	logger.Printf("skyls: server stopped")
	return exitOK
}

// stdioConn wraps stdin/stdout as an io.ReadWriteCloser.
type stdioConn struct {
	io.Reader
	io.Writer
}

// Close interrupts a blocked read on stdin (when it is closable) so the
// connection's reader goroutine can finish, and, where the writer supports
// deadlines (pipes and sockets), a blocked write on stdout. A plain blocking
// stdout cannot be interrupted; the process exits with an error instead.
func (s *stdioConn) Close() error {
	if d, ok := s.Writer.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = d.SetWriteDeadline(time.Now())
	}
	if c, ok := s.Reader.(io.Closer); ok {
		return c.Close()
	}
	return nil
}
