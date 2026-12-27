package buildtools_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/buildtools"
)

func generateAttrCfgSource(n int) []byte {
	var sb strings.Builder
	sb.Grow(n * 48)
	sb.WriteString(`"""Generated rules for attr-cfg scaling test."""` + "\n\n")
	for i := range n {
		fmt.Fprintf(&sb, "X_%d = attr.label(cfg = \"host\")\n", i)
	}
	return []byte(sb.String())
}

// TestAttrCfgLinearScaling verifies that synthesizing fixes for thousands of
// attr-cfg findings scales linearly (no O(N^2) regression in memoization or
// line lookups).
func TestAttrCfgLinearScaling(t *testing.T) {
	reg := linter.NewRegistry()
	for _, r := range buildtools.AllRules() {
		if r.Name == "attr-cfg" {
			if err := reg.Register(r); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	driver := linter.NewDriver(reg)

	sizes := []int{1000, 2000, 4000, 8000}
	perFinding := make([]float64, len(sizes))
	for i, n := range sizes {
		src := generateAttrCfgSource(n)
		start := time.Now()
		findings, err := driver.RunContent("defs.bzl", src)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("n=%d: unexpected error: %v", n, err)
		}
		if len(findings) != n {
			t.Fatalf("n=%d: got %d findings, want %d", n, len(findings), n)
		}
		if findings[0].Replacement == nil || findings[n-1].Replacement == nil {
			t.Fatalf("n=%d: expected autofix replacements on attr-cfg findings", n)
		}
		usPerFinding := float64(elapsed.Microseconds()) / float64(n)
		perFinding[i] = usPerFinding
		t.Logf("n=%d: total=%v (%.2f us/finding)", n, elapsed, usPerFinding)
	}

	// An O(N^2) regression would increase us/finding by ~8x between 1k and 8k.
	// Allow generous headroom for CI jitter while still catching quadratic blowup.
	if ratio := perFinding[len(perFinding)-1] / perFinding[0]; ratio > 4.0 {
		t.Errorf("per-finding time grew %.2fx from %d (%.2f us) to %d (%.2f us); possible non-linear scaling",
			ratio, sizes[0], perFinding[0], sizes[len(sizes)-1], perFinding[len(perFinding)-1])
	}
}

// TestAttrCfgContextCancellation verifies that canceling the context stops a
// large attr-cfg run promptly inside the rule rather than waiting for all
// findings to finish synthesizing fixes.
func TestAttrCfgContextCancellation(t *testing.T) {
	reg := linter.NewRegistry()
	for _, r := range buildtools.AllRules() {
		if r.Name == "attr-cfg" {
			if err := reg.Register(r); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	driver := linter.NewDriver(reg)
	src := generateAttrCfgSource(8000)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := driver.RunContentContext(ctx, "defs.bzl", src)
	elapsed := time.Since(start)
	t.Logf("cancel after 20ms finished in %v (err=%v)", elapsed, err)
	if !errors.Is(err, context.DeadlineExceeded) {
		// If the machine finished all 8,000 findings in under 20ms, that's even faster than the budget!
		if elapsed >= 20*time.Millisecond {
			t.Fatalf("expected context.DeadlineExceeded, got %v after %v", err, elapsed)
		}
		return
	}
	// Cancellation response should be prompt (well under 20ms after the 20ms deadline).
	if over := elapsed - 20*time.Millisecond; over > 200*time.Millisecond {
		t.Errorf("cancellation took %v past the 20ms deadline", over)
	}
}
