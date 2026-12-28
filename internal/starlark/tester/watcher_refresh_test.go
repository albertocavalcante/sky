package tester

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWatcher_LoadsOfReadsAFileOncePerVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lib.star")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := &Watcher{parsed: make(map[string]parsedLoads)}
	reads := 0
	loads := func() ([]string, error) {
		return w.loadsOf(path, func() ([]byte, error) {
			reads++
			return os.ReadFile(path)
		})
	}
	for _, step := range []struct {
		text  string
		want  []string
		reads int
	}{
		{"load('a.star', 'A')\n", []string{"a.star"}, 1},
		{"", []string{"a.star"}, 1}, // unchanged
		{"load('a.star', 'A')\nload('b.star', 'B')\n", []string{"a.star", "b.star"}, 2},
	} {
		if step.text != "" {
			write(step.text)
		}
		got, err := loads()
		if err != nil || !slices.Equal(got, step.want) || reads != step.reads {
			t.Fatalf("after %q: loads %v, error %v, %d reads; want %v after %d", step.text, got, err, reads, step.want, step.reads)
		}
	}

	// A change during the read must not be hidden by it.
	write("load('c.star', 'C')\n")
	if got, err := w.loadsOf(path, func() ([]byte, error) {
		src, err := os.ReadFile(path)
		write("load('changed.star', 'C')\n")
		return src, err
	}); err != nil || !slices.Equal(got, []string{"c.star"}) {
		t.Fatalf("loads %v, error %v", got, err)
	}
	if got, err := loads(); err != nil || !slices.Equal(got, []string{"changed.star"}) {
		t.Errorf("after a change during the read: loads %v, error %v", got, err)
	}

	// Neither a syntax error nor a missing file may leave old loads behind.
	write("load(\n")
	if got, err := loads(); err == nil {
		t.Errorf("broken file: loads %v, want an error", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got, err := loads(); err == nil {
		t.Errorf("missing file: loads %v, want an error", got)
	}
}

// A file that is reported as changed is read again, even if its size and its
// times look the same as before, as they can on a file system with coarse times.
func TestWatcher_RefreshReadsChangedFile(t *testing.T) {
	t.Run("plain", func(t *testing.T) { testRefreshReadsChangedFile(t, t.TempDir()) })
	t.Run("below a symlink", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Skip("no symlinks:", err)
		}
		testRefreshReadsChangedFile(t, link)
	})
}

func testRefreshReadsChangedFile(t *testing.T, dir string) {
	write := func(name, text string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a, b := write("a.star", "A = 1\n"), write("b.star", "A = 2\n")
	lib := write("lib.star", "load('a.star', 'A')\n")
	test := write("x_test.star", "load('lib.star', 'A')\n")
	w, err := newWatcher(dir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if err := w.Add(test); err != nil {
		t.Fatal(err)
	}
	write("lib.star", "load('b.star', 'A')\n")
	if _, ok := w.parsed[lib]; !ok {
		t.Fatalf("%s is not in %v", lib, w.parsed)
	}
	w.parsed[lib] = parsedLoads{statState(lib), []string{"a.star"}}
	if err := w.RefreshDependencies(lib); err != nil {
		t.Fatal(err)
	}
	if got := w.collectAffected(b); !slices.Contains(got, test) {
		t.Errorf("tests affected by the new load = %v, want %s", got, test)
	}
	if got := w.collectAffected(a); len(got) != 0 {
		t.Errorf("tests affected by the old load = %v, want none", got)
	}
}

func TestScannerWaitsBetweenScans(t *testing.T) {
	now := time.Unix(0, 0)
	scans := 0
	var s scanner
	tick := func() {
		s.tick(func() time.Time { return now }, func() {
			scans++
			now = now.Add(100 * time.Millisecond) // so the next one waits 5 seconds
		})
	}
	tick()
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {4 * time.Second, 1}, {time.Second, 2}, {time.Second, 2}, {4 * time.Second, 3}} {
		now = now.Add(step.after)
		if tick(); scans != step.want {
			t.Errorf("at %v: %d scans, want %d", now.Sub(time.Unix(0, 0)), scans, step.want)
		}
	}
}

func TestScanPause(t *testing.T) {
	for took, want := range map[time.Duration]time.Duration{
		0:                      0,
		2 * time.Millisecond:   100 * time.Millisecond, // less than a tick: scan at each one
		100 * time.Millisecond: 5 * time.Second,
		time.Minute:            10 * time.Second,
	} {
		if got := scanPause(took); got != want {
			t.Errorf("scanPause(%v) = %v, want %v", took, got, want)
		}
	}
}

// BenchmarkRefreshSharedHelper refreshes after an edit of a helper that every
// test loads, together with 24 others.
func BenchmarkRefreshSharedHelper(b *testing.B) {
	for _, tests := range []int{50, 200} {
		b.Run(fmt.Sprintf("tests=%d", tests), func(b *testing.B) {
			dir := b.TempDir()
			write := func(name, text string) string {
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					b.Fatal(err)
				}
				return path
			}
			var body, loads strings.Builder
			for i := range 40 {
				fmt.Fprintf(&body, "def f%d(x):\n    if x:\n        return [x, %d]\n    return {\"k\": x}\n", i, i)
			}
			for i := range 25 {
				write(fmt.Sprintf("h%d.star", i), body.String())
				fmt.Fprintf(&loads, "load('h%d.star', f_%d='f0')\n", i, i)
			}
			w, err := NewWatcher(dir)
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = w.Close() })
			for i := range tests {
				if err := w.Add(write(fmt.Sprintf("t%d_test.star", i), loads.String())); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for n := 0; b.Loop(); n++ {
				helper := write("h0.star", body.String()+strings.Repeat("\n", n%7+1))
				if err := w.RefreshDependencies(helper); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
