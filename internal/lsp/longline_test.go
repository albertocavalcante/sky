package lsp

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/bazel-contrib/buildtools/v10/build"
)

// collectBindingRefs returns every occurrence of target in file, at any
// nesting depth, in source order. When target is a parameter, the keyword
// labels of calls that resolve to its function are included, exactly as
// rename edits them. Other keyword labels, attribute names and same-named
// variables of other scopes are not references and are excluded.
func collectBindingRefs(content string, file *build.File, target symbolTarget) []identRef {
	return collectBindingRefsWithLines(indexNames(file), target, newLineIndex(content))
}

// checkLinear fails when work on one large input costs much more than the same
// amount of work on small inputs. Linear work costs about the same, quadratic
// work about 20 times as much. A time limit would instead measure how busy the
// machine is. Both sides run for about as long, so load slows them alike. It
// can only add time, so each side keeps its fastest run, and only a gap that
// persists over all rounds is a failure.
func checkLinear(t *testing.T, small int, prepare func(n int) (work func())) {
	t.Helper()
	const (
		factor   = 20
		maxRatio = 6
		// One round can mislead when load hits only one side.
		minRounds = 3
		maxRounds = 10
		// Quadratic code is slow; do not repeat it until the test times out.
		budget = 20 * time.Second
	)
	workSmall, workLarge := prepare(small), prepare(factor*small)
	smallTime, largeTime := time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
	var ratio float64
	begin := time.Now()
	for round := 1; round <= maxRounds; round++ {
		start := time.Now()
		for range factor {
			workSmall()
		}
		smallTime = min(smallTime, time.Since(start))
		start = time.Now()
		workLarge()
		largeTime = min(largeTime, time.Since(start))
		ratio = float64(largeTime) / float64(smallTime)
		if round < minRounds {
			continue
		}
		if ratio <= maxRatio {
			return
		}
		if time.Since(begin) > budget {
			break
		}
	}
	t.Errorf("%d inputs of size %d took %v, one of size %d took %v: %.1f times as long, want at most %d",
		factor, small, smallTime, factor*small, largeTime, ratio, maxRatio)
}

// bindingRefsWork returns a function that collects the references to x in
// content.
func bindingRefsWork(t *testing.T, content string, want int) func() {
	t.Helper()
	file, err := parseStarlarkFile([]byte(content), "a.star", filekind.KindStarlark)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		if refs := collectBindingRefs(content, file, symbolTarget{name: "x", scope: file}); len(refs) != want {
			t.Fatalf("refs = %d, want %d", len(refs), want)
		}
	}
}

func TestCollectBindingRefs_LongLineLinear(t *testing.T) {
	checkLinear(t, 500, func(n int) func() {
		return bindingRefsWork(t, "x = ["+strings.Repeat("x, ", n)+"]\n", n+1)
	})
}

func TestLineIndex_UTF16Col(t *testing.T) {
	li := newLineIndex("a𝒙é = 1\nplain\n")
	for _, c := range []struct{ line, rc, want int }{
		{0, 0, 0}, {0, 1, 1}, {0, 2, 3}, {0, 3, 4}, {0, 4, 5}, {0, 9, 10}, {1, 3, 3}, {5, 2, 2},
	} {
		if got := li.utf16Col(c.line, c.rc); got != c.want {
			t.Errorf("utf16Col(%d,%d) = %d, want %d", c.line, c.rc, got, c.want)
		}
	}
}
