package linter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func setProcs(t *testing.T, n int) {
	t.Helper()
	old := runtime.GOMAXPROCS(n)
	t.Cleanup(func() { runtime.GOMAXPROCS(old) })
}

// manyFiles writes 40 files. Files 10 and 20 do not parse.
func manyFiles(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for i := range 40 {
		content := fmt.Sprintf("x = %d\n", i)
		if i == 10 || i == 20 {
			content = "def (:\n"
		}
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("f%02d.bzl", i)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func driverWith(t *testing.T, run func(*Pass) (any, error)) *Driver {
	t.Helper()
	registry := NewRegistry()
	if err := registry.Register(&Rule{Name: "test-rule", Doc: "test", Run: run}); err != nil {
		t.Fatal(err)
	}
	return NewDriver(registry)
}

// The race detector fails this test if two files share a value at the same time.
func TestRunIsTheSameWithOneAndFourWorkers(t *testing.T) {
	root := manyFiles(t)
	type perRun struct{ files map[string]bool }
	d := driverWith(t, func(p *Pass) (any, error) {
		RunShared(p, func() *perRun { return &perRun{make(map[string]bool)} }).files[p.FilePath] = true
		if strings.HasSuffix(p.FilePath, "f30.bzl") {
			return nil, errors.New("rule failed")
		}
		p.Report(Finding{Rule: "test-rule", Line: 1, Column: 1, Message: string(p.Content)})
		return nil, nil
	})
	d.CaptureSources = true
	run := func(procs int) *Result {
		setProcs(t, procs)
		result, err := d.Run(t.Context(), []string{root})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	one := run(1)
	if len(one.Findings) != 37 || len(one.Errors) != 3 || len(one.Sources) != 37 || len(one.Dialects) != 40 {
		t.Fatalf("%d findings, %d errors, %d sources, %d dialects",
			len(one.Findings), len(one.Errors), len(one.Sources), len(one.Dialects))
	}
	text := func(r *Result) string { return fmt.Sprint(r.Findings, r.Errors) }
	for range 5 {
		many := run(4)
		if text(one) != text(many) || !reflect.DeepEqual(one.Sources, many.Sources) || !reflect.DeepEqual(one.Dialects, many.Dialects) {
			t.Fatalf("1 worker:\n%s\n4 workers:\n%s", text(one), text(many))
		}
	}
}

// printed has no lock: the race detector fails this test if two functions run at the
// same time.
func TestInOrderFollowsTheFiles(t *testing.T) {
	setProcs(t, 4)
	root := manyFiles(t)
	var printed, want []string
	d := driverWith(t, func(p *Pass) (any, error) {
		for _, part := range []string{"a", "b"} {
			p.InOrder(func() { printed = append(printed, filepath.Base(p.FilePath)+part) })
		}
		return nil, errors.New("also for a file with an error")
	})
	if _, err := d.Run(t.Context(), []string{root}); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if i != 10 && i != 20 {
			want = append(want, fmt.Sprintf("f%02d.bzla", i), fmt.Sprintf("f%02d.bzlb", i))
		}
	}
	if !reflect.DeepEqual(printed, want) {
		t.Errorf("order: %v", printed)
	}
}

// A rule that hangs must still show what it printed, but not before its turn.
func TestInOrderDoesNotWaitForTheEndOfTheFile(t *testing.T) {
	setProcs(t, 4)
	root := manyFiles(t)
	second, first := make(chan struct{}), make(chan struct{})
	var printed []string
	d := driverWith(t, func(p *Pass) (any, error) {
		show := func(text string, then func()) {
			p.InOrder(func() { printed = append(printed, text); then() })
		}
		switch filepath.Base(p.FilePath) {
		case "f00.bzl":
			<-second // f01 has printed
			show("f00", func() { close(first) })
			<-first // hangs if f00 has to end first
		case "f01.bzl":
			show("f01", func() {})
			close(second)
		}
		return nil, nil
	})
	if _, err := d.Run(t.Context(), []string{root}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(printed, []string{"f00", "f01"}) {
		t.Errorf("printed %v", printed)
	}
}

func TestRunSplitsTheLoadCache(t *testing.T) {
	d := NewDriver(NewRegistry())
	d.LoadCacheBytes = 97
	ops := d.newOperations(4)
	kept := make(map[any]bool)
	for range 4 {
		op := <-ops
		if op.loadCacheBytes != 25 {
			t.Errorf("limit of a worker = %d, want 25", op.loadCacheBytes)
		}
		kept[op.shared[reflect.TypeFor[*keptValues]()]] = true
	}
	if len(kept) != 4 || !kept[&d.kept] {
		t.Errorf("%d separate caches, want 4 with that of the driver", len(kept))
	}
}

func TestRunStopsWhenCanceled(t *testing.T) {
	setProcs(t, 4)
	root := manyFiles(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := driverWith(t, func(p *Pass) (any, error) {
		if strings.HasSuffix(p.FilePath, "f03.bzl") {
			cancel()
			return nil, p.Context.Err()
		}
		return nil, nil
	})
	result, err := d.Run(ctx, []string{root})
	if !errors.Is(err, context.Canceled) || result == nil || len(result.Errors) != 0 || len(result.Dialects) > 4 {
		t.Fatalf("err = %v, result = %+v", err, result)
	}
}
