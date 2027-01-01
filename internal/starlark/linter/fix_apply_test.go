package linter

import (
	"bytes"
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

// Two edits that touch, or whose scopes do, were not computed for each other.
func TestApplyFixesKeepsScopesApart(t *testing.T) {
	const src = "aaa\nbbb\nccc\n"
	for _, tc := range []struct {
		name          string
		first, second Replacement
		want          string
	}{
		{"touching edits", Replacement{Start: 1, End: 4}, Replacement{Start: 4, End: 5}, "abbb\nccc\n"},
		{"insertion at the end of an edit", Replacement{Start: 1, End: 2}, Replacement{Start: 2, End: 2, Content: "x"}, "aa\nbbb\nccc\n"},
		{"apart", Replacement{Start: 1, End: 2}, Replacement{Start: 3, End: 3, Content: "x"}, "aax\nbbb\nccc\n"},
		{
			"same scope",
			Replacement{Start: 0, End: 1, ScopeStart: 0, ScopeEnd: 8},
			Replacement{Start: 6, End: 7, ScopeStart: 0, ScopeEnd: 8},
			"aa\nbbb\nccc\n",
		},
		{
			"edit in the scope of another",
			Replacement{Start: 0, End: 1, ScopeStart: 0, ScopeEnd: 8},
			Replacement{Start: 5, End: 6},
			"aa\nbbb\nccc\n",
		},
		{
			"scopes that touch in a line",
			Replacement{Start: 0, End: 1, ScopeStart: 0, ScopeEnd: 2},
			Replacement{Start: 6, End: 7, ScopeStart: 2, ScopeEnd: 8},
			"aa\nbbb\nccc\n",
		},
		{
			"scopes that touch at the start of a line",
			Replacement{Start: 0, End: 4, ScopeStart: 0, ScopeEnd: 4},
			Replacement{Start: 4, End: 8, ScopeStart: 4, ScopeEnd: 8},
			"ccc\n",
		},
	} {
		for _, fixes := range [][]*Replacement{{&tc.first, &tc.second}, {&tc.second, &tc.first}} {
			if got, _, _ := ApplyFixes([]byte(src), fixes); string(got) != tc.want {
				t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
			}
		}
	}
}

// A fix that breaks the file is skipped, and the others are still applied.
func TestFixContentSkipsBreakingFixes(t *testing.T) {
	type edit struct{ old, text string }
	for _, tc := range []struct {
		name, src string
		edits     []edit
		want      string
		skipped   int
	}{
		{"statement into a comment", "x = 1 \ny = 2\n", []edit{{"\ny", "#; y"}}, "x = 1 \ny = 2\n", 1},
		{"comment", "x = 1  # why\n", []edit{{"  # why", ""}}, "x = 1  # why\n", 1},
		{"line with a comma", "f(1)\n", []edit{{"1", "\n    1,\n,\n"}}, "f(1)\n", 1},
		{"syntax error, and a good fix", "x = 1\ny = 2\n", []edit{{"1", "("}, {"2", "3"}}, "x = 1\ny = 3\n", 1},
		{"a type, which go.starlark.net refuses", "x: list[int] = 1 \ny = 2\n", []edit{{"\ny", "#; y"}, {"1", "3"}}, "x: list[int] = 3 \ny = 2\n", 1},
		{"good alone", "x = 1 \ny = 2\n", []edit{{"1", "3 #"}, {"\ny", "; y"}}, "x = 3 # \ny = 2\n", 1},
		{"good alone, with a load", "x = 1 \nload(\":a\", \"a\")\n", []edit{{"1", "3 #"}, {"\nload", "; load"}}, "x = 3 # \nload(\":a\", \"a\")\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := NewRegistry()
			if err := registry.Register(&Rule{Name: "edit", Severity: SeverityWarning, Run: func(pass *Pass) (any, error) {
				for _, e := range tc.edits {
					if i := bytes.Index(pass.Content, []byte(e.old)); i >= 0 {
						pass.Report(Finding{Line: 1, Column: 1, Replacement: &Replacement{Start: i, End: i + len(e.old), Content: e.text}})
					}
				}
				return nil, nil
			}}); err != nil {
				t.Fatal(err)
			}
			got, _, err := NewDriver(registry).FixContent(context.Background(), "x.bzl", []byte(tc.src), 10)
			if err != nil {
				t.Fatal(err)
			}
			if string(got.FixedContent) != tc.want || got.SkippedFixes != tc.skipped {
				t.Errorf("fixed %q, %d skipped; want %q, %d", got.FixedContent, got.SkippedFixes, tc.want, tc.skipped)
			}
		})
	}
}

