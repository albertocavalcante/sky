package skyfmt

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestRunWithIOCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	if got := RunWithIO(ctx, []string{}, strings.NewReader("x = 1\n"), &out, &errOut); got != 2 {
		t.Fatalf("canceled exit = %d, want 2; stderr=%q", got, errOut.String())
	}
	if out.Len() != 0 || !strings.Contains(errOut.String(), "context canceled") {
		t.Fatalf("stdout=%q stderr=%q", out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if got := RunWithIO(ctx, []string{"--version"}, strings.NewReader(""), &out, &errOut); got != 0 || out.Len() == 0 {
		t.Fatalf("version exit=%d stdout=%q stderr=%q", got, out.String(), errOut.String())
	}
}

// cancelReader models an injected reader that finishes after cancellation.
type cancelReader struct{ cancel context.CancelFunc }

func (r cancelReader) Read(p []byte) (int, error) {
	r.cancel()
	return 0, io.EOF
}

func TestRunWithIOCancellationDuringStdinRead(t *testing.T) {
	for _, args := range [][]string{nil, {"--engine=compare"}} {
		ctx, cancel := context.WithCancel(context.Background())
		var out, errOut bytes.Buffer
		got := RunWithIO(ctx, args, cancelReader{cancel}, &out, &errOut)
		if got != exitError || out.Len() != 0 || !strings.Contains(errOut.String(), "context canceled") {
			t.Fatalf("args=%v exit=%d stdout=%q stderr=%q", args, got, out.String(), errOut.String())
		}
	}
}
