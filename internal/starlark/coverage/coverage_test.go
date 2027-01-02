package coverage

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLineCoverage(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		lc := NewLineCoverage()
		lc.Compute()

		if lc.TotalLines != 0 {
			t.Errorf("TotalLines = %d, want 0", lc.TotalLines)
		}
		if lc.CoveredLines != 0 {
			t.Errorf("CoveredLines = %d, want 0", lc.CoveredLines)
		}
		if lc.Percentage() != 100.0 {
			t.Errorf("Percentage = %f, want 100.0", lc.Percentage())
		}
	})

	t.Run("with hits", func(t *testing.T) {
		lc := NewLineCoverage()
		lc.RecordHit(1)
		lc.RecordHit(1)
		lc.RecordHit(2)
		lc.Hits[3] = 0 // Line exists but not covered
		lc.Compute()

		if lc.TotalLines != 3 {
			t.Errorf("TotalLines = %d, want 3", lc.TotalLines)
		}
		if lc.CoveredLines != 2 {
			t.Errorf("CoveredLines = %d, want 2", lc.CoveredLines)
		}
		if lc.Hits[1] != 2 {
			t.Errorf("Hits[1] = %d, want 2", lc.Hits[1])
		}
	})

	t.Run("lines sorted", func(t *testing.T) {
		lc := NewLineCoverage()
		lc.RecordHit(10)
		lc.RecordHit(5)
		lc.RecordHit(15)

		lines := lc.Lines()
		if len(lines) != 3 {
			t.Fatalf("len(Lines) = %d, want 3", len(lines))
		}
		if lines[0] != 5 || lines[1] != 10 || lines[2] != 15 {
			t.Errorf("Lines = %v, want [5 10 15]", lines)
		}
	})
}

func TestFileCoverage(t *testing.T) {
	fc := NewFileCoverage("/path/to/file.star")

	if fc.Path != "/path/to/file.star" {
		t.Errorf("Path = %q, want /path/to/file.star", fc.Path)
	}
	if fc.Lines == nil {
		t.Error("Lines is nil")
	}
	if fc.Functions == nil {
		t.Error("Functions is nil")
	}
}

func TestReport(t *testing.T) {
	t.Run("empty report", func(t *testing.T) {
		r := NewReport()
		r.Compute()

		if r.TotalLines != 0 {
			t.Errorf("TotalLines = %d, want 0", r.TotalLines)
		}
		if r.Percentage() != 100.0 {
			t.Errorf("Percentage = %f, want 100.0", r.Percentage())
		}
	})

	t.Run("add files", func(t *testing.T) {
		r := NewReport()

		fc1 := r.AddFile("a.star")
		fc1.Lines.RecordHit(1)
		fc1.Lines.RecordHit(2)

		fc2 := r.AddFile("b.star")
		fc2.Lines.RecordHit(1)
		fc2.Lines.Hits[2] = 0

		r.Compute()

		if r.TotalLines != 4 {
			t.Errorf("TotalLines = %d, want 4", r.TotalLines)
		}
		if r.CoveredLines != 3 {
			t.Errorf("CoveredLines = %d, want 3", r.CoveredLines)
		}
	})

	t.Run("get file", func(t *testing.T) {
		r := NewReport()
		r.AddFile("exists.star")

		if r.GetFile("exists.star") == nil {
			t.Error("GetFile returned nil for existing file")
		}
		if r.GetFile("missing.star") != nil {
			t.Error("GetFile returned non-nil for missing file")
		}
	})

	t.Run("file paths sorted", func(t *testing.T) {
		r := NewReport()
		r.AddFile("z.star")
		r.AddFile("a.star")
		r.AddFile("m.star")

		paths := r.FilePaths()
		if len(paths) != 3 {
			t.Fatalf("len(FilePaths) = %d, want 3", len(paths))
		}
		if paths[0] != "a.star" || paths[1] != "m.star" || paths[2] != "z.star" {
			t.Errorf("FilePaths = %v, want [a.star m.star z.star]", paths)
		}
	})

	t.Run("merge", func(t *testing.T) {
		r1 := NewReport()
		fc1 := r1.AddFile("shared.star")
		fc1.Lines.RecordHit(1)
		fc1.Lines.RecordHit(2)
		r1.AddFile("only1.star")

		r2 := NewReport()
		fc2 := r2.AddFile("shared.star")
		fc2.Lines.RecordHit(2)
		fc2.Lines.RecordHit(3)
		r2.AddFile("only2.star")

		r1.Merge(r2)

		if len(r1.Files) != 3 {
			t.Errorf("len(Files) = %d, want 3", len(r1.Files))
		}

		shared := r1.GetFile("shared.star")
		if shared.Lines.Hits[1] != 1 {
			t.Errorf("shared Hits[1] = %d, want 1", shared.Lines.Hits[1])
		}
		if shared.Lines.Hits[2] != 2 {
			t.Errorf("shared Hits[2] = %d, want 2", shared.Lines.Hits[2])
		}
		if shared.Lines.Hits[3] != 1 {
			t.Errorf("shared Hits[3] = %d, want 1", shared.Lines.Hits[3])
		}
	})
}

