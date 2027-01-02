package skydap_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/dap-go/server"
	"github.com/albertocavalcante/sky/internal/cmd/skydap"
	"github.com/google/go-dap"
)

const (
	buck2HelperEnv      = "SKYDAP_BUCK2_HELPER"
	buck2HelperModeEnv  = "SKYDAP_BUCK2_HELPER_MODE"
	buck2OversizedBytes = 512 * 1024
)

func TestMain(m *testing.M) {
	if os.Getenv(buck2HelperEnv) == "1" {
		os.Exit(runFakeBuck2Helper(os.Args[1:]))
	}
	os.Exit(m.Run())
}

type fakeBuck2Adapter struct {
	server.UnimplementedHandler
	args []string
}

func (f *fakeBuck2Adapter) Initialize(_ context.Context, sess *server.Session, _ *dap.InitializeRequest) (*dap.InitializeResponse, error) {
	sess.Defer(func() {
		_ = sess.SendInitialized()
		_, _ = fmt.Fprintf(os.Stderr, "buck2 post-init args=%s\n", strings.Join(f.args, ","))
	})
	return &dap.InitializeResponse{
		Body: dap.Capabilities{
			SupportsConfigurationDoneRequest: true,
		},
	}, nil
}

func (f *fakeBuck2Adapter) Attach(_ context.Context, _ *server.Session, _ *dap.AttachRequest) (*dap.AttachResponse, error) {
	return &dap.AttachResponse{}, nil
}

// Reproduce a daemon that treats every logpoint as an ordinary stop.
func (f *fakeBuck2Adapter) SetBreakpoints(_ context.Context, _ *server.Session, req *dap.SetBreakpointsRequest) (*dap.SetBreakpointsResponse, error) {
	bps := make([]dap.Breakpoint, len(req.Arguments.Breakpoints))
	for i, bp := range req.Arguments.Breakpoints {
		bps[i] = dap.Breakpoint{Verified: true, Line: bp.Line}
	}
	return &dap.SetBreakpointsResponse{Body: dap.SetBreakpointsResponseBody{Breakpoints: bps}}, nil
}

func (f *fakeBuck2Adapter) Disconnect(_ context.Context, _ *server.Session, _ *dap.DisconnectRequest) (*dap.DisconnectResponse, error) {
	return &dap.DisconnectResponse{}, nil
}

func (f *fakeBuck2Adapter) ConfigurationDone(_ context.Context, _ *server.Session, _ *dap.ConfigurationDoneRequest) (*dap.ConfigurationDoneResponse, error) {
	if os.Getenv(buck2HelperModeEnv) == "reject-config" {
		return nil, fmt.Errorf("configuration rejected")
	}
	return &dap.ConfigurationDoneResponse{}, nil
}

func runFakeBuck2Helper(args []string) int {
	if len(args) > 1 && args[0] == "--isolation-dir=managed" {
		if strings.Join(args[1:], " ") == "targets //:hello" {
			if err := os.WriteFile("triggered", []byte("ok"), 0600); err != nil {
				return 2
			}
			_, _ = fmt.Fprintln(os.Stdout, "target found")
			return 0
		}
		args = args[1:]
	}
	if len(args) < 2 || args[0] != "starlark" || args[1] != "debug-attach" {
		_, _ = fmt.Fprintf(os.Stderr, "unexpected argv: %q\n", args)
		return 2
	}
	switch os.Getenv(buck2HelperModeEnv) {
	case "fail-startup":
		_, _ = fmt.Fprintln(os.Stderr, "buck2 fatal: not inside a buck2 project root")
		return 2
	case "oversized-stderr":
		_, _ = os.Stderr.Write(bytes.Repeat([]byte("X"), 4095))
		_, _ = os.Stderr.Write([]byte("🚀é"))
		_, _ = os.Stderr.Write(bytes.Repeat([]byte("Y"), buck2OversizedBytes))
		_, _ = fmt.Fprintln(os.Stderr, "\nafter-oversized-line")
	default:
		// Emit stderr before initialize to verify dap-go/proxy buffers it until after InitializeResponse.
		_, _ = fmt.Fprintln(os.Stderr, "buck2 pre-init daemon connected")
	}
	if err := server.ServeStreams(context.Background(), os.Stdin, os.Stdout, &fakeBuck2Adapter{args: args}); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "helper error: %v\n", err)
		return 1
	}
	return 0
}

