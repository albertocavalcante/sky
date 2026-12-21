package skydoc

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRunWithIOCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	if got := RunWithIO(ctx, []string{"input.star"}, strings.NewReader("x = 1\n"), &out, &errOut); got != 1 {
		t.Fatalf("canceled exit = %d, want 1; stderr=%q", got, errOut.String())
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