func TestCollector(t *testing.T) {
	c := NewCollector()

	c.BeforeExec("file.star", 1)
	c.BeforeExec("file.star", 1)
	c.BeforeExec("file.star", 2)
	c.EnterFunction("file.star", "test_foo", 5)
	c.EnterFunction("file.star", "test_foo", 5)

	report := c.Report()

	fc := report.GetFile("file.star")
	if fc == nil {
		t.Fatal("file.star not in report")
	}

	if fc.Lines.Hits[1] != 2 {
		t.Errorf("Hits[1] = %d, want 2", fc.Lines.Hits[1])
	}
	if fc.Lines.Hits[2] != 1 {
		t.Errorf("Hits[2] = %d, want 1", fc.Lines.Hits[2])
	}

	fn := fc.Functions["test_foo"]
	if fn == nil {
		t.Fatal("test_foo not in functions")
	}
	if fn.Hits != 2 {
		t.Errorf("test_foo.Hits = %d, want 2", fn.Hits)
	}
}

func TestTextReporter(t *testing.T) {
	report := NewReport()
	fc := report.AddFile("test.star")
	fc.Lines.RecordHit(1)
	fc.Lines.RecordHit(2)
	fc.Lines.Hits[3] = 0

	var buf bytes.Buffer
	r := &TextReporter{Verbose: true, ShowMissing: true}
	if err := r.Report(&buf, report); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	output := buf.String()
	if !strings.Contains(output, "test.star") {
		t.Error("output should contain filename")
	}
	if !strings.Contains(output, "66.7%") {
		t.Errorf("output should contain coverage percentage, got: %s", output)
	}
	if !strings.Contains(output, "Missing: 3") {
		t.Error("output should contain missing lines")
	}
}

func TestJSONReporter(t *testing.T) {
	report := NewReport()
	fc := report.AddFile("test.star")
	fc.Lines.RecordHit(1)
	fc.Lines.Hits[2] = 0

	var buf bytes.Buffer
	r := &JSONReporter{Pretty: true}
	if err := r.Report(&buf, report); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	var jr JSONReport
	if err := json.Unmarshal(buf.Bytes(), &jr); err != nil {
		t.Fatalf("JSON unmarshal failed: %v", err)
	}

	if jr.TotalLines != 2 {
		t.Errorf("TotalLines = %d, want 2", jr.TotalLines)
	}
	if jr.CoveredLines != 1 {
		t.Errorf("CoveredLines = %d, want 1", jr.CoveredLines)
	}
	if len(jr.Files) != 1 {
		t.Fatalf("len(Files) = %d, want 1", len(jr.Files))
	}
	if jr.Files[0].Path != "test.star" {
		t.Errorf("Files[0].Path = %q, want test.star", jr.Files[0].Path)
	}
}

