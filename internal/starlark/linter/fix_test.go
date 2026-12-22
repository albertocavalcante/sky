package linter

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestApplyFixes(t *testing.T) {
	tests := []struct {
		name    string
		content string
		fixes   []*Replacement
		want    string
		applied int
		skipped int
	}{
		{
			name:    "no fixes",
			content: "hello world",
			fixes:   nil,
			want:    "hello world",
			applied: 0,
			skipped: 0,
		},
		{
			name:    "single fix",
			content: "hello world",
			fixes: []*Replacement{
				{Content: "there", Start: 6, End: 11},
			},
			want:    "hello there",
			applied: 1,
			skipped: 0,
		},
		{
			name:    "multiple non-overlapping fixes",
			content: "aaa bbb ccc",
			fixes: []*Replacement{
				{Content: "AAA", Start: 0, End: 3},
				{Content: "CCC", Start: 8, End: 11},
			},
			want:    "AAA bbb CCC",
			applied: 2,
			skipped: 0,
		},
		{
			name:    "overlapping fixes - second skipped",
			content: "hello world",
			fixes: []*Replacement{
				{Content: "HELLO", Start: 0, End: 5},
				{Content: "LO WO", Start: 3, End: 8}, // overlaps with first
			},
			want:    "HELLO world",
			applied: 1,
			skipped: 1,
		},
		{
			name:    "insert at position",
			content: "hello world",
			fixes: []*Replacement{
				{Content: " beautiful", Start: 5, End: 5}, // insert, not replace
			},
			want:    "hello beautiful world",
			applied: 1,
			skipped: 0,
		},
		{
			name:    "delete text",
			content: "hello beautiful world",
			fixes: []*Replacement{
				{Content: "", Start: 5, End: 15}, // delete " beautiful"
			},
			want:    "hello world",
			applied: 1,
			skipped: 0,
		},
		{
			name:    "nil fix in list",
			content: "hello world",
			fixes: []*Replacement{
				nil,
				{Content: "there", Start: 6, End: 11},
			},
			want:    "hello there",
			applied: 1,
			skipped: 0,
		},
		{
			name:    "invalid fix bounds",
			content: "hello",
			fixes: []*Replacement{
				{Content: "x", Start: -1, End: 2},  // invalid start
				{Content: "y", Start: 0, End: 100}, // end beyond content
			},
			want:    "hello",
			applied: 0,
			skipped: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, applied, skipped := ApplyFixes([]byte(tt.content), tt.fixes)
			if string(got) != tt.want {
				t.Errorf("ApplyFixes() content = %q, want %q", string(got), tt.want)
			}
			if applied != tt.applied {
				t.Errorf("ApplyFixes() applied = %d, want %d", applied, tt.applied)
			}
			if skipped != tt.skipped {
				t.Errorf("ApplyFixes() skipped = %d, want %d", skipped, tt.skipped)
			}
		})
	}
}

func TestFixResult_Diff(t *testing.T) {
	result := FixResult{
		Path:            "test.star",
		OriginalContent: []byte("hello world\n"),
		FixedContent:    []byte("hello there\n"),
		AppliedFixes:    1,
	}

	diff := result.Diff()
	if diff == "" {
		t.Error("Diff() returned empty string for changed content")
	}

	// Check that diff contains expected markers
	if !containsString(diff, "---") || !containsString(diff, "+++") {
		t.Error("Diff() should contain unified diff markers")
	}
	if !containsString(diff, "-hello world") || !containsString(diff, "+hello there") {
		t.Error("Diff() should show the actual changes")
	}
}