func TestRunWithIO_AttachBuck2Stdio(t *testing.T) {
	t.Run("native", func(t *testing.T) { testBuck2Stdio(t, false) })
	t.Run("guarded", func(t *testing.T) { testBuck2Stdio(t, true) })
}

func testBuck2Stdio(t *testing.T, guarded bool) {
	t.Helper()
	t.Setenv(buck2HelperEnv, "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	srvIn, cliOut := io.Pipe()
	cliIn, srvOut := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var stderr bytes.Buffer
	done := make(chan int, 1)
	args := []string{"--attach-buck2", "--buck2=" + exe, "--buck2-cwd=" + t.TempDir()}
	if guarded {
		args = append(args, "--guard-buck2-logpoints")
	}
	args = append(args, "--", "--isolation-dir=test")
	go func() {
		done <- skydap.RunWithIO(
			ctx,
			args,
			srvIn,
			srvOut,
			&stderr,
		)
		_ = srvIn.Close()
		_ = srvOut.Close()
	}()

	c := daptest.NewClient(&pipeRWC{r: cliIn, w: cliOut})
	initResp := c.Initialize(t)
	if !initResp.Body.SupportsConfigurationDoneRequest {
		t.Fatalf("unexpected initialize capabilities: %+v", initResp.Body)
	}

	// Collect events until we see InitializedEvent and both pre-init + post-init stderr OutputEvents.
	var (
		sawInitialized bool
		stderrOut      strings.Builder
	)
	for !(sawInitialized &&
		strings.Contains(stderrOut.String(), "buck2 pre-init daemon connected") &&
		strings.Contains(stderrOut.String(), "buck2 post-init args=starlark,debug-attach,--isolation-dir=test")) {
		msg := c.ReadMessage(t)
		switch m := msg.(type) {
		case *dap.InitializedEvent:
			sawInitialized = true
		case *dap.OutputEvent:
			if m.Body.Category == "stderr" {
				stderrOut.WriteString(m.Body.Output)
			}
		default:
			t.Fatalf("unexpected message during attach handshake: %T %+v", msg, msg)
		}
	}

	attachSeq := c.Send(t, &dap.AttachRequest{
		Request:   dap.Request{Command: "attach"},
		Arguments: []byte(`{}`),
	})
	attachResp := daptest.ExpectType[*dap.AttachResponse](t, c)
	if attachResp.RequestSeq != attachSeq || !attachResp.Success {
		t.Fatalf("unexpected AttachResponse: %+v", attachResp)
	}

	logpoint := dap.SourceBreakpoint{Line: 2, LogMessage: "x = {x}"}
	line := dap.SourceBreakpoint{Line: 3}
	reply := c.SetBreakpoints(t, "BUCK", logpoint, line).Body.Breakpoints
	if len(reply) != 2 || reply[0].Verified == guarded || reply[0].Line != 2 || !reply[1].Verified || reply[1].Line != 3 {
		t.Fatalf("unexpected mixed replacement: %+v", reply)
	}
	if guarded && !strings.Contains(reply[0].Message, "logpoint") {
		t.Fatalf("missing rejection explanation: %+v", reply[0])
	}
	reply = c.SetBreakpoints(t, "BUCK", logpoint).Body.Breakpoints
	if len(reply) != 1 || reply[0].Verified == guarded {
		t.Fatalf("unexpected logpoint-only replacement: %+v", reply)
	}
	c.Disconnect(t, false)
	_ = cliOut.Close()
	_ = cliIn.Close()

	if code := <-done; code != 0 {
		t.Fatalf("skydap --attach-buck2 exited %d, stderr=%s", code, stderr.String())
	}
}

func TestRunWithIO_AttachBuck2TCP(t *testing.T) {
	t.Setenv(buck2HelperEnv, "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	outR, outW := io.Pipe()
	var stderr bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan int, 1)
	go func() {
		done <- skydap.RunWithIO(
			ctx,
			[]string{"--attach-buck2", "--buck2=" + exe, "--listen=127.0.0.1:0"},
			nil,
			outW,
			&stderr,
		)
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
	var (
		sawInit     bool
		sawPostInit bool
	)
	for !(sawInit && sawPostInit) {
		msg := c.ReadMessage(t)
		switch m := msg.(type) {
		case *dap.InitializedEvent:
			sawInit = true
		case *dap.OutputEvent:
			if strings.Contains(m.Body.Output, "buck2 post-init") {
				sawPostInit = true
			}
		default:
			t.Fatalf("unexpected message before Disconnect: %T %+v", msg, msg)
		}
	}
	c.Disconnect(t, false)
	_ = outR.Close()

	if code := <-done; code != 0 {
		t.Fatalf("skydap --attach-buck2 --listen exited %d, stderr=%s", code, stderr.String())
	}
}

func TestRunWithIO_AttachBuck2OversizedStderrDoesNotStall(t *testing.T) {
	t.Setenv(buck2HelperEnv, "1")
	t.Setenv(buck2HelperModeEnv, "oversized-stderr")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	srvIn, cliOut := io.Pipe()
	cliIn, srvOut := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- skydap.RunWithIO(ctx, []string{"--attach-buck2", "--buck2=" + exe}, srvIn, srvOut, &stderr)
		_ = srvOut.Close()
	}()

	c := daptest.NewClient(&pipeRWC{r: cliIn, w: cliOut})
	c.Initialize(t)

	var (
		sawInit     bool
		sawPostInit bool
		stderrOut   strings.Builder
	)
	for !(sawInit && sawPostInit) {
		msg := c.ReadMessage(t)
		switch m := msg.(type) {
		case *dap.InitializedEvent:
			sawInit = true
		case *dap.OutputEvent:
			stderrOut.WriteString(m.Body.Output)
			if strings.Contains(m.Body.Output, "buck2 post-init") {
				sawPostInit = true
			}
		default:
			t.Fatalf("unexpected message: %T %+v", msg, msg)
		}
	}
	if !strings.Contains(stderrOut.String(), "🚀é") || strings.ContainsRune(stderrOut.String(), '\uFFFD') {
		t.Fatalf("UTF-8 straddling 4 KiB stderr boundary corrupted")
	}

	c.Disconnect(t, false)
	_ = cliOut.Close()
	_ = cliIn.Close()
	if code := <-done; code != 0 {
		t.Fatalf("skydap exited %d, stderr=%s", code, stderr.String())
	}
}

func TestRunWithIO_AttachBuck2StartupFailureSurfacesStderrTail(t *testing.T) {
	t.Setenv(buck2HelperEnv, "1")
	t.Setenv(buck2HelperModeEnv, "fail-startup")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	srvIn, cliOut := io.Pipe()
	defer func() { _ = cliOut.Close() }()
	var stdout, stderr bytes.Buffer

	code := skydap.RunWithIO(t.Context(), []string{"--attach-buck2", "--buck2=" + exe}, srvIn, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected non-zero exit when buck2 fails at startup")
	}
	if !strings.Contains(stderr.String(), "buck2 fatal: not inside a buck2 project root") {
		t.Fatalf("stderr = %q, want startup diagnostic tail", stderr.String())
	}
}

// inheritedStdin acts like a pipe inherited as stdin: closing it does not
// interrupt a read that is already blocked.
type inheritedStdin struct{ io.Reader }

func (inheritedStdin) Close() error { return nil }

// The editor keeps stdin open until skydap exits, so a failure of buck2 must
// end the session by itself.
func TestRunWithIO_AttachBuck2ExitWithOpenStdin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake buck2 is a shell script")
	}
	for _, tc := range []struct{ name, script string }{
		{"exits", "echo 'no daemon' >&2; exit 3"},
		// The child holds buck2's output open until skydap closes its input.
		{"leaves a child behind", "exec 3<&0; cat <&3 & echo 'no daemon' >&2; exit 3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buck2 := filepath.Join(t.TempDir(), "buck2")
			if err := os.WriteFile(buck2, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			stdin, editor := io.Pipe()
			var stdout, stderr bytes.Buffer
			done := make(chan int, 1)
			go func() {
				done <- skydap.RunWithIO(t.Context(), []string{"--attach-buck2", "--buck2=" + buck2}, inheritedStdin{stdin}, &stdout, &stderr)
			}()
			var code int
			select {
			case code = <-done:
			case <-time.After(30 * time.Second): // only reached when it hangs
				t.Error("skydap waits for stdin after buck2 exited")
				_ = editor.Close()
				code = <-done
			}
			_ = editor.Close()
			if code == 0 || !strings.Contains(stderr.String(), "exit status 3") || !strings.Contains(stderr.String(), "no daemon") {
				t.Errorf("exit %d, stderr %q; want a failure with buck2's status and message", code, stderr.String())
			}
		})
	}
}

