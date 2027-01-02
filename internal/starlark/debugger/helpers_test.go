package debugger_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/albertocavalcante/sky/internal/starlark/debugger"
	"github.com/google/go-dap"
)

func writeStarFile(t *testing.T, dir, name, content string) string {
	t.Helper()

	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

// dedent strips a leading newline and the common leading whitespace prefix
// shared by all non-blank lines, preserving 1-based line numbers for
// breakpoint assertions.
func dedent(s string) string {
	s = strings.TrimPrefix(s, "\n")
	lines := strings.Split(s, "\n")

	trailingNewline := false
	if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
		trailingNewline = true
	}

	prefix := ""
	hasPrefix := false
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}

		indent := leadingWhitespace(line)
		if !hasPrefix {
			prefix = indent
			hasPrefix = true
			continue
		}
		prefix = commonPrefix(prefix, indent)
	}

	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			lines[i] = ""
			continue
		}
		lines[i] = strings.TrimPrefix(line, prefix)
	}

	out := strings.Join(lines, "\n")
	if trailingNewline {
		out += "\n"
	}
	return out
}

func leadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func commonPrefix(a, b string) string {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return a[:i]
}

func startClient(t *testing.T) *daptest.Client {
	t.Helper()

	c, _ := startClientWithInit(t)
	return c
}

func startClientWithInit(t *testing.T) (*daptest.Client, *dap.InitializeResponse) {
	t.Helper()

	c := daptest.StartPipe(t, debugger.NewAdapter())
	initResp := c.Initialize(t)
	c.ExpectInitialized(t)
	return c, initResp
}

func runSession(t *testing.T, launchArgs map[string]any) (int, []dap.OutputEventBody) {
	t.Helper()

	c := startClient(t)
	c.Launch(t, launchArgs)
	c.ConfigurationDone(t)

	exitCode, outputs := c.DrainUntilTerminated(t)
	c.Disconnect(t, false)
	return exitCode, outputs
}

func joinOutputs(outputs []dap.OutputEventBody) string {
	var buf strings.Builder
	for _, o := range outputs {
		buf.WriteString(o.Output)
	}
	return buf.String()
}

func joinOutputCategory(outputs []dap.OutputEventBody, category string) string {
	var buf strings.Builder
	for _, o := range outputs {
		if o.Category == category {
			buf.WriteString(o.Output)
		}
	}
	return buf.String()
}

func expectLaunchError(t *testing.T, c *daptest.Client, args any) {
	t.Helper()

	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal launch args: %v", err)
	}

	seq := c.Send(t, &dap.LaunchRequest{
		Request:   dap.Request{Command: "launch"},
		Arguments: raw,
	})
	c.ExpectErrorFor(t, seq, "launch", true)
}

func terminateSession(t *testing.T, c *daptest.Client) (int, []dap.OutputEventBody) {
	t.Helper()

	seq := c.Send(t, &dap.TerminateRequest{
		Request: dap.Request{Command: "terminate"},
	})
	resp := daptest.ExpectType[*dap.TerminateResponse](t, c)
	if resp.RequestSeq != seq {
		t.Fatalf("Terminate RequestSeq = %d, want %d", resp.RequestSeq, seq)
	}

	return c.DrainUntilTerminated(t)
}

func waitForVerifiedBreakpointStop(t *testing.T, c *daptest.Client, pendingID int) *dap.StoppedEvent {
	t.Helper()

	verified := false
	for {
		msg := c.ReadMessage(t)
		switch event := msg.(type) {
		case *dap.BreakpointEvent:
			if event.Body.Breakpoint.Id == pendingID && event.Body.Breakpoint.Verified {
				verified = true
			}
		case *dap.StoppedEvent:
			if !verified {
				t.Fatalf("breakpoint %d stopped without re-verification", pendingID)
			}
			return event
		default:
			t.Fatalf("unexpected message while waiting for breakpoint %d: %T", pendingID, msg)
		}
	}
}
