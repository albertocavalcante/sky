package sarifexport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sarif "github.com/albertocavalcante/sarif-go"
)

type summary struct {
	results  []string
	messages []string
	fixes    []string
	notes    []string
	success  bool
}

func export(t *testing.T, r *Report) summary {
	t.Helper()
	var out bytes.Buffer
	if err := r.Write(&out, sarif.Tool{Name: "test"}); err != nil {
		t.Fatal(err)
	}
	type region struct {
		StartLine   int `json:"startLine"`
		StartColumn int `json:"startColumn"`
		EndLine     int `json:"endLine"`
		EndColumn   int `json:"endColumn"`
	}
	var log struct {
		Runs []struct {
			Results []struct {
				RuleID  string `json:"ruleId"`
				Message struct {
					Text string `json:"text"`
				} `json:"message"`
				Locations []struct {
					PhysicalLocation struct {
						ArtifactLocation struct {
							URI string `json:"uri"`
						} `json:"artifactLocation"`
						Region region `json:"region"`
					} `json:"physicalLocation"`
				} `json:"locations"`
				Fixes []struct {
					ArtifactChanges []struct {
						Replacements []struct {
							DeletedRegion region `json:"deletedRegion"`
						} `json:"replacements"`
					} `json:"artifactChanges"`
				} `json:"fixes"`
			} `json:"results"`
			Invocations []struct {
				ExecutionSuccessful        bool `json:"executionSuccessful"`
				ToolExecutionNotifications []struct {
					Message struct {
						Text string `json:"text"`
					} `json:"message"`
				} `json:"toolExecutionNotifications"`
			} `json:"invocations"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(out.Bytes(), &log); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	run := log.Runs[0]
	s := summary{success: run.Invocations[0].ExecutionSuccessful}
	format := func(rg region) string {
		return fmt.Sprintf("%d:%d-%d:%d", rg.StartLine, rg.StartColumn, rg.EndLine, rg.EndColumn)
	}
	for _, res := range run.Results {
		s.messages = append(s.messages, res.Message.Text)
		loc := res.Locations[0].PhysicalLocation
		s.results = append(s.results, fmt.Sprintf("%s %s %s", loc.ArtifactLocation.URI, format(loc.Region), res.RuleID))
		for _, fix := range res.Fixes {
			s.fixes = append(s.fixes, format(fix.ArtifactChanges[0].Replacements[0].DeletedRegion))
		}
	}
	for _, n := range run.Invocations[0].ToolExecutionNotifications {
		s.notes = append(s.notes, n.Message.Text)
	}
	return s
}

func TestRegionMapping(t *testing.T) {
	tests := []struct {
		name    string
		model   LineModel
		source  string
		pos     [4]int // line, column, end line, end column in tool coordinates
		want    string // "line:col-endLine:endCol" in SARIF coordinates, or "" for a notification
		wantErr string
	}{
		{"ascii", LFLines, "ab cd\n", [4]int{1, 4, 1, 6}, "1:4-1:6", ""},
		{"astral rune is two UTF-16 units", LFLines, "é😀x\n", [4]int{1, 3, 1, 4}, "1:4-1:5", ""},
		{"tab is one column", UniversalLines, "\tx\n", [4]int{1, 2, 0, 0}, "1:2-0:0", ""},
		{"CRLF line endings", LFLines, "a\r\nbc\r\n", [4]int{2, 2, 2, 3}, "2:2-2:3", ""},
		{"lone CR, buildtools model", LFLines, "ab\rcd\nx\n", [4]int{1, 5, 2, 1}, "2:2-3:1", ""},
		{"lone CR, starlark model", UniversalLines, "ab\rcd\nx\n", [4]int{2, 2, 0, 0}, "2:2-0:0", ""},
		{"end of line position", LFLines, "ab\n", [4]int{1, 3, 0, 0}, "1:3-0:0", ""},
		{"column outside line is line-only", LFLines, "ab\ncd\n", [4]int{2, 9, 0, 0}, "2:0-0:0", ""},
		{"zero column is line-only", LFLines, "ab\ncd\n", [4]int{2, 0, 0, 0}, "2:0-0:0", ""},
		{"line-only keeps SARIF line numbering", LFLines, "a\rb\ncd\n", [4]int{2, 9, 0, 0}, "3:0-0:0", ""},
		{"empty range drops the end", LFLines, "abc\n", [4]int{1, 2, 1, 2}, "1:2-0:0", ""},
		{"end outside the file drops the end", LFLines, "abc\n", [4]int{1, 2, 9, 1}, "1:2-0:0", ""},
		{"non-UTF-8 source is line-only", LFLines, "# caf\xe9\rz\nx = 1\n", [4]int{2, 1, 2, 2}, "3:0-0:0", ""},
		{"line outside the file", LFLines, "a\n", [4]int{5, 1, 0, 0}, "", "a.star:5: warning r not exported as a SARIF result (line 5 is outside the file)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			r, err := New(dir, tt.model)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "a.star")
			r.AddSource(file, []byte(tt.source))
			r.Add(Finding{File: file, RuleID: "r", Message: "m", Level: "warning", Line: tt.pos[0], Column: tt.pos[1], EndLine: tt.pos[2], EndColumn: tt.pos[3]})
			got := export(t, r)
			if tt.want == "" {
				if len(got.results) != 0 || len(got.notes) != 1 || !strings.Contains(got.notes[0], tt.wantErr) || got.success {
					t.Fatalf("got %+v, want notification %q", got, tt.wantErr)
				}
				return
			}
			if want := []string{"a.star " + tt.want + " r"}; !slices.Equal(got.results, want) || len(got.notes) != 0 || !got.success {
				t.Fatalf("got %+v, want %q", got, want)
			}
		})
	}
}

func TestMissingSnapshotKeepsToolLine(t *testing.T) {
	dir := t.TempDir()
	r, err := New(dir, LFLines)
	if err != nil {
		t.Fatal(err)
	}
	r.Add(Finding{File: filepath.Join(dir, "a.star"), RuleID: "r", Message: "m", Level: "note", Line: 7, Column: 3, Fix: &Replacement{Start: 0, End: 1}})
	got := export(t, r)
	if !slices.Equal(got.results, []string{"a.star 7:0-0:0 r"}) || len(got.notes) != 1 || !strings.Contains(got.notes[0], "source snapshot unavailable") {
		t.Fatalf("got %+v", got)
	}
}

func TestFixDegradation(t *testing.T) {
	tests := []struct {
		name, source string
		fix          Replacement
		want         string // fix region, or "" when the fix is omitted
		wantNote     string
	}{
		{"insertion", "ab\n", Replacement{Start: 1, End: 1, Text: "x"}, "1:2-1:2", ""},
		{"multi-line", "ab\r\ncd\n", Replacement{Start: 1, End: 5, Text: ""}, "1:2-2:2", ""},
		{"offset inside a rune", "é\n", Replacement{Start: 1, End: 2, Text: ""}, "", "invalid source byte offset 1"},
		{"replacement not UTF-8", "ab\n", Replacement{Start: 0, End: 1, Text: "\xff"}, "", "replacement text is not valid UTF-8"},
		{"source not UTF-8", "\xff\n", Replacement{Start: 0, End: 1, Text: ""}, "", "source is not valid UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			r, err := New(dir, LFLines)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "a.star")
			r.AddSource(file, []byte(tt.source))
			fix := tt.fix
			r.Add(Finding{File: file, RuleID: "r", Message: "m", Level: "warning", Line: 1, Column: 1, Fix: &fix})
			got := export(t, r)
			if len(got.results) != 1 {
				t.Fatalf("finding lost: %+v", got)
			}
			if tt.want != "" {
				if !slices.Equal(got.fixes, []string{tt.want}) || len(got.notes) != 0 {
					t.Fatalf("got %+v, want fix %s", got, tt.want)
				}
				return
			}
			if len(got.fixes) != 0 || len(got.notes) != 1 || !strings.Contains(got.notes[0], "a.star:1: suggested fix for r omitted from SARIF: "+tt.wantNote) {
				t.Fatalf("got %+v, want omitted fix %q", got, tt.wantNote)
			}
		})
	}
}

func TestUnrepresentable(t *testing.T) {
	tests := []struct {
		rel, want string
	}{
		{"a/b.star", ""},
		{"space #%.star", ""},
		{"col/a:b.star", `contains ":"`},
		{"a\x00b", "NUL"},
		{"caf\xe9.star", "not valid UTF-8"},
		{"a//b.star", "not a clean"},
		{"../a.star", "not a clean"},
		{".", "not a clean"},
	}
	if filepath.Separator != '\\' {
		tests = append(tests, struct{ rel, want string }{`a\b.star`, `rewrite to "/"`})
	}
	for _, tt := range tests {
		got := Unrepresentable(tt.rel)
		if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
			t.Errorf("Unrepresentable(%q) = %q, want %q", tt.rel, got, tt.want)
		}
	}
}

func TestSymlinkedRootAndFile(t *testing.T) {
	dir := t.TempDir()
	real, outside := filepath.Join(dir, "real"), filepath.Join(dir, "outside")
	for _, d := range []string{real, outside} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{filepath.Join(dir, "link"): real, filepath.Join(real, "vendor"): outside}
	for link, target := range links {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
	}
	r, err := New(filepath.Join(dir, "link"), LFLines)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{filepath.Join(real, "a.star"), filepath.Join(dir, "link", "vendor", "b.star"), filepath.Join(outside, "c.star")} {
		r.Add(Finding{File: file, RuleID: "r", Message: "m", Level: "warning", Line: 1})
	}
	got := export(t, r)
	// The symlinked root matches the physical path, a file under a symlinked
	// directory keeps its checkout name, and a file reached only outside the
	// root is not given a made-up path.
	if !slices.Equal(got.results, []string{"a.star 1:0-0:0 r", "vendor/b.star 1:0-0:0 r"}) || len(got.notes) != 1 || !strings.Contains(got.notes[0], "c.star:1: warning r not exported as a SARIF result (file is outside --sarif-root") {
		t.Fatalf("got %+v", got)
	}
}

func TestWriteDemotesFindingsTheLibraryRejects(t *testing.T) {
	dir := t.TempDir()
	r, err := New(dir, LFLines)
	if err != nil {
		t.Fatal(err)
	}
	r.Add(Finding{File: filepath.Join(dir, "a.star"), RuleID: "r", Message: "kept", Level: "warning", Line: 1})
	r.Add(Finding{File: filepath.Join(dir, "b.star"), RuleID: "r", Message: "odd", Level: "fatal", Line: 2})
	got := export(t, r)
	if !slices.Equal(got.results, []string{"a.star 1:0-0:0 r"}) || len(got.notes) != 1 || !strings.Contains(got.notes[0], "b.star:2: fatal r not exported as a SARIF result (sarif-go rejected it") {
		t.Fatalf("got %+v", got)
	}
	if err := r.Write(brokenWriter{}, sarif.Tool{Name: "test"}); err == nil {
		t.Fatal("discarded writer error")
	}
}

func TestFailuresAreNotifications(t *testing.T) {
	r, err := New(t.TempDir(), UniversalLines)
	if err != nil {
		t.Fatal(err)
	}
	r.Fail("x.star: reading file: permission denied")
	got := export(t, r)
	if got.success || !slices.Equal(got.notes, []string{"x.star: reading file: permission denied"}) || len(got.results) != 0 {
		t.Fatalf("got %+v", got)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("output unavailable") }

// TestSarifLineMatchesScan checks the indexed line lookup against a direct
// scan for every offset of every short mix of "\r", "\n" and text.
func TestSarifLineMatchesScan(t *testing.T) {
	scan := func(content []byte, offset int) int {
		line := 1
		for i := 0; i < offset && i < len(content); i++ {
			if content[i] == '\r' || (content[i] == '\n' && (i == 0 || content[i-1] != '\r')) {
				line++
			}
		}
		return line
	}
	alphabet := []byte("\r\na")
	for size := 0; size <= 6; size++ {
		total := 1
		for range size {
			total *= len(alphabet)
		}
		for n := range total {
			content := make([]byte, size)
			for i, v := 0, n; i < size; i, v = i+1, v/len(alphabet) {
				content[i] = alphabet[v%len(alphabet)]
			}
			fl := &file{content: content}
			for offset := 0; offset <= size; offset++ {
				if got, want := fl.sarifLine(offset), scan(content, offset); got != want {
					t.Fatalf("sarifLine(%q, %d) = %d, want %d", content, offset, got, want)
				}
			}
		}
	}
}

func TestRelativeRejectsEmptyPath(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	report, err := New(filepath.Dir(cwd), LFLines)
	if err != nil {
		t.Fatal(err)
	}
	if rel, reason := report.relative(""); rel != "" || reason == "" {
		t.Errorf("empty path resolved to %q, reason %q", rel, reason)
	}
}

func TestReportMessageRoundTrip(t *testing.T) {
	dir := t.TempDir()
	r, err := New(dir, UniversalLines)
	if err != nil {
		t.Fatal(err)
	}
	const message = "<name> & \"quoted\"\nUnicode: é"
	r.Add(Finding{File: filepath.Join(dir, "a.star"), RuleID: "r", Message: message, Level: "warning", Line: 1})
	r.Fail(message)
	got := export(t, r)
	if !slices.Equal(got.messages, []string{message}) || !slices.Equal(got.notes, []string{message}) || got.success {
		t.Fatalf("semantic content did not round trip: %+v", got)
	}
}

func TestCompleteFindingsRejectsOmissionBeforeWriting(t *testing.T) {
	root := t.TempDir()
	r, err := New(root, UniversalLines)
	if err != nil {
		t.Fatal(err)
	}
	r.RequireCompleteFindings()
	r.Add(Finding{File: filepath.Join(root, "..", "outside.star"), RuleID: "r", Message: "outside", Level: "warning", Line: 1})
	var out bytes.Buffer
	if err := r.Write(&out, sarif.Tool{Name: "test"}); err == nil || out.Len() != 0 {
		t.Fatalf("error %v, output %q; want error before output", err, out.String())
	}
}