func TestManagedTrigger(t *testing.T) {
	for _, mode := range []string{"success", "reject-config", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv(buck2HelperEnv, "1")
			t.Setenv(buck2HelperModeEnv, mode)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			ran := func() bool {
				_, err := os.Stat(filepath.Join(dir, "triggered"))
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				return err == nil
			}
			args := []string{"--attach-buck2", "--buck2=" + exe, "--buck2-cwd=" + dir, "--buck2-trigger=targets", "--buck2-label=//:hello", "--guard-buck2-logpoints", "--", "--isolation-dir=managed"}
			srvIn, cliOut := io.Pipe()
			cliIn, srvOut := io.Pipe()
			defer func() { _ = cliOut.Close() }()
			defer func() { _ = cliIn.Close() }()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			done := make(chan int, 1)
			var stderr bytes.Buffer
			go func() {
				defer func() { _ = srvIn.Close() }()
				defer func() { _ = srvOut.Close() }()
				done <- skydap.RunWithIO(ctx, args, srvIn, srvOut, &stderr)
			}()
			c := daptest.NewClient(&pipeRWC{r: cliIn, w: cliOut})
			c.Initialize(t)
			c.Send(t, &dap.AttachRequest{Request: dap.Request{Command: "attach"}, Arguments: []byte(`{}`)})
			for {
				if resp, ok := c.ReadMessage(t).(*dap.AttachResponse); ok && resp.Success {
					break
				}
			}
			if ran() {
				t.Fatal("command ran before configuration")
			}
			if mode != "disconnect" {
				c.Send(t, &dap.ConfigurationDoneRequest{Request: dap.Request{Command: "configurationDone"}})
				var output strings.Builder
				for !strings.Contains(output.String(), "command completed") && !strings.Contains(output.String(), "command skipped") {
					if event, ok := c.ReadMessage(t).(*dap.OutputEvent); ok {
						output.WriteString(event.Body.Output)
					}
				}
				if (mode == "success") != strings.Contains(output.String(), "No stop observed") {
					t.Fatal(output.String())
				}
				if (mode == "success") != strings.Contains(output.String(), "target found") {
					t.Fatal(output.String())
				}
			}
			c.Send(t, &dap.DisconnectRequest{Request: dap.Request{Command: "disconnect"}})
			for {
				if _, ok := c.ReadMessage(t).(*dap.DisconnectResponse); ok {
					break
				}
			}
			_ = cliOut.Close()
			if code := <-done; code != 0 {
				t.Fatalf("exit %d: %s", code, stderr.String())
			}
			if ran() != (mode == "success") {
				t.Fatal("unexpected trigger state")
			}
		})
	}
}
