package skydap_test

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/sky/internal/cmd/skydap"
	"github.com/google/go-dap"
)

type pipeRWC struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p *pipeRWC) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *pipeRWC) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeRWC) Close() error {
	_ = p.w.Close()
	return p.r.Close()
}

func TestRunWithIO_VersionAndHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := skydap.RunWithIO(t.Context(), []string{"-version"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("-version returned %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "skydap") {
		t.Fatalf("-version output = %q, want skydap", stdout.String())
	}
}

func TestRunWithIO_StdioSession(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "hello.star")
	if err := os.WriteFile(prog, []byte("msg = 'hi from skydap'\nprint(msg)\n"), 0o600); err != nil {
		t.Fatalf("write script: %v", err)
	}

	srvIn, cliOut := io.Pipe()
	cliIn, srvOut := io.Pipe()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- skydap.RunWithIO(ctx, nil, srvIn, srvOut, &stderr)
		_ = srvOut.Close()
	}()

	c := daptest.NewClient(&pipeRWC{r: cliIn, w: cliOut})
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})
	c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 2})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	ev := c.Evaluate(t, "msg", 0, "repl")
	if ev.Body.Result != `"hi from skydap"` {
		t.Fatalf("eval(msg) = %q, want %q", ev.Body.Result, `"hi from skydap"`)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, outputs := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	found := false
	for _, o := range outputs {
		if o.Category == "stdout" && strings.Contains(o.Output, "hi from skydap") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected stdout containing 'hi from skydap', got %+v", outputs)
	}

	c.Disconnect(t, false)
	_ = cliOut.Close()
	_ = cliIn.Close()

	if code := <-done; code != 0 {
		t.Fatalf("skydap exited %d, stderr=%s", code, stderr.String())
	}
}

func TestRunWithIO_TCPListen(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "tcp.star")
	if err := os.WriteFile(prog, []byte("val = 6 * 7\nprint(val)\n"), 0o600); err != nil {
		t.Fatalf("write script: %v", err)
	}

	outR, outW := io.Pipe()
	var stderr bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan int, 1)
	go func() {
		done <- skydap.RunWithIO(ctx, []string{"--listen=127.0.0.1:0"}, nil, outW, &stderr)
		_ = outW.Close()
	}()

	buf := make([]byte, 256)
	n, err := outR.Read(buf)
	if err != nil {
		t.Fatalf("read listening banner: %v", err)
	}
	banner := strings.TrimSpace(string(buf[:n]))
	const prefix = "DAP server listening at: "
	if !strings.HasPrefix(banner, prefix) {
		t.Fatalf("unexpected banner %q", banner)
	}
	addr := strings.TrimPrefix(banner, prefix)

	c := daptest.Dial(t, addr)
	c.Initialize(t)
	c.ExpectInitialized(t)
	c.Launch(t, map[string]any{"program": prog})
	c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 2})
	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	ev := c.Evaluate(t, "val", 0, "repl")
	if ev.Body.Result != "42" {
		t.Fatalf("eval(val) = %q, want 42", ev.Body.Result)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
	_ = outR.Close()

	if code := <-done; code != 0 {
		t.Fatalf("skydap --listen exited %d, stderr=%s", code, stderr.String())
	}
}

func readListenAddr(t *testing.T, r io.Reader) string {
	t.Helper()
	buf := make([]byte, 256)
	n, err := r.Read(buf)
	if err != nil {
		t.Fatalf("read listening banner: %v", err)
	}
	banner := strings.TrimSpace(string(buf[:n]))
	const prefix = "DAP server listening at: "
	if !strings.HasPrefix(banner, prefix) {
		t.Fatalf("unexpected banner %q", banner)
	}
	return strings.TrimPrefix(banner, prefix)
}

func TestRunWithIO_TCPListenOneShotMalformedFrameReturnsError(t *testing.T) {
	outR, outW := io.Pipe()
	var stderr bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan int, 1)
	go func() {
		done <- skydap.RunWithIO(ctx, []string{"--listen=127.0.0.1:0"}, nil, outW, &stderr)
		_ = outW.Close()
	}()

	addr := readListenAddr(t, outR)
	var d net.Dialer
	d.Timeout = time.Second
	conn, err := d.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n")
	_ = conn.Close()
	_ = outR.Close()

	code := <-done
	if code == 0 {
		t.Fatalf("expected nonzero exit for malformed frame on one-shot --listen, got 0 (stderr=%q)", stderr.String())
	}
	if !strings.Contains(stderr.String(), "skydap:") {
		t.Fatalf("expected diagnostic on stderr, got %q", stderr.String())
	}
}

