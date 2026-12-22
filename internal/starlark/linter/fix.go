// Package linter provides a configurable Starlark linter with extensible rules.
package linter

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/atomicfile"
	"github.com/albertocavalcante/sky/internal/diffutil"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// FixResult represents the result of applying fixes to a file.
type FixResult struct {
	// Path is the file path.
	Path string

	// OriginalContent is the original file content.
	OriginalContent []byte

	// FixedContent is the content after applying fixes.
	FixedContent []byte

	// AppliedFixes is the number of fixes that were applied.
	AppliedFixes int

	// SkippedFixes is the number of fixes skipped due to conflicts.
	SkippedFixes int
}

// HasChanges returns true if fixes were applied.
func (r *FixResult) HasChanges() bool {
	return !bytes.Equal(r.OriginalContent, r.FixedContent)
}

// Diff returns a unified diff between original and fixed content.
func (r *FixResult) Diff() string {
	return diffutil.UnifiedFile(r.Path, r.OriginalContent, r.FixedContent)
}

// ApplyFixes applies the given fixes to the content.
// Fixes are applied in reverse order (from end to start) to preserve byte offsets.
// Identical fixes (same Start, End and Content) are applied once. Insertions
// of whole lines at the same line start (such as two load statements) are
// applied together, in Content order. Of other fixes that overlap or start
// at the same offset, the first in (Start, End, Content) order wins and the
// others are skipped, so the result does not depend on the order of fixes.
func ApplyFixes(content []byte, fixes []*Replacement) ([]byte, int, int) {
	// Filter out nil fixes and validate
	var validFixes []*Replacement
	for _, fix := range fixes {
		if fix != nil && fix.Start >= 0 && fix.End >= fix.Start && fix.End <= len(content) &&
			!bytes.Equal(content[fix.Start:fix.End], []byte(fix.Content)) {
			validFixes = append(validFixes, fix)
		}
	}
	slices.SortFunc(validFixes, func(a, b *Replacement) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.End, b.End), strings.Compare(a.Content, b.Content))
	})

	var accepted []*Replacement
	applied, skipped := 0, 0
	for i, fix := range validFixes {
		if i > 0 && *fix == *validFixes[i-1] {
			continue // a duplicate of the previous fix
		}
		if n := len(accepted); n > 0 {
			last := accepted[n-1]
			if fix.Start == last.Start && insertsLines(content, fix) && insertsLines(content, last) {
				accepted[n-1] = &Replacement{Start: last.Start, End: last.End, Content: combineLineInsertions(last.Content, fix.Content)}
				applied++
				continue
			}
			if fix.Start < last.End || fix.Start == last.Start {
				skipped++
				continue
			}
		}
		accepted = append(accepted, fix)
		applied++
	}

	// Accepted fixes start at strictly increasing offsets; apply from the end.
	result := content
	for i := len(accepted) - 1; i >= 0; i-- {
		result = applyFix(result, accepted[i])
	}
	return result, applied, skipped
}

// combineLineInsertions removes only the separator between load insertions;
// unrelated whole-line insertions keep their original text and spacing.
func combineLineInsertions(first, second string) string {
	if strings.HasPrefix(first, "load(") && strings.HasPrefix(second, "load(") {
		switch {
		case strings.HasSuffix(first, "\r\n\r\n"):
			first = strings.TrimSuffix(first, "\r\n")
		case strings.HasSuffix(first, "\n\n"):
			first = strings.TrimSuffix(first, "\n")
		}
	}
	return first + second
}

// insertsLines reports whether fix inserts whole lines: it replaces nothing,
// starts at a line start (or after a byte order mark) and ends with a newline.
func insertsLines(content []byte, fix *Replacement) bool {
	return fix.Start == fix.End && strings.HasSuffix(fix.Content, "\n") &&
		(fix.Start == len(content)-len(source.WithoutBOM(content)) || content[fix.Start-1] == '\n')
}

