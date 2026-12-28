package skydap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/albertocavalcante/dap-go/proxy"
	"github.com/albertocavalcante/sky/internal/cli"
)

const (
	buck2StderrChunkBytes = 4 * 1024
	buck2StderrTailBytes  = 4 * 1024
	buck2GracefulTimeout  = 2 * time.Second
	buck2StderrDrainWait  = 250 * time.Millisecond
)

type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (tb *tailBuffer) Write(p []byte) {
	if tb.max <= 0 || len(p) == 0 {
		return
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if len(p) >= tb.max {
		tb.buf = append(tb.buf[:0], p[len(p)-tb.max:]...)
		return
	}
	overflow := len(tb.buf) + len(p) - tb.max
	if overflow > 0 {
		copy(tb.buf, tb.buf[overflow:])
		tb.buf = tb.buf[:len(tb.buf)-overflow]
	}
	tb.buf = append(tb.buf, p...)
}

func (tb *tailBuffer) String() string {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return strings.TrimSpace(string(tb.buf))
}

func runBuck2Attach(
	ctx context.Context,
	buck2Bin, buck2Cwd string,
	extraArgs []string,
	listenAddr string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) error {
	if listenAddr == "" {
		return bridgeBuck2Session(ctx, buck2Bin, buck2Cwd, extraArgs, stdin, stdout, stderr)
	}

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", listenAddr)
	if err != nil {
		return err
	}
	stopClose := context.AfterFunc(ctx, func() {
		_ = ln.Close()
	})
	defer stopClose()

	cli.Writef(stdout, "DAP server listening at: %s\n", ln.Addr().String())

	conn, err := ln.Accept()
	_ = ln.Close()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	defer func() { _ = conn.Close() }()

	return bridgeBuck2Session(ctx, buck2Bin, buck2Cwd, extraArgs, conn, conn, stderr)
}

func bridgeBuck2Session(
	ctx context.Context,
	buck2Bin, buck2Cwd string,
	extraArgs []string,
	clientR io.Reader,
	clientW io.Writer,
	stderr io.Writer,
) error {
	bridgeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmdArgs := make([]string, 0, 2+len(extraArgs))
	cmdArgs = append(cmdArgs, "starlark", "debug-attach")
	cmdArgs = append(cmdArgs, extraArgs...)

	cmd := exec.CommandContext(bridgeCtx, buck2Bin, cmdArgs...)
	// Ensure cmd.Wait does not hang indefinitely if a descendant inherits pipes.
	cmd.WaitDelay = buck2GracefulTimeout
	if buck2Cwd != "" {
		cmd.Dir = buck2Cwd
	}

	backendIn, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("buck2 stdin pipe: %w", err)
	}
	backendOut, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("buck2 stdout pipe: %w", err)
	}
	backendErr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("buck2 stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s starlark debug-attach: %w", buck2Bin, err)
	}

	bridge := proxy.New(clientW, backendIn)
	stderrTail := &tailBuffer{max: buck2StderrTailBytes}

	// Drain stderr in bounded chunks so arbitrarily long lines without newlines
	// never stall the pipe or terminate draining.
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		buf := make([]byte, buck2StderrChunkBytes)
		for {
			n, rerr := backendErr.Read(buf)
			if n > 0 {
				chunk := string(buf[:n])
				stderrTail.Write(buf[:n])
				if sendErr := bridge.SendClientOutput("stderr", chunk); sendErr != nil {
					_, _ = io.WriteString(stderr, chunk)
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	runErr := bridge.Run(bridgeCtx, clientR, backendOut)
	_ = backendIn.Close()

	// Reap the direct child promptly without waiting on stderrDone first (a
	// descendant may still hold the stderr fd open).
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	select {
	case waitErr = <-waitCh:
	case <-time.After(buck2GracefulTimeout):
		cancel()
		_ = backendErr.Close()
		select {
		case waitErr = <-waitCh:
		case <-time.After(buck2GracefulTimeout):
		}
	}

	// Give stderr forwarder a bounded moment to flush remaining buffered bytes,
	// then close the pipe so it cannot outlive the session.
	select {
	case <-stderrDone:
	case <-time.After(buck2StderrDrainWait):
		_ = backendErr.Close()
		select {
		case <-stderrDone:
		case <-time.After(buck2StderrDrainWait):
		}
	}

	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		return runErr
	}
	if waitErr != nil && ctx.Err() == nil && bridgeCtx.Err() == nil {
		if tail := stderrTail.String(); tail != "" {
			return fmt.Errorf("%s starlark debug-attach: %w\n%s", buck2Bin, waitErr, tail)
		}
		return fmt.Errorf("%s starlark debug-attach: %w", buck2Bin, waitErr)
	}
	return nil
}
