// Package skydap implements the Starlark Debug Adapter Protocol (DAP) CLI server.
package skydap

import (
	"context"
	"flag"
	"io"
	"net"
	"os"

	"github.com/albertocavalcante/dap-go/server"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/starlark/debugger"
	"github.com/albertocavalcante/sky/internal/version"
)

const (
	exitOK    = 0
	exitError = 1
)

// Run executes skydap with os.Stdin/os.Stdout/os.Stderr.
func Run(args []string) int {
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO executes skydap with explicit streams for testing.
func RunWithIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		versionFlag bool
		listenAddr  string
	)

	fs := flag.NewFlagSet("skydap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")
	fs.StringVar(&listenAddr, "listen", "", "listen on TCP address (e.g. 127.0.0.1:0) instead of stdio")

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skydap [flags]")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Starlark Debug Adapter Protocol (DAP) server.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "By default, communicates over stdio using DAP JSON-RPC framing.")
		cli.Writeln(stderr, "Pass --listen=127.0.0.1:0 to serve a single DAP client over TCP.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Flags:")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if versionFlag {
		cli.Writef(stdout, "skydap %s\n", version.String())
		return exitOK
	}

	if listenAddr != "" {
		err := server.ListenAndServe(
			ctx,
			listenAddr,
			func() server.Handler { return debugger.NewAdapter() },
			func(addr net.Addr) {
				cli.Writef(stdout, "DAP server listening at: %s\n", addr.String())
			},
		)
		if err != nil && ctx.Err() == nil {
			cli.Writef(stderr, "skydap: %v\n", err)
			return exitError
		}
		return exitOK
	}

	if err := server.ServeStreams(ctx, stdin, stdout, debugger.NewAdapter()); err != nil && ctx.Err() == nil {
		cli.Writef(stderr, "skydap: %v\n", err)
		return exitError
	}
	return exitOK
}