func TestKeepsProgram(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		want          bool
	}{
		{"x = 1\n", "x = 2\n", true},
		{"load(\":a\", \"a\")\n", "", true},
		{"x = 1\ny = 2\n", "x = 1  # y = 2\n", false},
		{"x = 1  # why\n", "x = 1\n", false},
		{"f(1)\n", "f(\n    1,\n,\n)\n", false}, // buildtools parses it
		{"x: list[int] = 1\ny = 2\n", "x: list[int] = 1\n", false},
	} {
		if got := KeepsProgram("a.bzl", []byte(tc.before), []byte(tc.after)); got != tc.want {
			t.Errorf("KeepsProgram(%q, %q) = %t", tc.before, tc.after, got)
		}
	}
}

// Fixes that break the file only together: one of them is applied, also if
// the first two could be combined.
func TestApplySafelyFallsBackToOneFix(t *testing.T) {
	const src = "x = 1 \ny = 2\n"
	got, applied, skipped := applySafely("a.bzl", []byte(src), []*Replacement{
		{Start: 6, End: 8, Content: "; y"},
		{Start: 4, End: 5, Content: "3 #"},
		{Content: "load(\":b\", \"b\")\n"},
		{Content: "load(\":a\", \"a\")\n"},
	})
	if string(got) != "load(\":a\", \"a\")\n"+src || applied != 1 || skipped != 3 {
		t.Errorf("%q, %d applied, %d skipped", got, applied, skipped)
	}
}

// The text of a fix can look like a load, or hide one.
func TestApplySafelyCountsLoads(t *testing.T) {
	const src = "x = \"\"\"\nload(\n\"\"\"\nload(\":a\", \"a\")\ny = 1\n"
	at := func(old, text string) *Replacement {
		i := strings.Index(src, old)
		return &Replacement{Start: i, End: i + len(old), Content: text}
	}
	fixes := []*Replacement{at("load(\n", "text\n"), at("1", "2")}
	got, applied, _ := applySafely("a.bzl", []byte(src), fixes)
	if want := "x = \"\"\"\ntext\n\"\"\"\nload(\":a\", \"a\")\ny = 2\n"; string(got) != want || applied != 2 {
		t.Errorf("%q, %d applied", got, applied)
	}
}

func TestFixContentDiscardsPartialFailedCheckEdits(t *testing.T) {
	registry := NewRegistry()
	good := &Rule{Name: "a-good", Run: func(p *Pass) (any, error) {
		if string(p.Content) == "x = 1\n" {
			p.Report(Finding{Rule: "a-good", Replacement: &Replacement{Start: 4, End: 5, Content: "2"}})
		}
		return nil, nil
	}}
	bad := &Rule{Name: "b-check", Category: CheckCategory, Run: func(p *Pass) (any, error) {
		p.Report(Finding{Rule: "b-check", Replacement: &Replacement{Start: 4, End: 5, Content: "9"}})
		return nil, errors.New("broken check")
	}}
	if err := registry.Register(good, bad); err != nil {
		t.Fatal(err)
	}
	got, findings, err := NewDriver(registry).FixContent(t.Context(), "x.bzl", []byte("x = 1\n"), 10)
	if err == nil || !strings.Contains(err.Error(), "rule b-check: broken check") || string(got.FixedContent) != "x = 2\n" || got.AppliedFixes != 1 || len(findings) != 0 {
		t.Fatalf("result %+v, findings %+v, error %v", got, findings, err)
	}
}

func TestFixContentPreservesCheckErrorOnNonconvergence(t *testing.T) {
	registry := NewRegistry()
	toggle := &Rule{Name: "a-toggle", Run: func(p *Pass) (any, error) {
		next := "2"
		if string(p.Content) == "x = 2\n" {
			next = "1"
		}
		p.Report(Finding{Rule: "a-toggle", Replacement: &Replacement{Start: 4, End: 5, Content: next}})
		return nil, nil
	}}
	bad := &Rule{Name: "b-check", Category: CheckCategory, Run: func(p *Pass) (any, error) {
		if string(p.Content) == "x = 2\n" {
			return nil, errors.New("broken check")
		}
		return nil, nil
	}}
	if err := registry.Register(toggle, bad); err != nil {
		t.Fatal(err)
	}
	for limit, want := range map[int]string{1: "fix pass limit", 10: "fix cycle"} {
		got, findings, err := NewDriver(registry).FixContent(t.Context(), "x.bzl", []byte("x = 1\n"), limit)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "broken check") || got.FixedContent != nil || len(findings) > 0 {
			t.Errorf("limit %d: result %+v, findings %+v, error %v", limit, got, findings, err)
		}
	}
}