// applyFix applies a single fix to content.
func applyFix(content []byte, fix *Replacement) []byte {
	// Build new content: before + replacement + after
	before := content[:fix.Start]
	after := content[fix.End:]

	result := make([]byte, 0, len(before)+len(fix.Content)+len(after))
	result = append(result, before...)
	result = append(result, fix.Content...)
	result = append(result, after...)

	return result
}

// FixContent re-lints each intermediate version until no edit applies. It
// never writes the file and reports a cycle or exhausted progress budget as
// an error, so callers can avoid publishing a partial result. A lower
// outstanding fix count renews the budget; repeated growth cannot renew it.
func (d *Driver) FixContent(ctx context.Context, path string, content []byte, maxPasses int) (FixResult, []Finding, error) {
	result := FixResult{Path: path, OriginalContent: bytes.Clone(content)}
	if maxPasses < 1 {
		return result, nil, fmt.Errorf("fix pass limit must be positive")
	}
	current := bytes.Clone(content)
	seen := map[[sha256.Size]byte]bool{sha256.Sum256(current): true}
	lowestRemaining, stagnantPasses := -1, 0
	for {
		if err := ctx.Err(); err != nil {
			return result, nil, err
		}
		findings, err := d.RunContentContext(ctx, path, current)
		if err != nil {
			return result, nil, err
		}
		var fixes []*Replacement
		for _, finding := range findings {
			if finding.Replacement != nil {
				fixes = append(fixes, finding.Replacement)
			}
		}
		next, applied, skipped := ApplyFixes(current, fixes)
		if applied == 0 || bytes.Equal(current, next) {
			result.SkippedFixes = skipped
			result.FixedContent = current
			return result, findings, nil
		}
		if lowestRemaining < 0 || len(fixes) < lowestRemaining {
			lowestRemaining = len(fixes)
			stagnantPasses = 0
		}
		if stagnantPasses >= maxPasses {
			return result, nil, fmt.Errorf("fix pass limit %d reached without reducing outstanding fixes for %s", maxPasses, path)
		}
		digest := sha256.Sum256(next)
		if seen[digest] {
			return result, nil, fmt.Errorf("fix cycle detected for %s", path)
		}
		seen[digest] = true
		result.AppliedFixes += applied
		stagnantPasses++
		current = next
	}
}

// FixFilesUntilStable computes edits in memory before any file is written.
// It returns converged results and any per-file errors; canceled runs return
// no edits. Files that fail to converge are never included.
func (d *Driver) FixFilesUntilStable(ctx context.Context, findings []Finding, maxPasses int) ([]FixResult, error) {
	byFile := make(map[string][]Finding)
	for _, finding := range findings {
		if finding.Replacement != nil {
			byFile[finding.FilePath] = append(byFile[finding.FilePath], finding)
		}
	}
	var results []FixResult
	var failures []error
	for _, path := range realFiles(byFile) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		content, err := filekind.ReadRegularFile(path)
		if err != nil {
			failures = append(failures, fmt.Errorf("reading %s: %w", path, err))
			continue
		}
		if err := validateFindingSources(content, byFile[path]); err != nil {
			failures = append(failures, fmt.Errorf("fixing %s: %w", path, err))
			continue
		}
		result, _, err := d.FixContent(ctx, path, content, maxPasses)
		if err != nil {
			failures = append(failures, fmt.Errorf("fixing %s: %w", path, err))
			continue
		}
		results = append(results, result)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, errors.Join(failures...)
}

