package debugger

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/dap-go/server"
	"github.com/google/go-dap"
)

// A persistent server outlives its clients, so a dropped connection must not
// leave the script running or paused.
func TestDroppedClientStopsExecution(t *testing.T) {
	const src = "def spin():\n    print(\"started\")\n    for _ in range(1 << 40):\n        pass\n\nspin()\n"
	for _, tc := range []struct {
		name        string
		stopOnEntry bool
		wait        func(*testing.T, *daptest.Client)
	}{
		{"running", false, func(t *testing.T, c *daptest.Client) { c.ExpectOutput(t) }},
		{"paused", true, func(t *testing.T, c *daptest.Client) { c.ExpectStopped(t) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prog := filepath.Join(t.TempDir(), "spin.star")
			if err := os.WriteFile(prog, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
			ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			adapter := NewAdapter()
			t.Cleanup(func() { adapter.stopExecution(true) })
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			served := make(chan error, 1)
			go func() {
				served <- server.ServeListenerMulti(ctx, ln, func() server.Handler { return adapter })
			}()

			c := daptest.Dial(t, ln.Addr().String())
			c.Initialize(t)
			c.ExpectInitialized(t)
			c.Launch(t, map[string]any{"program": prog, "stopOnEntry": tc.stopOnEntry})
			c.ConfigurationDone(t)
			tc.wait(t, c)
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}

			// The server returns only after it has torn the session down.
			cancel()
			if err := <-served; err != nil {
				t.Fatal(err)
			}
			select {
			case <-adapter.execDone:
			default:
				t.Fatal("the script is still active after its client dropped")
			}
		})
	}
}

// failingWriter breaks the connection as configurationDone is answered.
type failingWriter struct{}

func (failingWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"command":"configurationDone"`)) {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

// The server discards deferred work when it cannot write the response, so the
// script never starts. Close must not wait for it.
func TestCloseWhenScriptNeverStarts(t *testing.T) {
	prog := filepath.Join(t.TempDir(), "main.star")
	if err := os.WriteFile(prog, []byte("x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]any{"program": prog})
	if err != nil {
		t.Fatal(err)
	}
	request := func(seq int, command string) dap.Request {
		return dap.Request{ProtocolMessage: dap.ProtocolMessage{Seq: seq, Type: "request"}, Command: command}
	}
	var in bytes.Buffer
	for _, msg := range []dap.Message{
		&dap.InitializeRequest{Request: request(1, "initialize"), Arguments: dap.InitializeRequestArguments{AdapterID: "starlark"}},
		&dap.LaunchRequest{Request: request(2, "launch"), Arguments: args},
		&dap.ConfigurationDoneRequest{Request: request(3, "configurationDone")},
	} {
		if err := dap.WriteProtocolMessage(&in, msg); err != nil {
			t.Fatal(err)
		}
	}
	adapter := NewAdapter()
	_ = server.ServeStreams(t.Context(), &in, failingWriter{}, adapter)
	if !adapter.running {
		t.Fatal("configurationDone was not handled")
	}
	if adapter.execDone != nil {
		t.Fatal("Close would wait for a script that never started")
	}
	if err := adapter.Close(); err != nil {
		t.Fatal(err)
	}
}
