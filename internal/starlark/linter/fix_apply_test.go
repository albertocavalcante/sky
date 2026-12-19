package linter

import (
	"math/rand/v2"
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
		want := "load(\":a.bzl\", \"a\")\n\nload(\":b.bzl\", \"b\")\n\na()\n\nb()\n"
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
