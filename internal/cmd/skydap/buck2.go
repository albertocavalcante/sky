package skydap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/albertocavalcante/dap-go/proxy"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/cmd/skydap/breakpointfilter"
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

func (tb *tailBuffer) Write(p []byte) (int, error) {
	if tb.max <= 0 || len(p) == 0 {
		return len(p), nil
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if len(p) >= tb.max {
		tb.buf = append(tb.buf[:0], p[len(p)-tb.max:]...)
		return len(p), nil
	}
	overflow := len(tb.buf) + len(p) - tb.max
	if overflow > 0 {
		copy(tb.buf, tb.buf[overflow:])
		tb.buf = tb.buf[:len(tb.buf)-overflow]
	}
	tb.buf = append(tb.buf, p...)
	return len(p), nil
}

func (tb *tailBuffer) String() string {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return strings.TrimSpace(string(tb.buf))
}

func runBuck2Attach(
	ctx context.Context,
	buck2Bin, buck2Cwd string,
	plan buck2Plan,
	listenAddr string,
	guardLogpoints bool,
	stdin io.Reader,
	stdout, stderr io.Writer,
) error {
	if plan.trigger != nil {
		dir, err := filepath.Abs(buck2Cwd)
		if err != nil {
			return fmt.Errorf("resolve Buck2 working directory: %w", err)
		}
		buck2Cwd = dir
	}
	if listenAddr == "" {
		return bridgeBuck2Session(ctx, buck2Bin, buck2Cwd, plan, guardLogpoints, stdin, stdout, stderr)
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

	return bridgeBuck2Session(ctx, buck2Bin, buck2Cwd, plan, guardLogpoints, conn, conn, stderr)
}

func bridgeBuck2Session(
	ctx context.Context,
	buck2Bin, buck2Cwd string,
	plan buck2Plan,
	guardLogpoints bool,
	clientR io.Reader,
	clientW io.Writer,
	stderr io.Writer,
) error {
	bridgeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Own stdout and stderr OS pipes explicitly so cmd.Wait never closes our
	// read ends before buffered diagnostic bytes are drained, and so we can
	// monitor direct-child exit concurrently with bridge.Run.
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("buck2 stdout pipe: %w", err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return fmt.Errorf("buck2 stderr pipe: %w", err)
	}

	cmd := exec.CommandContext(bridgeCtx, buck2Bin, plan.attach...)
	cmd.WaitDelay = buck2GracefulTimeout
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if buck2Cwd != "" {
		cmd.Dir = buck2Cwd
	}

	backendIn, err := cmd.StdinPipe()
	if err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		return fmt.Errorf("buck2 stdin pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		return fmt.Errorf("start %s starlark debug-attach: %w", buck2Bin, err)
	}
	// Close parent copies of write ends immediately so EOF is observed once the child closes them.
	_ = stdoutW.Close()
	_ = stderrW.Close()
	defer func() {
		_ = stdoutR.Close()
		_ = stderrR.Close()
	}()

	var clientTransform, backendTransform proxy.Transform
	if guardLogpoints {
		const maxPendingReplacements = 128
		filter := breakpointfilter.New(maxPendingReplacements)
		clientTransform, backendTransform = filter.Client, filter.Backend
	}
	var trigger *managedTrigger
	var triggerCtx context.Context
	if plan.trigger != nil {
		var stop context.CancelFunc
		triggerCtx, stop = context.WithCancel(bridgeCtx)
		trigger = &managedTrigger{cancel: stop, start: make(chan error, 1)}
		clientTransform, backendTransform = trigger.observe(clientTransform, backendTransform)
	}
	bridge := proxy.NewWithTransforms(clientW, backendIn, clientTransform, backendTransform)
	if trigger != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			trigger.run(triggerCtx, bridge, buck2Bin, buck2Cwd, plan.trigger)
		}()
		defer func() {
			trigger.cancel()
			<-done
		}()
	}
	stderrTail := &tailBuffer{max: buck2StderrTailBytes}

	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		forwardStderrUTF8Safe(stderrR, bridge, stderrTail, stderr)
	}()

	// Reap the direct child concurrently; if it exits while a descendant still
	// holds stdout open, give buffered frames a brief drain window then cancel.
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	// Closing an inherited stdin does not interrupt a read that is already
	// blocked. The bridge reads from a pipe that it can close, so it ends with
	// buck2. The copy ends with the client's input, at the latest on exit.
	clientPipeR, clientPipeW := io.Pipe()
	go func() {
		_, err := io.Copy(clientPipeW, clientR)
		_ = clientPipeW.CloseWithError(err)
	}()

	runDone := make(chan error, 1)
	go func() {
		runDone <- bridge.Run(bridgeCtx, clientPipeR, stdoutR)
	}()

	var (
		runErr     error
		waitErr    error
		childDone  bool
		bridgeDone bool
		killed     bool // buck2 was still running when skydap stopped it
	)

	select {
	case runErr = <-runDone:
		bridgeDone = true
	case waitErr = <-waitCh:
		childDone = true
		select {
		case runErr = <-runDone:
			bridgeDone = true
		case <-time.After(buck2StderrDrainWait):
			cancel()
			_ = stdoutR.Close()
			runErr = <-runDone
			bridgeDone = true
		}
	}

	if trigger != nil {
		trigger.cancel()
	}
	_ = backendIn.Close()
	if !bridgeDone {
		runErr = <-runDone
	}

	if !childDone {
		select {
		case waitErr = <-waitCh:
		case <-time.After(buck2GracefulTimeout):
			killed = true
			cancel()
			select {
			case waitErr = <-waitCh:
			case <-time.After(buck2GracefulTimeout):
			}
		}
	}

	// Give stderr forwarder a bounded moment to drain remaining bytes, then
	// close stderrR so a descendant holding the fd cannot stall shutdown.
	select {
	case <-stderrDone:
	case <-time.After(buck2StderrDrainWait):
		_ = stderrR.Close()
		select {
		case <-stderrDone:
		case <-time.After(buck2StderrDrainWait):
		}
	}

	return formatBuck2BridgeError(ctx, killed, buck2Bin, runErr, waitErr, stderrTail.String())
}