func TestCoberturaReporter(t *testing.T) {
	report := NewReport()
	fc := report.AddFile("src/test.star")
	fc.Lines.RecordHit(1)
	fc.Lines.RecordHit(2)

	var buf bytes.Buffer
	r := &CoberturaReporter{SourceDir: "/workspace"}
	if err := r.Report(&buf, report); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	output := buf.String()
	if !strings.Contains(output, "<?xml version=") {
		t.Error("output should contain XML header")
	}
	if !strings.Contains(output, "<coverage") {
		t.Error("output should contain coverage element")
	}
	if !strings.Contains(output, "src/test.star") {
		t.Error("output should contain filename")
	}
}

func TestLCOVReporter(t *testing.T) {
	report := NewReport()
	fc := report.AddFile("test.star")
	fc.Lines.RecordHit(1)
	fc.Lines.RecordHit(2)
	fc.Functions["test_foo"] = &FunctionCoverage{
		Name:      "test_foo",
		StartLine: 1,
		Hits:      3,
	}

	var buf bytes.Buffer
	r := &LCOVReporter{}
	if err := r.Report(&buf, report); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	output := buf.String()
	if !strings.Contains(output, "SF:test.star") {
		t.Error("output should contain SF line")
	}
	if !strings.Contains(output, "DA:1,1") {
		t.Error("output should contain DA line")
	}
	if !strings.Contains(output, "FN:1,test_foo") {
		t.Error("output should contain FN line")
	}
	if !strings.Contains(output, "end_of_record") {
		t.Error("output should contain end_of_record")
	}
}

func TestLCOVRejectsRecordInjection(t *testing.T) {
	for _, tc := range []struct{ name, path, function string }{
		{"line feed in path", "bad\nSF:forged", ""},
		{"carriage return in path", "bad\rSF:forged", ""},
		{"nul in path", "bad\x00file", ""},
		{"line feed in function", "valid.star", "f\nSF:forged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := NewReport()
			report.AddFile("a-valid.star").Lines.RecordHit(1)
			file := report.AddFile(tc.path)
			file.Lines.RecordHit(1)
			if tc.function != "" {
				file.Functions[tc.function] = &FunctionCoverage{Name: tc.function, StartLine: 1, Hits: 1}
			}
			var out bytes.Buffer
			if err := (&LCOVReporter{}).Report(&out, report); err == nil {
				t.Fatal("accepted an unsafe LCOV record field")
			}
			if out.Len() != 0 {
				t.Errorf("wrote partial output: %q", out.String())
			}
		})
	}
}

func TestHTMLReporter(t *testing.T) {
	report := NewReport()
	fc := report.AddFile("test.star")
	fc.Lines.RecordHit(1)
	fc.Lines.RecordHit(2)
	fc.Lines.Hits[3] = 0 // uncovered line

	var buf bytes.Buffer
	r := &HTMLReporter{Title: "Test Coverage"}
	if err := r.Report(&buf, report); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	output := buf.String()
	if !strings.Contains(output, "<!DOCTYPE html>") {
		t.Error("output should contain DOCTYPE")
	}
	if !strings.Contains(output, "<title>Test Coverage</title>") {
		t.Error("output should contain title")
	}
	if !strings.Contains(output, "test.star") {
		t.Error("output should contain filename")
	}
	if !strings.Contains(output, "line-covered") {
		t.Error("output should contain covered line class")
	}
	if !strings.Contains(output, "line-uncovered") {
		t.Error("output should contain uncovered line class")
	}
	if !strings.Contains(output, "66.7%") {
		t.Errorf("output should contain coverage percentage, got: %s", output)
	}
}

func TestHTMLReporterEscaping(t *testing.T) {
	report := NewReport()
	fc := report.AddFile("path/with<special>&chars.star")
	fc.Lines.RecordHit(1)

	var buf bytes.Buffer
	r := &HTMLReporter{}
	if err := r.Report(&buf, report); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	output := buf.String()
	if strings.Contains(output, "<special>") {
		t.Error("output should escape < and > characters")
	}
	if !strings.Contains(output, "&lt;special&gt;") {
		t.Error("output should contain escaped characters")
	}
}

