package debugger

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/dap-go/server"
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