// realFiles returns the sorted paths of byFile, one for each file on disk: a
// file that is also reachable through symlinks, or in other letter case on a
// case-insensitive file system, must be fixed and written once. Hard links are
// separate files, because writing one leaves the others as they are.
// A path with the file's own name is preferred, because the name selects the
// rules.
func realFiles(byFile map[string][]Finding) []string {
	chosen := make(map[string]string)    // resolved path to path
	spellings := make(map[string]string) // resolved path in lower case to resolved path
	for _, path := range slices.Sorted(maps.Keys(byFile)) {
		target := path
		if abs, err := filepath.Abs(path); err == nil {
			target = abs
		}
		if resolved, err := filepath.EvalSymlinks(target); err == nil {
			target = resolved
		}
		if lower := strings.ToLower(target); spellings[lower] == "" {
			spellings[lower] = target
		} else if sameFile(spellings[lower], target) {
			target = spellings[lower]
		}
		name := filepath.Base(target)
		if old, ok := chosen[target]; !ok || (filepath.Base(old) != name && filepath.Base(path) == name) {
			chosen[target] = path
		}
	}
	return slices.Sorted(maps.Values(chosen))
}

func sameFile(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// FixFiles applies driver-produced findings only when their source snapshots
// still match the files. It returns results without writing any files.
func FixFiles(findings []Finding) ([]FixResult, error) {
	// Group findings by file
	byFile := make(map[string][]Finding)
	for _, f := range findings {
		if f.Replacement != nil {
			byFile[f.FilePath] = append(byFile[f.FilePath], f)
		}
	}

	var results []FixResult
	for _, path := range realFiles(byFile) {
		result, err := fixFile(path, byFile[path])
		if err != nil {
			return nil, fmt.Errorf("fixing %s: %w", path, err)
		}
		results = append(results, result)
	}

	return results, nil
}

// fixFile applies fixes to a single file.
func fixFile(path string, findings []Finding) (FixResult, error) {
	content, err := filekind.ReadRegularFile(path)
	if err != nil {
		return FixResult{}, fmt.Errorf("reading file: %w", err)
	}

	if err := validateFindingSources(content, findings); err != nil {
		return FixResult{}, err
	}
	var fixes []*Replacement
	for _, f := range findings {
		if f.Replacement != nil {
			fixes = append(fixes, f.Replacement)
		}
	}

	fixed, applied, skipped := ApplyFixes(content, fixes)

	return FixResult{
		Path:            path,
		OriginalContent: content,
		FixedContent:    fixed,
		AppliedFixes:    applied,
		SkippedFixes:    skipped,
	}, nil
}

// Replacement offsets and initial fix selection are valid only for the exact
// source on which the driver ran.
func validateFindingSources(content []byte, findings []Finding) error {
	for _, f := range findings {
		if f.Replacement != nil && (f.source == nil || !bytes.Equal(content, f.source.content)) {
			return fmt.Errorf("source changed or finding has no source snapshot; re-run lint")
		}
	}
	return nil
}

// WriteFixResults writes the fixed content back to files.
// Only writes files that have changes.
func WriteFixResults(results []FixResult) error {
	// Check the full batch first, so a stale later file does not cause earlier
	// results to be written. Recheck each file immediately before replacing it.
	for _, r := range results {
		if r.HasChanges() {
			if err := checkFixSource(r); err != nil {
				return err
			}
		}
	}
	for _, r := range results {
		if r.HasChanges() {
			if err := checkFixSource(r); err != nil {
				return err
			}
			if err := atomicfile.Replace(r.Path, r.FixedContent, 0o644); err != nil {
				return fmt.Errorf("writing %s: %w", r.Path, err)
			}
		}
	}
	return nil
}

// This detects observed edits, but a portable path-based rename cannot be an
// atomic compare-and-swap against a concurrent writer between check and rename.
func checkFixSource(r FixResult) error {
	current, err := filekind.ReadRegularFile(r.Path)
	if err != nil {
		return fmt.Errorf("checking %s: %w", r.Path, err)
	}
	if !bytes.Equal(current, r.OriginalContent) {
		return fmt.Errorf("checking %s: source changed; re-run lint", r.Path)
	}
	return nil
}

// FixableCount returns the number of findings that have fixes.
func FixableCount(findings []Finding) int {
	count := 0
	for _, f := range findings {
		if f.Replacement != nil {
			count++
		}
	}
	return count
}