func TestRunWithIO_TCPListenPersistContinuesAfterMalformedFrame(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "persist.star")
	if err := os.WriteFile(prog, []byte("val = 6 * 7\nprint(val)\n"), 0o600); err != nil {
		t.Fatalf("write script: %v", err)
	}

	outR, outW := io.Pipe()
	var stderr bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan int, 1)
	go func() {
		done <- skydap.RunWithIO(ctx, []string{"--listen=127.0.0.1:0", "--persist"}, nil, outW, &stderr)
		_ = outW.Close()
	}()

	addr := readListenAddr(t, outR)

	// Send a malformed first client and wait for the server to close it.
	var d net.Dialer
	d.Timeout = time.Second
	badConn, err := d.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial bad client: %v", err)
	}
	_, _ = io.WriteString(badConn, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n")
	_ = badConn.SetReadDeadline(time.Now().Add(time.Second))
	_, _ = badConn.Read(make([]byte, 16))
	_ = badConn.Close()

	// Serve two sequential DAP sessions after the rejected client.
	for attempt := range 2 {
		c := dialAndInitialize(t, addr)
		c.ExpectInitialized(t)
		c.Launch(t, map[string]any{"program": prog})
		c.ConfigurationDone(t)
		exitCode, _ := c.DrainUntilTerminated(t)
		if exitCode != 0 {
			t.Fatalf("session %d exitCode = %d, want 0", attempt, exitCode)
		}
		c.Disconnect(t, false)
	}

	cancel()
	_ = outR.Close()
	if code := <-done; code != 0 {
		t.Fatalf("skydap --listen --persist exited %d, stderr=%s", code, stderr.String())
	}
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func dialAndInitialize(t *testing.T, addr string) *daptest.Client {
	t.Helper()
	var d net.Dialer
	d.Timeout = time.Second
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, err := d.DialContext(t.Context(), "tcp", addr)
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			initReq := &dap.InitializeRequest{
				Request:   dap.Request{ProtocolMessage: dap.ProtocolMessage{Seq: 1, Type: "request"}, Command: "initialize"},
				Arguments: dap.InitializeRequestArguments{AdapterID: "starlark", LinesStartAt1: true, ColumnsStartAt1: true},
			}
			if werr := dap.WriteProtocolMessage(conn, initReq); werr == nil {
				br := bufio.NewReader(conn)
				if msg, rerr := dap.ReadProtocolMessage(br); rerr == nil {
					if resp, ok := msg.(*dap.InitializeResponse); ok && resp.Success {
						_ = conn.SetDeadline(time.Time{})
						t.Cleanup(func() { _ = conn.Close() })
						return daptest.NewClient(&bufferedConn{Conn: conn, r: br})
					}
				}
			}
			_ = conn.Close()
		}
		if time.Now().After(deadline) {
			t.Fatalf("failed to initialize persistent DAP session at %s before deadline", addr)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestRunWithIO_TCPListenFlagValidation(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"persist_without_listen", []string{"--persist"}, "--persist requires --listen"},
		{"allow_remote_without_listen", []string{"--allow-remote-unsafe"}, "--allow-remote-unsafe requires --listen"},
		{"non_loopback_rejected", []string{"--listen=0.0.0.0:0"}, "non-loopback"},
		{"buck2_non_loopback_rejected", []string{"--attach-buck2", "--listen=0.0.0.0:0"}, "non-loopback"},
		{"guard_without_attach", []string{"--guard-buck2-logpoints"}, "--guard-buck2-logpoints requires --attach-buck2"},
		{"buck2_persist_rejected", []string{"--attach-buck2", "--listen=127.0.0.1:0", "--persist"}, "not supported with --attach-buck2"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := skydap.RunWithIO(t.Context(), tc.args, nil, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("expected nonzero exit for %v, got 0", tc.args)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}
}
