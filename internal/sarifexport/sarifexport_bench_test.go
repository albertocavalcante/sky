package sarifexport

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	sarif "github.com/albertocavalcante/sarif-go"
)

// BenchmarkManyFindingsOneFile exports 20,000 findings in one file, both with
// mapped columns and with line-only regions (a non-UTF-8 file). Export time
// must grow linearly with the number of findings, not with findings × size.
func BenchmarkManyFindingsOneFile(b *testing.B) {
	const n = 20000
	for _, tc := range []struct {
		name, line string
	}{
		{"columns", "x = undefined_name\n"},
		{"line-only", "x = undefined_name # caf\xe9\n"},
	} {
		content := []byte(strings.Repeat(tc.line, n))
		b.Run(tc.name, func(b *testing.B) {
			dir := b.TempDir()
			file := filepath.Join(dir, "a.star")
			for b.Loop() {
				r, err := New(dir, LFLines)
				if err != nil {
					b.Fatal(err)
				}
				r.AddSource(file, content)
				for line := 1; line <= n; line++ {
					r.Add(Finding{File: file, RuleID: "r", Message: "m", Level: "warning", Line: line, Column: 5, EndLine: line, EndColumn: 19})
				}
				if err := r.Write(io.Discard, sarif.Tool{Name: "bench"}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
