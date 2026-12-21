package skyls

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/albertocavalcante/sky/internal/lsp"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/version"
)

// Exit codes
const (
	exitOK    = 0
	exitError = 1
)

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
		writeln(stderr, "Usage: skyls [flags]")
		writeln(stderr)
		writeln(stderr, "Starlark Language Server Protocol (LSP) implementation.")
		writeln(stderr)
		writeln(stderr, "The server communicates over stdio using JSON-RPC 2.0.")
		writeln(stderr, "Configure your editor to launch this binary as an LSP server.")
		writeln(stderr)
		writeln(stderr, "Features:")
		writeln(stderr, "  - Hover documentation")
		writeln(stderr, "  - Go to definition")
		writeln(stderr, "  - Document symbols")
		writeln(stderr, "  - Code completion")
		writeln(stderr, "  - Formatting (via skyfmt)")
		writeln(stderr, "  - Diagnostics (via skylint, skycheck)")
		writeln(stderr)
		writeln(stderr, "Flags:")
		fs.PrintDefaults()
		writeln(stderr)
		writeln(stderr, "Editor Configuration:")
		writeln(stderr, "  VS Code:  Install Starlark extension, set skyls as server")
		writeln(stderr, "  Neovim:   Use nvim-lspconfig with custom server config")
		writeln(stderr, "  Helix:    Add to languages.toml")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if versionFlag {
		writef(stdout, "skyls %s\n", version.String())
		return exitOK
	}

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
	server := lsp.NewServerWithDialectAndLogger(cancel, classifier.NewDefaultClassifier(), dialects.NewProvider(), logger)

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
	err := conn.Run(ctx)
	server.StopBackground()

	// Undelivered output (client not reading, broken pipe) is always a
	// failure, even after a clean exit handshake.
	if errors.Is(err, lsp.ErrOutput) {
		writef(stderr, "skyls: %v\n", err)
		return exitError
	}

	// Per the LSP spec, exit after shutdown is 0, otherwise 1.
	if code, exited := server.ExitStatus(); exited {
		logger.Printf("skyls: server stopped (exit code %d)", code)
		return code
	}
	if err != nil && ctx.Err() == nil {
		writef(stderr, "skyls: %v\n", err)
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

func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func writeln(w io.Writer, args ...any) {
	_, _ = fmt.Fprintln(w, args...)
}