func TestFormatLineRanges(t *testing.T) {
	tests := []struct {
		lines []int
		want  string
	}{
		{nil, ""},
		{[]int{1}, "1"},
		{[]int{1, 2, 3}, "1-3"},
		{[]int{1, 3, 5}, "1, 3, 5"},
		{[]int{1, 2, 3, 10, 11, 20}, "1-3, 10-11, 20"},
	}

	for _, tt := range tests {
		got := formatLineRanges(tt.lines)
		if got != tt.want {
			t.Errorf("formatLineRanges(%v) = %q, want %q", tt.lines, got, tt.want)
		}
	}
}

func TestMergeNilAndTotals(t *testing.T) {
	r := NewReport()
	r.AddFile("a.star").Lines.RecordHit(1)
	r.Merge(nil)
	other := NewReport()
	other.AddFile("a.star").Lines.Register(2)
	r.Merge(other)
	if r.TotalLines != 2 || r.CoveredLines != 1 {
		t.Fatalf("totals = %d/%d, want 1/2", r.CoveredLines, r.TotalLines)
	}
}

func TestMergeConcurrentAndSelf(t *testing.T) {
	a, b := NewReport(), NewReport()
	a.AddFile("a").Lines.RecordHit(1)
	b.AddFile("b").Lines.RecordHit(2)
	done := make(chan struct{}, 3)
	go func() { a.Merge(a); done <- struct{}{} }()
	go func() { a.Merge(b); done <- struct{}{} }()
	go func() { b.Merge(a); done <- struct{}{} }()
	for i := 0; i < 3; i++ {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("merge deadlocked")
		}
	}
}

func TestCollectorReportSnapshot(t *testing.T) {
	c := NewCollector()
	c.BeforeExec("a", 1)
	snapshot := c.Report()
	c.BeforeExec("a", 1)
	if got := snapshot.Files["a"].Lines.Hits[1]; got != 1 {
		t.Fatalf("snapshot changed: %d", got)
	}
}

func TestJSONReporterEmptyFilesAndHits(t *testing.T) {
	report := NewReport()
	var out bytes.Buffer
	if err := (&JSONReporter{}).Report(&out, report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"files":[]`) {
		t.Fatalf("empty files: %s", out.String())
	}
	out.Reset()
	report.AddFile("a").Lines.RecordHit(4)
	if err := (&JSONReporter{}).Report(&out, report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"lines":{"4":1}`) {
		t.Fatalf("missing hits: %s", out.String())
	}
}

func TestCoberturaRelativeSource(t *testing.T) {
	report := NewReport()
	root := t.TempDir()
	report.AddFile(filepath.Join(root, "pkg", "a.star")).Lines.RecordHit(1)
	var out bytes.Buffer
	if err := (&CoberturaReporter{SourceDir: root}).Report(&out, report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `filename="pkg/a.star"`) || !strings.Contains(out.String(), `name="pkg"`) {
		t.Fatal(out.String())
	}
}

func TestReportersConcurrentWithMerge(t *testing.T) {
	target, source := NewReport(), NewReport()
	source.AddFile("a").Lines.RecordHit(1)
	reporters := []Reporter{&TextReporter{Verbose: true}, &JSONReporter{}, &CoberturaReporter{}, &HTMLReporter{}, &LCOVReporter{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			target.Merge(source)
		}
	}()
	for _, reporter := range reporters {
		for i := 0; i < 10; i++ {
			var out bytes.Buffer
			if err := reporter.Report(&out, target); err != nil {
				t.Fatal(err)
			}
		}
	}
	<-done
}

func TestCoberturaRelativeSourceDir(t *testing.T) {
	root := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, root)
	if err != nil {
		t.Skip(err)
	}
	report := NewReport()
	report.AddFile(filepath.Join(root, "pkg", "a.star")).Lines.RecordHit(1)
	var out bytes.Buffer
	if err := (&CoberturaReporter{SourceDir: relative}).Report(&out, report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `filename="pkg/a.star"`) {
		t.Fatal(out.String())
	}
}

