package skytest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

// watchProbe runs a watchLoop on synctest's fake clock and records its runs.
type watchProbe struct {
	events    chan tester.WatchEvent
	errors    chan error
	runs      [][]string
	refreshed [][]string
	stderr    bytes.Buffer
	// deleted is a test file that no longer exists.
	deleted string
	// during runs inside the first test run.
	during func()
}

// start must be called in a synctest bubble. stop ends the loop.
func (p *watchProbe) start(t *testing.T, affectedOnly bool) (stop func()) {
	t.Helper()

	p.events = make(chan tester.WatchEvent, 100)
	p.errors = make(chan error, 10)
	loop := &watchLoop{
		events:       p.events,
		errors:       p.errors,
		affectedOnly: affectedOnly,
		files:        func() []string { return []string{"a_test.star", "b_test.star", "c_test.star"} },
		exists:       func(file string) bool { return file != p.deleted },
		refresh: func(files ...string) error {
			p.refreshed = append(p.refreshed, slices.Clone(files))
			return nil
		},
		run: func(files []string) {
			p.runs = append(p.runs, slices.Clone(files))
			if len(p.runs) == 1 && p.during != nil {
				p.during()
			}
		},
		stderr: &p.stderr,
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		loop.loop(ctx)
	}()

	return func() {
		cancel()
		<-done
	}
}

func changed(file string, affected ...string) tester.WatchEvent {
	return tester.WatchEvent{File: file, AffectedTests: affected}
}

func TestWatchRunsOnceForManyChanges(t *testing.T) {
	for _, affectedOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("affectedOnly=%t", affectedOnly), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &watchProbe{}
				stop := p.start(t, affectedOnly)

				for i := range 20 {
					p.events <- changed(fmt.Sprintf("dir/h%02d.star", i), "b_test.star", "a_test.star")
					time.Sleep(watchQuiet / 2)
				}
				time.Sleep(watchQuiet)
				synctest.Wait()
				stop()

				wantFiles := []string{"a_test.star", "b_test.star"}
				if !affectedOnly {
					wantFiles = append(wantFiles, "c_test.star")
				}
				if diff := cmp.Diff([][]string{wantFiles}, p.runs); diff != "" {
					t.Errorf("runs mismatch (-want +got):\n%s", diff)
				}
				if len(p.refreshed) != 1 || len(p.refreshed[0]) != 20 {
					t.Errorf("refreshed = %v, want all 20 files at once", p.refreshed)
				}
				wantStatus := `Files changed: "h00.star", "h01.star", "h02.star" and 17 more`
				if !strings.Contains(p.stderr.String(), wantStatus) {
					t.Errorf("stderr = %q, want %q", p.stderr.String(), wantStatus)
				}
			})
		})
	}
}

func TestWatchRunsAgainForAChangeDuringARun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &watchProbe{}
		p.during = func() { p.events <- changed("b.star", "b_test.star") }
		stop := p.start(t, true)

		p.events <- changed("a.star", "a_test.star")
		synctest.Wait()
		time.Sleep(watchQuiet)
		synctest.Wait()
		time.Sleep(watchQuiet)
		synctest.Wait()
		stop()

		want := [][]string{{"a_test.star"}, {"b_test.star"}}
		if diff := cmp.Diff(want, p.runs); diff != "" {
			t.Errorf("runs mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestWatchSkipsATestDeletedInTheBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &watchProbe{deleted: "b_test.star"}
		stop := p.start(t, true)

		p.events <- changed("a_test.star", "a_test.star")
		p.events <- changed("b_test.star", "b_test.star")
		synctest.Wait()
		time.Sleep(watchQuiet)
		synctest.Wait()
		stop()

		want := [][]string{{"a_test.star"}}
		if diff := cmp.Diff(want, p.runs); diff != "" {
			t.Errorf("runs mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestWatchRunsWhileFilesKeepChanging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &watchProbe{}
		stop := p.start(t, true)

		for start := time.Now(); time.Since(start) < watchLimit+watchQuiet; {
			p.events <- changed("busy.star", "a_test.star")
			time.Sleep(watchQuiet / 2)
		}
		synctest.Wait()
		runs := len(p.runs)
		stop()

		if runs != 1 {
			t.Errorf("runs = %d, want 1 once the limit has passed", runs)
		}
	})
}

func TestWatchStopsWhileCollecting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &watchProbe{}
		stop := p.start(t, true)

		p.events <- changed("a.star", "a_test.star")
		synctest.Wait()
		stop()

		if len(p.runs) != 0 {
			t.Errorf("runs = %v after cancellation, want none", p.runs)
		}
	})
}

func TestWatchReportsWatcherErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &watchProbe{}
		stop := p.start(t, true)

		p.errors <- errors.New("too many open files")
		synctest.Wait()
		stop()

		want := "watcher error: too many open files"
		if !strings.Contains(p.stderr.String(), want) {
			t.Errorf("stderr = %q, want %q", p.stderr.String(), want)
		}
	})
}

func TestDescribeChanges(t *testing.T) {
	tests := []struct {
		files []string
		want  string
	}{
		{
			files: []string{"x/a.star"},
			want:  `File changed: "a.star"`,
		},
		{
			files: []string{"a.star", "b.star", "c.star"},
			want:  `Files changed: "a.star", "b.star", "c.star"`,
		},
		{
			files: []string{"a.star", "b.star", "c.star", "d.star"},
			want:  `Files changed: "a.star", "b.star", "c.star" and 1 more`,
		},
	}

	for _, tc := range tests {
		if got := describeChanges(tc.files); got != tc.want {
			t.Errorf("describeChanges(%q) = %q, want %q", tc.files, got, tc.want)
		}
	}
}
