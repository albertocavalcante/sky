package skylint

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

// Linting one long file must not take much longer than linting eight files of an
// eighth of its length: the work is the same, unless it grows faster than the
// length. Both are timed as a whole, so a busy machine slows both alike, and the
// test does not depend on how fast the machine is.
func TestLintTimeOfLongChains(t *testing.T) {
	const parts, small = 8, 2000
	// Between the 1 of linear time and the 8 of quadratic time.
	const limit = 3
	// Only the long file is big enough to start a garbage collection, so they
	// run between the measurements and not in them.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	elif := func(n int) string {
		return "def f(a):\n    if a:\n        pass\n" + strings.Repeat("    elif a:\n        pass\n", n)
	}
	binary := func(n int) string { return "x = 1" + strings.Repeat(" + 1", n) + "\n" }
	// Comments and a suppression make the parser and the linter ask where
	// nodes start and end.
	commented := func(src func(int) string) func(int) string {
		return func(n int) string {
			return "# skylint: disable=print\n" + src(n) + "y = 1  # y\n# end\n"
		}
	}
	for _, shape := range []struct {
		name string
		src  func(int) string
	}{
		{"binary", binary},
		{"binary with comments", commented(binary)},
		{"elif", elif},
		{"elif with comments", commented(elif)},
		{"conditional", func(n int) string { return "x = " + strings.Repeat("1 if True else ", n) + "1\n" }},
	} {
		t.Run(shape.name, func(t *testing.T) {
			dir := t.TempDir()
			// lintTime is the time to lint a file of n links, times times.
			lintTime := func(n, times int) time.Duration {
				path := filepath.Join(dir, "chain.bzl")
				if err := os.WriteFile(path, []byte(shape.src(n)), 0o600); err != nil {
					t.Fatal(err)
				}
				// The fastest of three has the least noise.
				var best time.Duration
				for i := range 3 {
					runtime.GC()
					start := time.Now()
					for range times {
						var stdout, stderr bytes.Buffer
						code := RunWithIO(context.Background(), []string{path}, nil, &stdout, &stderr)
						if !strings.Contains(stdout.String(), "module-docstring") {
							t.Fatalf("exit %d, no finding\nstderr: %s", code, stderr.String())
						}
					}
					if d := time.Since(start); i == 0 || d < best {
						best = d
					}
				}
				return best
			}
			short, long := lintTime(small, parts), lintTime(parts*small, 1)
			ratio := float64(long) / float64(short)
			t.Logf("ratio %.1f: %d files of %d links %v, one of %d links %v", ratio, parts, small, short, parts*small, long)
			if ratio > limit {
				t.Errorf("one long file took %.1f times as long as %d short ones, want at most %d", ratio, parts, limit)
			}
		})
	}
}