// skytest names files relative to the working directory, not to SourceDir.
func TestCoberturaRelativePathBelowSourceDir(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	for source, want := range map[string]string{"": "src/a.star", ".": "src/a.star", "src": "a.star", filepath.Join(root, "src"): "a.star", "other": "src/a.star"} {
		report := NewReport()
		report.AddFile("src/a.star").Lines.RecordHit(1)
		var out bytes.Buffer
		if err := (&CoberturaReporter{SourceDir: source}).Report(&out, report); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `filename="`+want+`"`) {
			t.Errorf("SourceDir %q: %s", source, out.String())
		}
	}
}

func TestCollectorIgnoresNonpositiveLines(t *testing.T) {
	c := NewCollector()
	c.BeforeExec("a", 0)
	c.BeforeExec("a", -1)
	c.RegisterLine("a", 0)
	c.RegisterLine("a", -1)
	if got := c.Report(); len(got.Files) != 0 {
		t.Fatalf("invalid lines recorded: %+v", got.Files)
	}
}

func TestDecodeJSONLegacyAndVersionedRoundTrip(t *testing.T) {
	for _, input := range []string{
		"{\"files\":{\"a.star\":{\"lines\":{\"1\":2,\"2\":0}}}}",
		"{\"schema_version\":2,\"files\":[{\"path\":\"a.star\",\"lines\":{\"1\":2,\"2\":0}}]}",
	} {
		report, err := DecodeJSON([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		if report.TotalLines != 2 || report.CoveredLines != 1 || report.Files["a.star"].Lines.Hits[1] != 2 {
			t.Fatalf("unexpected report: %+v", report)
		}
		var out bytes.Buffer
		if err := (&JSONReporter{}).Report(&out, report); err != nil {
			t.Fatal(err)
		}
		again, err := DecodeJSON(out.Bytes())
		if err != nil || again.TotalLines != 2 {
			t.Fatalf("roundtrip: %+v %v", again, err)
		}
	}
}

func TestDecodeJSONRejectsWrongVersionAndShape(t *testing.T) {
	for _, input := range []string{"{\"schema_version\":3,\"files\":[]}", "{\"schema_version\":2,\"files\":{}}"} {
		if _, err := DecodeJSON([]byte(input)); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestCoverageRejectsMissingFilesAndTruncatesUTF8(t *testing.T) {
	for _, input := range []string{`{}`, `{"files":null}`} {
		if _, err := DecodeJSON([]byte(input)); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
	path := "/proj/" + strings.Repeat("ção/", 20) + "x.star"
	report := NewReport()
	report.AddFile(path).Lines.RecordHit(1)
	var out bytes.Buffer
	if err := (&TextReporter{Verbose: true}).Report(&out, report); err != nil || !utf8.Valid(out.Bytes()) {
		t.Fatalf("invalid UTF-8 output %q, err=%v", out.Bytes(), err)
	}
}

func TestCoberturaSourceDirectorySymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	link := filepath.Join(root, "link")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(real, "lib.star")
	if err := os.WriteFile(file, []byte("x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	report := NewReport()
	report.AddFile(file).Lines.RecordHit(1)
	var out bytes.Buffer
	if err := (&CoberturaReporter{SourceDir: link}).Report(&out, report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `filename="lib.star"`) {
		t.Fatalf("output=%s", out.String())
	}
}

func TestCoberturaSourceSymlinkRetainsMissingLexicalPath(t *testing.T) {
	root := t.TempDir()
	real, link := filepath.Join(root, "real"), filepath.Join(root, "link")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	report := NewReport()
	report.AddFile(filepath.Join(link, "missing.star")).Lines.RecordHit(1)
	var out bytes.Buffer
	if err := (&CoberturaReporter{SourceDir: link}).Report(&out, report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `filename="missing.star"`) {
		t.Fatalf("output=%s", out.String())
	}
}

func TestCoberturaSourceDoesNotRelativizeSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(root, "external.star")
	if err := os.WriteFile(external, []byte("x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(source, "escape.star")
	if err := os.Symlink(external, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	report := NewReport()
	report.AddFile(link).Lines.RecordHit(1)
	var out bytes.Buffer
	if err := (&CoberturaReporter{SourceDir: source}).Report(&out, report); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), `filename="escape.star"`) {
		t.Fatalf("symlink escape was relativized: %s", out.String())
	}
}

func TestHTMLFileDisclosure(t *testing.T) {
	report := NewReport()
	report.AddFile("a.star").Lines.RecordHit(2)
	report.AddFile("b.star").Lines.Register(4)
	var buf bytes.Buffer
	if err := (&HTMLReporter{}).Report(&buf, report); err != nil {
		t.Fatal(err)
	}
	page := buf.String()
	if strings.Count(page, "<summary>") != 2 || strings.Contains(page, "onclick") {
		t.Error("each file should have a native keyboard disclosure")
	}
	open := strings.Index(page, "<details open>")
	if strings.Count(page, "<details open>") != 1 || open > strings.Index(page, "b.star") || open < strings.Index(page, "a.star") {
		t.Error("open the first file with misses")
	}
	if !strings.Contains(page, "0×") || !strings.Contains(page, "Missed") {
		t.Error("identify missed lines in text")
	}
}

func TestHTMLSource(t *testing.T) {
	report := NewReport()
	fc := report.AddFile("hello.star")
	fc.Source = "# <script>\r\n\r\nif ok:\r\n    print(\"</code>\")\r\n"
	fc.Lines.RecordHit(3)
	fc.Lines.Register(4)
	var buf bytes.Buffer
	if err := (&HTMLReporter{}).Report(&buf, report); err != nil {
		t.Fatal(err)
	}
	page := buf.String()
	for _, want := range []string{`class="keyword">if`, `class="comment"># &lt;script&gt;`, "    print(", "&lt;/code&gt;", "0×", "1×"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(page, "<script>") || strings.Contains(page, "\r") ||
		strings.Count(page, `class="num"`) != 4 || strings.Count(page, "0×</span>") != 1 {
		t.Error("expected four escaped source lines and exactly one miss")
	}
	fc.Lines.Register(999999999)
	lines, hasSource := htmlLines(fc)
	if hasSource || len(lines) != 3 || lines[2].Number != 999999999 {
		t.Error("incomplete source must fall back to the sparse counts")
	}
}

func TestHTMLEmpty(t *testing.T) {
	var buf bytes.Buffer
	if err := (&HTMLReporter{}).Report(&buf, NewReport()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "100.0%") || !strings.Contains(buf.String(), "No lines measured") {
		t.Fatal("empty report should not claim full coverage")
	}
}

// Two collectors that are merged must report what one collector would.
func TestCollectorMergeMatchesOneCollector(t *testing.T) {
	record := func(first, second *DefaultCollector) {
		for _, c := range []*DefaultCollector{first, second} {
			c.RecordSource("same.star", []byte("a\nb\n"))
			c.RegisterLine("same.star", 1)
			c.RegisterLine("same.star", 2)
			c.BeforeExec("same.star", 1)
			c.EnterFunction("same.star", "f", 1)
		}
		first.RecordSource("changed.star", []byte("old"))
		second.RecordSource("changed.star", []byte("new"))
		second.BeforeExec("second.star", 3)
	}
	one := NewCollector()
	record(one, one)
	a, b, merged := NewCollector(), NewCollector(), NewCollector()
	record(a, b)
	merged.Merge(a)
	merged.Merge(b)
	merged.Merge(nil)
	for _, c := range []*DefaultCollector{one, merged} {
		c.RecordSource("later.star", []byte("x"))
		c.RecordSource("same.star", []byte("other text"))
	}
	merged.Merge(merged)
	if got, want := merged.Report(), one.Report(); !reflect.DeepEqual(got.Files, want.Files) || got.TotalLines != want.TotalLines || got.CoveredLines != want.CoveredLines {
		t.Errorf("merged = %+v, want %+v", got, want)
	}
}

func TestMergePreservesSourceWhenOnlyOneSideRecordedIt(t *testing.T) {
	t.Run("collector merge hits then source", func(t *testing.T) {
		one := NewCollector()
		one.BeforeExec("shared.star", 1)
		one.RecordSource("shared.star", []byte("x = 1\ny = 2\n"))
		one.BeforeExec("shared.star", 2)

		a, b, merged := NewCollector(), NewCollector(), NewCollector()
		a.BeforeExec("shared.star", 1)
		b.RecordSource("shared.star", []byte("x = 1\ny = 2\n"))
		b.BeforeExec("shared.star", 2)
		merged.Merge(a)
		merged.Merge(b)

		got, want := merged.Report(), one.Report()
		if !reflect.DeepEqual(got.Files, want.Files) {
			t.Fatalf("merged files = %+v, want %+v", got.Files["shared.star"], want.Files["shared.star"])
		}
		if got.Files["shared.star"].Source != "x = 1\ny = 2\n" {
			t.Fatalf("source = %q, want preserved source", got.Files["shared.star"].Source)
		}
	})

	t.Run("collector merge source then hits", func(t *testing.T) {
		a, b := NewCollector(), NewCollector()
		a.RecordSource("shared.star", []byte("x = 1\n"))
		a.BeforeExec("shared.star", 1)
		b.BeforeExec("shared.star", 2)
		a.Merge(b)

		got := a.Report().Files["shared.star"]
		if got.Source != "x = 1\n" {
			t.Fatalf("source = %q, want preserved source", got.Source)
		}
	})

	t.Run("empty recorded source conflicts with nonempty source", func(t *testing.T) {
		a, b := NewCollector(), NewCollector()
		a.RecordSource("empty.star", []byte(""))
		b.RecordSource("empty.star", []byte("x = 1\n"))
		a.Merge(b)

		got := a.Report().Files["empty.star"]
		if got.Source != "" || !got.sourceConflict {
			t.Fatalf("expected conflict between empty recorded source and nonempty source, got %+v", got)
		}
	})
}

func TestCoverageMutationHardening(t *testing.T) {
	// AddHits ignores line <= 0 and count <= 0.
	c := NewCollector()
	c.AddHits("hits.star", []int{5, 0, -2, 3})
	fc := c.Report().GetFile("hits.star")
	if len(fc.Lines.Hits) != 1 || fc.Lines.Hits[3] != 3 {
		t.Fatalf("AddHits recorded unexpected entries: %+v", fc.Lines.Hits)
	}

	// JSONReporter missing_lines contains only uncovered lines.
	r := NewReport()
	f := r.AddFile("app.star")
	f.Lines.RecordHit(1)
	f.Lines.Register(2)
	f.Lines.Register(3)
	jr := NewJSONReport(r)
	if !reflect.DeepEqual(jr.Files[0].Lines, []int{2, 3}) {
		t.Fatalf("missing_lines = %v, want [2 3]", jr.Files[0].Lines)
	}

	// DecodeJSON rejects invalid entries.
	for _, bad := range []string{
		`{not-json`,
		`{"schema_version":2,"files":[{"path":"","lines":{"1":1}}]}`,
		`{"schema_version":2,"files":[{"path":"a.star"}]}`,
		`{"schema_version":2,"files":[{"path":"a.star","lines":{"1":1}},{"path":"a.star","lines":{"2":1}}]}`,
		`{"schema_version":2,"files":[{"path":"a.star","lines":{"0":1}}]}`,
		`{"schema_version":2,"files":[{"path":"a.star","lines":{"abc":1}}]}`,
		`{"schema_version":2,"files":[{"path":"a.star","lines":{"1":-1}}]}`,
	} {
		if _, err := DecodeJSON([]byte(bad)); err == nil {
			t.Errorf("DecodeJSON accepted invalid input: %s", bad)
		}
	}

	// CoberturaReporter handles a 0-line file without emitting NaN.
	emptyFileReport := NewReport()
	emptyFileReport.AddFile("empty.star")
	var xmlBuf bytes.Buffer
	if err := (&CoberturaReporter{}).Report(&xmlBuf, emptyFileReport); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(xmlBuf.String(), "NaN") {
		t.Fatalf("Cobertura output contains NaN:\n%s", xmlBuf.String())
	}

	// HTMLReporter opens only the first file when multiple files have misses,
	// and renders accurate 1-based line numbers.
	htmlReport := NewReport()
	f1 := htmlReport.AddFile("a.star")
	f1.Source = "x = 1\ny = 2\n"
	f1.Lines.RecordHit(1)
	f1.Lines.Register(2)
	f2 := htmlReport.AddFile("b.star")
	f2.Lines.Register(1)
	var htmlBuf bytes.Buffer
	if err := (&HTMLReporter{}).Report(&htmlBuf, htmlReport); err != nil {
		t.Fatal(err)
	}
	page := htmlBuf.String()
	if strings.Count(page, "<details open>") != 1 {
		t.Errorf("expected exactly 1 open details element, got %d", strings.Count(page, "<details open>"))
	}
	if !strings.Contains(page, `<span class="sr">Line </span>1</span>`) || !strings.Contains(page, `<span class="sr">Line </span>2</span>`) {
		t.Errorf("expected 1-based line numbers in HTML output")
	}

	// LCOVReporter counts hit vs unhit functions accurately in FNH.
	lcovReport := NewReport()
	lf := lcovReport.AddFile("fn.star")
	lf.Lines.RecordHit(1)
	lf.Functions["hit_fn"] = &FunctionCoverage{Name: "hit_fn", StartLine: 1, Hits: 2}
	lf.Functions["unhit_fn"] = &FunctionCoverage{Name: "unhit_fn", StartLine: 5, Hits: 0}
	var lcovBuf bytes.Buffer
	if err := (&LCOVReporter{}).Report(&lcovBuf, lcovReport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lcovBuf.String(), "FNF:2\nFNH:1\n") {
		t.Fatalf("unexpected LCOV function summary:\n%s", lcovBuf.String())
	}
}

func TestRegisterLineCountsMissingLines(t *testing.T) {
	c := NewCollector()
	for _, l := range []int{2, 5, 6, 7, 8} {
		c.RegisterLine("a.star", l)
	}
	c.RegisterLine("a.star", 2) // idempotent
	c.BeforeExec("a.star", 2)
	c.RegisterLine("a.star", 2) // must not reset hits
	c.BeforeExec("a.star", 5)

	rep := c.Report()
	if rep.TotalLines != 5 || rep.CoveredLines != 2 {
		t.Fatalf("total=%d covered=%d, want 5/2", rep.TotalLines, rep.CoveredLines)
	}
	if rep.Percentage() >= 100 {
		t.Fatalf("percentage = %v, want < 100", rep.Percentage())
	}

	var buf bytes.Buffer
	reporter := &TextReporter{Verbose: true, ShowMissing: true}
	if err := reporter.Report(&buf, rep); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "6-8") {
		t.Errorf("missing lines not reported: %s", buf.String())
	}
}

func TestReportersDeterministic(t *testing.T) {
	c := NewCollector()
	for _, d := range []string{"z", "a", "m", "b"} {
		c.EnterFunction(d+"/f.star", "fn", 1)
		c.EnterFunction(d+"/f.star", "b", 2)
		c.EnterFunction(d+"/f.star", "a", 3)
		c.BeforeExec(d+"/f.star", 1)
	}

	rep := c.Report()
	var first [2]string
	for i := range 20 {
		var lcov, cob bytes.Buffer
		if err := (&LCOVReporter{}).Report(&lcov, rep); err != nil {
			t.Fatal(err)
		}
		if err := (&CoberturaReporter{}).Report(&cob, rep); err != nil {
			t.Fatal(err)
		}

		// Cobertura embeds a timestamp; strip it.
		s := cob.String()
		if j := strings.Index(s, "timestamp="); j >= 0 {
			k := strings.Index(s[j+11:], `"`)
			s = s[:j] + s[j+11+k+1:]
		}

		if i == 0 {
			first = [2]string{lcov.String(), s}
			continue
		}
		if lcov.String() != first[0] || s != first[1] {
			t.Fatal("reporter output is not deterministic")
		}
	}
}
