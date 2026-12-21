package linter

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Identical fixes, such as one load insertion that buildtools attaches to
// several findings, are applied once (#178).
func TestApplyFixesCollapsesIdenticalFixes(t *testing.T) {
	content := []byte("a()\n\nb()\n")
	insert := func() *Replacement { return &Replacement{Start: 0, End: 0, Content: "load(\":x.bzl\", \"a\")\n\n"} }
	fixed, applied, skipped := ApplyFixes(content, []*Replacement{insert(), insert(), insert()})
	if got, want := string(fixed), "load(\":x.bzl\", \"a\")\n\na()\n\nb()\n"; got != want {
		t.Errorf("fixed = %q, want %q", got, want)
	}
	if applied != 1 || skipped != 0 {
		t.Errorf("applied, skipped = %d, %d; want 1, 0", applied, skipped)
	}
}

// Fixes that start at the same offset conflict, whatever their order: a
// second insertion, or an insertion before a replacement at that offset,
// would otherwise depend on the input order or shift the other fix.
func TestApplyFixesSameStartIsDeterministic(t *testing.T) {
	content := []byte("abcdef")
	fixes := []*Replacement{
		{Start: 2, End: 2, Content: "Y"},
		{Start: 2, End: 2, Content: "X"},
		{Start: 2, End: 4, Content: "Z"},
		{Start: 5, End: 6, Content: "F"},
	}
	want := "abXcdeF"
	for i := 0; i < 50; i++ {
		shuffled := append([]*Replacement(nil), fixes...)
		rand.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		fixed, applied, skipped := ApplyFixes(content, shuffled)
		if string(fixed) != want || applied != 2 || skipped != 2 {
			t.Fatalf("run %d: %q applied %d skipped %d; want %q, 2, 2", i, fixed, applied, skipped, want)
		}
	}
}

// Different insertions at the same line start, such as two load statements
// needed by different findings, are applied together in Content order.
func TestApplyFixesMergesInsertionsAtLineStart(t *testing.T) {
	content := []byte("a()\n\nb()\n")
	loadB := &Replacement{Start: 0, End: 0, Content: "load(\":b.bzl\", \"b\")\n\n"}
	loadA := &Replacement{Start: 0, End: 0, Content: "load(\":a.bzl\", \"a\")\n\n"}
	for _, fixes := range [][]*Replacement{{loadB, loadA}, {loadA, loadB}} {
		fixed, applied, skipped := ApplyFixes(content, fixes)
		want := "load(\":a.bzl\", \"a\")\nload(\":b.bzl\", \"b\")\n\na()\n\nb()\n"
		if string(fixed) != want || applied != 2 || skipped != 0 {
			t.Errorf("got %q applied %d skipped %d; want %q, 2, 0", fixed, applied, skipped, want)
		}
	}
	// Mid-line insertions, or ones without a final newline, still conflict.
	_, applied, skipped := ApplyFixes(content, []*Replacement{
		{Start: 1, End: 1, Content: "x\n"},
		{Start: 1, End: 1, Content: "y\n"},
	})
	if applied != 1 || skipped != 1 {
		t.Errorf("mid-line insertions: applied %d skipped %d; want 1, 1", applied, skipped)
	}
}

func TestMergeLoadInsertionsPreservesCRLFAndOtherInsertions(t *testing.T) {
	src := []byte("a()\r\n")
	fixes := []*Replacement{{Start: 0, End: 0, Content: "load(\":a\", \"a\")\r\n\r\n"}, {Start: 0, End: 0, Content: "load(\":b\", \"b\")\r\n\r\n"}}
	got, _, _ := ApplyFixes(src, fixes)
	if want := "load(\":a\", \"a\")\r\nload(\":b\", \"b\")\r\n\r\na()\r\n"; string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
	generic := []*Replacement{{Start: 0, End: 0, Content: "a\n\n"}, {Start: 0, End: 0, Content: "b\n\n"}}
	if got, _, _ := ApplyFixes([]byte("x\n"), generic); string(got) != "a\n\nb\n\nx\n" {
		t.Errorf("generic insertions changed: %q", got)
	}
}

func TestFixContentCycleDoesNotConverge(t *testing.T) {
	registry := NewRegistry()
	rule := &Rule{Name: "flip", Run: func(pass *Pass) (any, error) {
		text := "x = 1\n"
		if string(pass.Content) == text {
			text = "x = 2\n"
		}
		pass.Report(Finding{FilePath: pass.FilePath, Replacement: &Replacement{Start: 0, End: len(pass.Content), Content: text}})
		return nil, nil
	}}
	if err := registry.Register(rule); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewDriver(registry).FixContent(context.Background(), "x.bzl", []byte("x = 1\n"), 10)
	if err == nil {
		t.Error("expected cycle error")
	}
}

