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
// length. The two are timed as a whole and by turns, so that load on the machine
// reaches both, and the test does not depend on how fast the machine is.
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
		// The comment above the chain keeps the parser looking for where nodes end.
		{"method chain with comments", commented(func(n int) string { return "w = 1  # w\nx = a" + strings.Repeat(".f(1)", n) + "\n" })},
		{"index chain with comments", commented(func(n int) string { return "w = 1  # w\nx = a" + strings.Repeat("[0]", n) + "\n" })},
		{"elif", elif},
		{"elif with comments", commented(elif)},
		{"conditional", func(n int) string { return "x = " + strings.Repeat("1 if True else ", n) + "1\n" }},
	} {
		t.Run(shape.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name string, n int) string {
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, []byte(shape.src(n)), 0o600); err != nil {
					t.Fatal(err)
				}
				return path
			}
			// lintTime is the time to lint the file, times times.
			lintTime := func(path string, times int) time.Duration {
				runtime.GC()
				start := time.Now()
				for range times {
					var stdout, stderr bytes.Buffer
					code := RunWithIO(context.Background(), []string{path}, nil, &stdout, &stderr)
					if !strings.Contains(stdout.String(), "module-docstring") {
						t.Fatalf("exit %d, no finding\nstderr: %s", code, stderr.String())
					}
				}
				return time.Since(start)
			}
			shortFile, longFile := write("short.bzl", small), write("long.bzl", parts*small)
			// The fastest of each has the least noise. Other work on the machine
			// only adds time, so a ratio over the limit is measured again: more
			// rounds bring both times closer to what the linter costs, and a
			// linter that is slow on long files stays over.
			var short, long time.Duration
			for i := 0; i < 5 || i < 25 && float64(long) > limit*float64(short); i++ {
				s, l := lintTime(shortFile, parts), lintTime(longFile, 1)
				if i == 0 || s < short {
					short = s
				}
				if i == 0 || l < long {
					long = l
				}
			}
			ratio := float64(long) / float64(short)
			t.Logf("ratio %.1f: %d files of %d links %v, one of %d links %v", ratio, parts, small, short, parts*small, long)
			if ratio > limit {
				t.Errorf("one long file took %.1f times as long as %d short ones, want at most %d", ratio, parts, limit)
			}
		})
	}
}