// forwardStderrUTF8Safe reads stderr in bounded chunks while carrying up to 3
// trailing incomplete UTF-8 bytes into the next read so multi-byte characters
// straddling chunk boundaries are never replaced with U+FFFD in JSON output.
func forwardStderrUTF8Safe(r io.Reader, bridge *proxy.Bridge, tail *tailBuffer, fallback io.Writer) {
	buf := make([]byte, buck2StderrChunkBytes+utf8.UTFMax)
	carry := 0
	emit := func(p []byte) {
		if len(p) == 0 {
			return
		}
		_, _ = tail.Write(p)
		if err := bridge.SendClientOutput("stderr", string(p)); err != nil {
			_, _ = fallback.Write(p)
		}
	}
	for {
		n, rerr := r.Read(buf[carry : carry+buck2StderrChunkBytes])
		total := carry + n
		if total > 0 {
			validEnd := total
			if rerr == nil {
				validEnd = trimTrailingIncompleteUTF8(buf[:total])
			}
			emit(buf[:validEnd])
			carry = copy(buf, buf[validEnd:total])
		}
		if rerr != nil {
			if carry > 0 {
				emit(buf[:carry])
			}
			return
		}
	}
}

func trimTrailingIncompleteUTF8(p []byte) int {
	// Walk back at most utf8.UTFMax-1 bytes to find a trailing incomplete UTF-8 lead byte.
	limit := min(len(p), utf8.UTFMax-1)
	for back := 1; back <= limit; back++ {
		idx := len(p) - back
		if utf8.RuneStart(p[idx]) {
			if !utf8.FullRune(p[idx:]) {
				return idx
			}
			return len(p)
		}
	}
	return len(p)
}

func formatBuck2BridgeError(ctx context.Context, killed bool, buck2Bin string, runErr, waitErr error, tail string) error {
	if ctx.Err() != nil {
		return nil
	}
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		if waitErr != nil && tail != "" {
			return fmt.Errorf("%s starlark debug-attach: %w (%v)\n%s", buck2Bin, waitErr, runErr, tail)
		}
		if tail != "" {
			return fmt.Errorf("%w\n%s", runErr, tail)
		}
		return runErr
	}
	if waitErr != nil && !killed {
		if tail != "" {
			return fmt.Errorf("%s starlark debug-attach: %w\n%s", buck2Bin, waitErr, tail)
		}
		return fmt.Errorf("%s starlark debug-attach: %w", buck2Bin, waitErr)
	}
	return nil
}
