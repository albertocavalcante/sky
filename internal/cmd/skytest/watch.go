package skytest

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

const (
	// watchQuiet is how long the files must stay unchanged before a rerun, so
	// that a branch switch or a "format all" causes one run.
	watchQuiet = 100 * time.Millisecond
	// watchLimit bounds that wait when something keeps writing files.
	watchLimit = 2 * time.Second
	// watchNamed is how many changed files the status line names.
	watchNamed = 3
)

// watchLoop reruns tests when files change.
type watchLoop struct {
	events <-chan tester.WatchEvent
	errors <-chan error
	// affectedOnly runs only the tests that a change affects.
	affectedOnly bool
	// files returns the current test files.
	files func() []string
	// exists reports whether a test file is still there.
	exists func(file string) bool
	// refresh reads the load() statements of changed files again.
	refresh func(files ...string) error
	run     func(files []string)
	stderr  io.Writer
}

// loop returns when ctx is done. Changes made during a run stay queued and
// cause another run.
func (w *watchLoop) loop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case first := <-w.events:
			w.rerun(ctx, collectEvents(ctx, first, w.events))
		case err := <-w.errors:
			cli.Writef(w.stderr, "skytest: watcher error: %v\n", err)
		}
	}
}

func (w *watchLoop) rerun(ctx context.Context, events []tester.WatchEvent) {
	if ctx.Err() != nil {
		return
	}
	var changed, affected []string
	for _, event := range events {
		changed = append(changed, event.File)
		affected = append(affected, event.AffectedTests...)
	}
	changed, affected = sortedSet(changed), sortedSet(affected)
	cli.Writeln(w.stderr, describeChanges(changed))

	files := w.files()
	if w.affectedOnly && len(files) > 0 {
		// Events may refer to a file deleted or no longer selected by this run.
		selected := make(map[string]bool, len(files))
		for _, file := range files {
			selected[absolute(file)] = true
		}
		files = slices.DeleteFunc(affected, func(file string) bool {
			return !selected[absolute(file)] || !w.exists(file)
		})
	}
	if len(files) == 0 {
		cli.Writef(w.stderr, "No affected tests to run.\n")
		return
	}

	// The loads of a changed file may have changed too.
	if err := w.refresh(changed...); err != nil {
		cli.Writef(w.stderr, "skytest: refreshing dependencies: %v\n", err)
	}
	w.run(files)
	if ctx.Err() == nil {
		cli.Writeln(w.stderr, "Watching for changes...")
	}
}

// collectEvents returns first and the events that follow it, until none
// arrives for watchQuiet or watchLimit has passed.
func collectEvents(ctx context.Context, first tester.WatchEvent, events <-chan tester.WatchEvent) []tester.WatchEvent {
	batch := []tester.WatchEvent{first}
	quiet := time.NewTimer(watchQuiet)
	defer quiet.Stop()
	limit := time.NewTimer(watchLimit)
	defer limit.Stop()
	for {
		select {
		case <-ctx.Done():
			return batch
		case <-limit.C:
			return batch
		case <-quiet.C:
			return batch
		case event := <-events:
			batch = append(batch, event)
			quiet.Reset(watchQuiet)
		}
	}
}

func describeChanges(files []string) string {
	names := make([]string, 0, watchNamed)
	for _, file := range files[:min(len(files), watchNamed)] {
		names = append(names, fmt.Sprintf("%q", filepath.Base(file)))
	}
	list := strings.Join(names, ", ")
	switch more := len(files) - len(names); {
	case len(files) == 1:
		return "File changed: " + list
	case more == 0:
		return "Files changed: " + list
	default:
		return fmt.Sprintf("Files changed: %s and %d more", list, more)
	}
}

func sortedSet(items []string) []string {
	slices.Sort(items)
	return slices.Compact(items)
}
