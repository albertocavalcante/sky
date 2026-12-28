package skydap_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