func TestFixContentReportsPassLimit(t *testing.T) {
	registry := NewRegistry()
	rule := &Rule{Name: "grow", Run: func(pass *Pass) (any, error) {
		pass.Report(Finding{Replacement: &Replacement{Start: len(pass.Content), End: len(pass.Content), Content: "# next\n"}})
		return nil, nil
	}}
	if err := registry.Register(rule); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewDriver(registry).FixContent(context.Background(), "x.bzl", []byte("x = 1\n"), 2)
	if err == nil || !strings.Contains(err.Error(), "pass limit") {
		t.Errorf("got error %v", err)
	}
}

func TestFixContentIgnoresNoOpConflicts(t *testing.T) {
	registry := NewRegistry()
	rule := &Rule{Name: "overlap", Run: func(pass *Pass) (any, error) {
		if string(pass.Content) == "x = 1\n" {
			pass.Report(Finding{Replacement: &Replacement{Start: 4, End: 5, Content: "1"}})
			pass.Report(Finding{Replacement: &Replacement{Start: 4, End: 5, Content: "2"}})
		}
		return nil, nil
	}}
	if err := registry.Register(rule); err != nil {
		t.Fatal(err)
	}
	got, _, err := NewDriver(registry).FixContent(context.Background(), "x.bzl", []byte("x = 1\n"), 10)
	if err != nil || string(got.FixedContent) != "x = 2\n" {
		t.Fatalf("got %q, error %v", got.FixedContent, err)
	}
}

// Every edit overlaps the entire file, but re-linting reduces the number
// of outstanding replacements. No intermediate conflict is skipped forever.
func TestFixContentProgressExtendsPassBudget(t *testing.T) {
	registry := NewRegistry()
	rule := &Rule{Name: "progress", Run: func(pass *Pass) (any, error) {
		content := string(pass.Content)
		for i := 0; i < len(content); {
			offset := strings.Index(content[i:], "# TODO")
			if offset < 0 {
				break
			}
			start := i + offset
			next := content[:start] + "# DONE" + content[start+6:]
			pass.Report(Finding{Replacement: &Replacement{Start: 0, End: len(content), Content: next}})
			i = start + 6
		}
		return nil, nil
	}}
	if err := registry.Register(rule); err != nil {
		t.Fatal(err)
	}
	src := []byte(strings.Repeat("# TODO\n", 20))
	got, _, err := NewDriver(registry).FixContent(context.Background(), "x.bzl", src, 10)
	if err != nil || string(got.FixedContent) != strings.Repeat("# DONE\n", 20) || got.AppliedFixes != 20 || got.SkippedFixes != 0 {
		t.Fatalf("result=%+v, err=%v", got, err)
	}
}

func TestFixFilesKeepsConvergedResultsAfterCycle(t *testing.T) {
	dir := t.TempDir()
	bad, good := filepath.Join(dir, "a.bzl"), filepath.Join(dir, "b.bzl")
	for _, path := range []string{bad, good} {
		if err := os.WriteFile(path, []byte("x = 1\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	registry := NewRegistry()
	rule := &Rule{Name: "cycle", Run: func(pass *Pass) (any, error) {
		if string(pass.Content) == "x = 1\n" {
			pass.Report(Finding{Replacement: &Replacement{Start: 4, End: 5, Content: "2"}})
		} else if filepath.Base(pass.FilePath) == "a.bzl" {
			pass.Report(Finding{Replacement: &Replacement{Start: 4, End: 5, Content: "1"}})
		}
		return nil, nil
	}}
	if err := registry.Register(rule); err != nil {
		t.Fatal(err)
	}
	driver := NewDriver(registry)
	result, err := driver.Run(context.Background(), []string{bad, good})
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := driver.FixFilesUntilStable(context.Background(), result.Findings, 2)
	if err == nil || !strings.Contains(err.Error(), "fix cycle") || len(fixed) != 1 || fixed[0].Path != good {
		t.Fatalf("got %v, %v", fixed, err)
	}
	if err := WriteFixResults(fixed); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{bad: "x = 1\n", good: "x = 2\n"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v", path, got, err)
		}
	}
}

func TestFixContentCancellationStopsBetweenRules(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	registry := NewRegistry()
	first := &Rule{Name: "cancel", Run: func(*Pass) (any, error) { cancel(); return nil, nil }}
	second := &Rule{Name: "not-run", Requires: []*Rule{first}, Run: func(*Pass) (any, error) { t.Error("dependent rule ran after cancellation"); return nil, nil }}
	if err := registry.Register(first, second); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewDriver(registry).FixContent(ctx, "x.bzl", []byte("x = 1\n"), 10)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}