func TestFixResult_HasChanges(t *testing.T) {
	tests := []struct {
		name     string
		original string
		fixed    string
		want     bool
	}{
		{
			name:     "no changes",
			original: "hello",
			fixed:    "hello",
			want:     false,
		},
		{
			name:     "has changes",
			original: "hello",
			fixed:    "world",
			want:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := FixResult{
				OriginalContent: []byte(tt.original),
				FixedContent:    []byte(tt.fixed),
			}
			if got := r.HasChanges(); got != tt.want {
				t.Errorf("HasChanges() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFixableCount(t *testing.T) {
	findings := []Finding{
		{Message: "no fix"},
		{Message: "has fix", Replacement: &Replacement{Content: "x", Start: 0, End: 1}},
		{Message: "also no fix"},
		{Message: "another fix", Replacement: &Replacement{Content: "y", Start: 2, End: 3}},
	}

	if got := FixableCount(findings); got != 2 {
		t.Errorf("FixableCount() = %d, want 2", got)
	}
}

func containsString(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		(len(s) > 0 && len(substr) > 0 && findSubstring(s, substr)))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// A final line without a newline must stay distinguishable from one with it,
// and carry git's marker so the diff stays applicable.
func TestFixResult_DiffNoTrailingNewline(t *testing.T) {
	r := FixResult{Path: "f.bzl", OriginalContent: []byte("a\nb"), FixedContent: []byte("a\nb\n")}
	want := "--- a/f.bzl\n+++ b/f.bzl\n@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+b\n"
	if got := r.Diff(); got != want {
		t.Errorf("Diff() =\n%q\nwant\n%q", got, want)
	}
}

func TestFixFilesUntilStableOrder(t *testing.T) {
	dir := t.TempDir()
	registry := NewRegistry()
	if err := registry.Register(&Rule{Name: "replace", Run: func(pass *Pass) (any, error) {
		if string(pass.Content) == "x = 1\n" {
			pass.Report(Finding{Replacement: &Replacement{Start: 4, End: 5, Content: "2"}})
		}
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	driver := NewDriver(registry)
	var findings []Finding
	for _, name := range []string{"z.star", "a.star"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x = 1\n"), 0600); err != nil {
			t.Fatal(err)
		}
		found, err := driver.RunContent(path, []byte("x = 1\n"))
		if err != nil {
			t.Fatal(err)
		}
		findings = append(findings, found...)
	}
	got, err := driver.FixFilesUntilStable(context.Background(), findings, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || filepath.Base(got[0].Path) != "a.star" || filepath.Base(got[1].Path) != "z.star" {
		t.Errorf("order = %+v", got)
	}
}

func TestFixFilesUntilStableRejectsStaleFindings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.star")
	original := []byte("x = 1\n")
	if err := os.WriteFile(path, original, 0644); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.Register(&Rule{Name: "replace", Run: func(pass *Pass) (any, error) {
		if string(pass.Content) == "x = 1\n" {
			pass.Report(Finding{Replacement: &Replacement{Start: 4, End: 5, Content: "2"}})
		}
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	driver := NewDriver(registry)
	fix := func(findings []Finding) error {
		_, err := driver.FixFilesUntilStable(context.Background(), findings, 3)
		return err
	}
	findings, err := driver.RunContent(path, original)
	if err != nil {
		t.Fatal(err)
	}
	if err := fix(findings); err != nil {
		t.Fatalf("unchanged snapshot: %v", err)
	}
	// The driver owns its snapshot even if a caller reuses the input buffer.
	original[4] = '8'
	if err := fix(findings); err != nil {
		t.Fatalf("mutating input changed snapshot: %v", err)
	}
	if err := fix([]Finding{{FilePath: path, Replacement: &Replacement{Start: 0, End: 1, Content: "y"}}}); err == nil {
		t.Fatal("accepted a finding without a source snapshot")
	}
	if err := os.WriteFile(path, []byte("x = 9\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := fix(findings); err == nil {
		t.Fatal("accepted offsets from stale source")
	}
}

func TestWriteFixResultsRejectsChangedFileBeforeAnyWrite(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "a.star")
	second := filepath.Join(root, "b.star")
	for _, p := range []string{first, second} {
		if err := os.WriteFile(p, []byte("original"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	results := []FixResult{{Path: first, OriginalContent: []byte("original"), FixedContent: []byte("fixed")}, {Path: second, OriginalContent: []byte("original"), FixedContent: []byte("fixed")}}
	if err := os.WriteFile(second, []byte("external"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFixResults(results); err == nil {
		t.Fatal("overwrote a changed source")
	}
	for p, want := range map[string]string{first: "original", second: "external"} {
		got, err := os.ReadFile(p)
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", p, got, err, want)
		}
	}
}

func TestFixFilesUntilStableRequiresCurrentFindings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.star")
	original := []byte("x = 1\n")
	if err := os.WriteFile(path, original, 0644); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.Register(&Rule{Name: "replace", Run: func(pass *Pass) (any, error) {
		if string(pass.Content) == "x = 1\n" {
			pass.Report(Finding{Replacement: &Replacement{Start: 4, End: 5, Content: "2"}})
		}
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	driver := NewDriver(registry)
	findings, err := driver.RunContent(path, original)
	if err != nil {
		t.Fatal(err)
	}
	results, err := driver.FixFilesUntilStable(context.Background(), findings, 3)
	if err != nil || len(results) != 1 || string(results[0].FixedContent) != "x = 2\n" {
		t.Fatalf("convergence = %+v, %v", results, err)
	}
	if err := os.WriteFile(path, []byte("x = 9\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.FixFilesUntilStable(context.Background(), findings, 3); err == nil {
		t.Fatal("accepted stale findings")
	}
}
