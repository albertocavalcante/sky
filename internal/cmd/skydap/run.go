// Package skydap implements the Starlark Debug Adapter Protocol (DAP) CLI server.
package skydap

import (
	"context"
	"flag"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/albertocavalcante/dap-go/server"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/starlark/debugger"
	"github.com/albertocavalcante/sky/internal/version"
)

const (
	exitOK    = 0
	exitError = 1
)

// Run executes skydap with os.Stdin/os.Stdout/os.Stderr and cancels cleanly on
// interrupt or termination signals.
func Run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return RunWithIO(ctx, args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO executes skydap with explicit streams for testing.
func RunWithIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		versionFlag              bool
		listenAddr               string
		persist                  bool
		allowRemoteUnsafe        bool
		attachBuck2              bool
		guardBuck2Logpoints      bool
		buck2Trigger, buck2Label string
		buck2Bin                 string
		buck2Cwd                 string
	)

	fs := flag.NewFlagSet("skydap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")
	fs.StringVar(&listenAddr, "listen", "", "listen on TCP address (e.g. 127.0.0.1:0) instead of stdio")
	fs.BoolVar(&persist, "persist", false, "keep accepting sequential TCP clients when --listen is set")
	fs.BoolVar(&allowRemoteUnsafe, "allow-remote-unsafe", false, "allow --listen to bind non-loopback addresses (unsafe)")
	fs.BoolVar(&attachBuck2, "attach-buck2", false, "bridge DAP to `buck2 starlark debug-attach` via dap-go/proxy")
	fs.BoolVar(&guardBuck2Logpoints, "guard-buck2-logpoints", false, "reject logpoints when the attached Buck2 daemon does not advertise support")
	fs.StringVar(&buck2Trigger, "buck2-trigger", "", "run targets, build or bxl once after Buck2 debugger configuration (stdio only)")
	fs.StringVar(&buck2Label, "buck2-label", "", "one explicit label for --buck2-trigger (requires -- --isolation-dir NAME)")
	fs.StringVar(&buck2Bin, "buck2", "buck2", "path or name of the buck2 executable for --attach-buck2")
	fs.StringVar(&buck2Cwd, "buck2-cwd", "", "working directory for `buck2 starlark debug-attach`")

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skydap [flags] [-- buck2-args...]")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Starlark Debug Adapter Protocol (DAP) server.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "By default, communicates over stdio using DAP JSON-RPC framing.")
		cli.Writeln(stderr, "Pass --listen=127.0.0.1:0 to serve a single DAP client over TCP (add --persist for sequential sessions).")
		cli.Writeln(stderr, "Pass --attach-buck2 to bridge DAP to `buck2 starlark debug-attach`.")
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

	if persist && listenAddr == "" {
		cli.Writeln(stderr, "skydap: --persist requires --listen")
		return exitError
	}
	if allowRemoteUnsafe && listenAddr == "" {
		cli.Writeln(stderr, "skydap: --allow-remote-unsafe requires --listen")
		return exitError
	}

	if (buck2Trigger != "" || buck2Label != "") && (!attachBuck2 || listenAddr != "") {
		cli.Writeln(stderr, "skydap: --buck2-trigger and --buck2-label require --attach-buck2 over stdio")
		return exitError
	}
	if guardBuck2Logpoints && !attachBuck2 {
		cli.Writeln(stderr, "skydap: --guard-buck2-logpoints requires --attach-buck2")
		return exitError
	}
	if attachBuck2 {
		if persist {
			cli.Writeln(stderr, "skydap: --persist is not supported with --attach-buck2")
			return exitError
		}
		if listenAddr != "" && !allowRemoteUnsafe {
			if err := server.ValidateLoopbackAddr(listenAddr); err != nil {
				cli.Writef(stderr, "skydap: %v\n", err)
				return exitError
			}
		}
		plan, err := planBuck2(buck2Trigger, buck2Label, fs.Args())
		if err != nil {
			cli.Writef(stderr, "skydap: %v\n", err)
			return exitError
		}
		if err := runBuck2Attach(ctx, buck2Bin, buck2Cwd, plan, listenAddr, guardBuck2Logpoints, stdin, stdout, stderr); err != nil && ctx.Err() == nil {
			cli.Writef(stderr, "skydap: %v\n", err)
			return exitError
		}
		return exitOK
	}

	if listenAddr != "" {
		opts := []server.ListenOption{
			server.WithAllowRemote(allowRemoteUnsafe),
			server.WithOnListen(func(addr net.Addr) {
				cli.Writef(stdout, "DAP server listening at: %s\n", addr.String())
			}),
		}
		factory := func() server.Handler { return debugger.NewAdapter() }
		var err error
		if persist {
			err = server.ListenAndServeMulti(ctx, listenAddr, factory, opts...)
		} else {
			err = server.ListenAndServeOnce(ctx, listenAddr, factory, opts...)
		}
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
