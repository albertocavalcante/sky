package tester

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/google/go-cmp/cmp"
)

// runnerCommand models Actions runner parsing: v2 trims leading whitespace;
// legacy commands may begin anywhere in the line.
func runnerCommand(line string) bool {
	line = strings.TrimLeftFunc(line, unicode.IsSpace)
	return strings.HasPrefix(line, "::") || strings.Contains(line, "##[")
}

func TestJUnitXPassAndSkipped(t *testing.T) {
	rr := &RunResult{
		Files: []FileResult{
			{
				File: "f.star",
				Tests: []TestResult{
					{
						Name:   "test_xpass",
						XFail:  true,
						XPass:  true,
						Passed: false,
					},
					{
						Name:       "test_skip",
						Skipped:    true,
						Passed:     true,
						SkipReason: "later",
					},
					{
						Name:  "test_fail",
						Error: errors.New("boom"),
					},
					{
						Name:   "test_ok",
						Passed: true,
					},
				},
			},
		},
	}

	var buf bytes.Buffer
	if err := (&JUnitReporter{}).ReportSummary(&buf, rr); err != nil {
		t.Fatal(err)
	}
	out := buf.String()

	if n := strings.Count(out, "<failure"); n != 2 {
		t.Errorf("failures = %d, want 2\n%s", n, out)
	}
	if !strings.Contains(out, "<skipped") {
		t.Errorf("missing <skipped/>\n%s", out)
	}
	if !strings.Contains(out, `failures="2"`) {
		t.Errorf("suite failure count wrong\n%s", out)
	}
}

func TestJUnitDurationsUseDecimal(t *testing.T) {
	d := 20750 * time.Nanosecond
	result := &RunResult{
		Duration: d,
		Files: []FileResult{
			{
				File:     "f.star",
				Duration: d,
				Tests: []TestResult{
					{
						Name:     "test_a",
						Passed:   true,
						Duration: d,
					},
				},
			},
		},
	}

	var out bytes.Buffer
	if err := (&JUnitReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), `time="0.00002075"`) != 3 {
		t.Fatalf("output=%s", out.String())
	}
}

func TestMarkdownReporterFenceSurvivesBackticks(t *testing.T) {
	result := &RunResult{
		Files: []FileResult{
			{
				File: "a_test.star",
				Tests: []TestResult{
					{
						Name:  "test_x",
						Error: &testError{msg: "got ```\n# injected\n``` end"},
					},
				},
			},
		},
	}

	var buf strings.Builder
	reporter := &MarkdownReporter{}
	if err := reporter.ReportSummary(&buf, result); err != nil {
		t.Fatal(err)
	}

	out := buf.String()
	if strings.Count(out, "\n````\n") != 2 {
		t.Errorf("want 4-backtick fences around a message with a 3-backtick run:\n%s", out)
	}
}

func TestTextReporterShowsFilePath(t *testing.T) {
	var buf strings.Builder
	err := (&TextReporter{}).Report(&buf, &FileResult{
		File:  "pkg/math_test.star",
		Tests: []TestResult{{Name: "test_add", Passed: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	out := buf.String()
	if !strings.Contains(out, "FILE  pkg/math_test.star\n") || !strings.Contains(out, "PASS  test_add") {
		t.Errorf("output = %q", out)
	}
}

func TestMarkdownReporterEscapesNamesAndReasons(t *testing.T) {
	name := "test_<b>|`x`\nnext"
	result := &RunResult{
		Files: []FileResult{
			{
				File: "a_test.star",
				Tests: []TestResult{
					{
						Name:  name,
						Error: &testError{msg: "boom"},
					},
					{
						Name:       name,
						Passed:     true,
						Skipped:    true,
						SkipReason: "<script>\nwhy",
					},
				},
			},
		},
	}

	var buf strings.Builder
	if err := (&MarkdownReporter{}).ReportSummary(&buf, result); err != nil {
		t.Fatal(err)
	}
	out := buf.String()

	if strings.Contains(out, "<script>") {
		t.Errorf("raw HTML leaked:\n%s", out)
	}
	wantSummary := "<summary><code>a_test.star::test_&lt;b&gt;|`x` next</code></summary>"
	if !strings.Contains(out, wantSummary) {
		t.Errorf("summary line not escaped on one line:\n%s", out)
	}
	wantSkip := "- ``a_test.star::test_<b>|`x` next`` - &lt;script&gt; why"
	if !strings.Contains(out, wantSkip) {
		t.Errorf("skipped line not quoted safely:\n%s", out)
	}
}

func TestTextReporterShowsRelativePath(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	src := []byte(`def test_t():
    pass
`)
	result, err := New(DefaultOptions()).RunFile(filepath.Join(cwd, "pkg", "a_test.star"), src)
	if err != nil {
		t.Fatal(err)
	}

	var buf strings.Builder
	_ = (&TextReporter{}).Report(&buf, result)
	if !strings.Contains(buf.String(), "FILE  pkg/a_test.star\n") {
		t.Errorf("got %q", buf.String())
	}
}

func TestReportersIncludeOutcomeCounts(t *testing.T) {
	result := &RunResult{
		Files: []FileResult{
			{
				File:          "x.star",
				SetupError:    fmt.Errorf("setup"),
				TeardownError: fmt.Errorf("teardown"),
				Tests: []TestResult{
					{
						Name:       "skip",
						Skipped:    true,
						SkipReason: "why",
					},
					{
						Name:        "xfail",
						XFail:       true,
						Passed:      true,
						XFailReason: "known",
					},
					{
						Name:  "xpass",
						XPass: true,
					},
				},
			},
		},
	}

	var out strings.Builder
	if err := (&JSONReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}

	type jsonTest struct {
		Skipped bool
		XFail   bool
		XPass   bool
	}
	type jsonFile struct {
		SetupError    string `json:"setup_error"`
		TeardownError string `json:"teardown_error"`
		Tests         []jsonTest
	}
	var raw struct {
		Results []jsonFile
	}
	if err := json.Unmarshal([]byte(out.String()), &raw); err != nil {
		t.Fatal(err)
	}

	wantJSON := []jsonFile{
		{
			SetupError:    "setup",
			TeardownError: "teardown",
			Tests: []jsonTest{
				{Skipped: true},
				{XFail: true},
				{XPass: true},
			},
		},
	}
	if diff := cmp.Diff(wantJSON, raw.Results); diff != "" {
		t.Errorf("JSON mismatch (-want +got):\n%s\nraw:\n%s", diff, out.String())
	}

	out.Reset()
	if err := (&JUnitReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}

	type xmlSuite struct {
		Tests   int `xml:"tests,attr"`
		Skipped int `xml:"skipped,attr"`
	}
	type xmlSuites struct {
		Tests    int      `xml:"tests,attr"`
		Failures int      `xml:"failures,attr"`
		Skipped  int      `xml:"skipped,attr"`
		Suite    xmlSuite `xml:"testsuite"`
	}
	var suites xmlSuites
	if err := xml.Unmarshal([]byte(out.String()), &suites); err != nil {
		t.Fatal(err)
	}

	wantXML := xmlSuites{
		Tests:    5,
		Failures: 1,
		Skipped:  1,
		Suite:    xmlSuite{Tests: 5, Skipped: 1},
	}
	if diff := cmp.Diff(wantXML, suites); diff != "" {
		t.Errorf("XML mismatch (-want +got):\n%s\nraw:\n%s", diff, out.String())
	}
}

func TestReportersPreserveCapturedOutput(t *testing.T) {
	result := &RunResult{
		Files: []FileResult{
			{
				File:   "a.star",
				Output: "module\n",
				Tests: []TestResult{
					{
						Name:   "test_a",
						Passed: true,
						Output: "hello\n",
					},
				},
			},
		},
	}

	var out strings.Builder
	if err := (&JSONReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}

	type jsonTest struct {
		Output string
	}
	type jsonFile struct {
		Output string
		Tests  []jsonTest
	}
	var data struct {
		Results []jsonFile
	}
	if err := json.Unmarshal([]byte(out.String()), &data); err != nil {
		t.Fatal(err)
	}
	wantJSON := []jsonFile{
		{
			Output: "module\n",
			Tests:  []jsonTest{{Output: "hello\n"}},
		},
	}
	if diff := cmp.Diff(wantJSON, data.Results); diff != "" {
		t.Errorf("JSON mismatch (-want +got):\n%s", diff)
	}

	out.Reset()
	if err := (&JUnitReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}

	type xmlCase struct {
		Output string `xml:"system-out"`
	}
	type xmlSuite struct {
		Output string    `xml:"system-out"`
		Cases  []xmlCase `xml:"testcase"`
	}
	var suites struct {
		Suite xmlSuite `xml:"testsuite"`
	}
	if err := xml.Unmarshal([]byte(out.String()), &suites); err != nil {
		t.Fatal(err)
	}
	wantXML := xmlSuite{
		Output: "module\n",
		Cases:  []xmlCase{{Output: "hello\n"}},
	}
	if diff := cmp.Diff(wantXML, suites.Suite); diff != "" {
		t.Errorf("XML mismatch (-want +got):\n%s", diff)
	}
}

func TestVerboseTextShowsCapturedModuleOutput(t *testing.T) {
	result := &FileResult{
		File:   "a.star",
		Output: "module\n::warning::untrusted\n",
		Tests:  []TestResult{{Name: "test_a", Passed: true}},
	}

	var out strings.Builder
	if err := (&TextReporter{Verbose: true}).Report(&out, result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "    | module\n    | ::warning::untrusted\n") {
		t.Fatalf("output = %q", out.String())
	}

	out.Reset()
	if err := (&TextReporter{}).Report(&out, result); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "module") {
		t.Fatalf("nonverbose output = %q", out.String())
	}
}

func TestJUnitCountsSetupAndTeardown(t *testing.T) {
	result := &RunResult{
		Files: []FileResult{
			{
				File:          "a.star",
				SetupError:    fmt.Errorf("setup"),
				TeardownError: fmt.Errorf("teardown"),
				Tests: []TestResult{
					{
						Name:   "xfail",
						XFail:  true,
						Passed: true,
					},
					{
						Name:  "xpass",
						XFail: true,
						XPass: true,
					},
					{
						Name:    "skip",
						Skipped: true,
						Passed:  true,
					},
				},
			},
		},
	}

	var out strings.Builder
	if err := (&JUnitReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}

	var suites struct {
		Tests    int `xml:"tests,attr"`
		Failures int `xml:"failures,attr"`
		Errors   int `xml:"errors,attr"`
		Skipped  int `xml:"skipped,attr"`
		Suite    struct {
			Tests int `xml:"tests,attr"`
			Cases []struct {
				Name    string    `xml:"name,attr"`
				Failure *struct{} `xml:"failure"`
			} `xml:"testcase"`
		} `xml:"testsuite"`
	}
	if err := xml.Unmarshal([]byte(out.String()), &suites); err != nil {
		t.Fatal(err)
	}

	type summary struct {
		Tests      int
		SuiteTests int
		Failures   int
		Errors     int
		Skipped    int
		CaseCount  int
		XFailFail  bool
		XPassFail  bool
	}
	got := summary{
		Tests:      suites.Tests,
		SuiteTests: suites.Suite.Tests,
		Failures:   suites.Failures,
		Errors:     suites.Errors,
		Skipped:    suites.Skipped,
		CaseCount:  len(suites.Suite.Cases),
		XFailFail:  len(suites.Suite.Cases) > 0 && suites.Suite.Cases[0].Failure != nil,
		XPassFail:  len(suites.Suite.Cases) > 1 && suites.Suite.Cases[1].Failure != nil,
	}
	want := summary{
		Tests:      5,
		SuiteTests: 5,
		Failures:   1,
		Errors:     2,
		Skipped:    1,
		CaseCount:  5,
		XFailFail:  false,
		XPassFail:  true,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("XML summary mismatch (-want +got):\n%s\nraw:\n%s", diff, out.String())
	}
}

func TestHumanOutputNeutralizesWorkflowCommands(t *testing.T) {
	result := &FileResult{
		File:   "path\n::warning::bad##[add-mask]secret",
		Output: "::warning::bad\n   ::error::bad\npre ##[add-mask]secret\r::notice::bad\n",
		Tests: []TestResult{
			{
				Name:   "case\n::error::bad##[add-mask]secret",
				Passed: true,
				Output: "::notice::bad\n##[add-mask]secret\n",
			},
			{
				Name:       "skip##[add-mask]secret",
				Skipped:    true,
				SkipReason: "\n::warning::bad##[add-mask]secret",
			},
		},
	}

	var output strings.Builder
	if err := (&TextReporter{Verbose: true}).Report(&output, result); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(output.String(), "\n") {
		if runnerCommand(line) {
			t.Errorf("unsafe text line %q", line)
		}
	}

	output.Reset()
	if err := (&GitHubReporter{}).Report(&output, result); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(output.String(), "\n") {
		// The reporter's own v2 commands remain intentional. Legacy syntax must
		// not survive in the separately emitted human status lines.
		if strings.HasPrefix(line, "PASS") || strings.HasPrefix(line, "SKIP") {
			if runnerCommand(line) {
				t.Errorf("unsafe status line %q", line)
			}
		}
	}

	ghOut := output.String()
	hasCommands := strings.Contains(ghOut, "::group::") &&
		strings.Contains(ghOut, "::notice ") &&
		strings.Contains(ghOut, "::endgroup::")
	if !hasCommands {
		t.Fatalf("missing intended commands: %s", ghOut)
	}
}

func TestMachineReadableOutputPreservesWorkflowText(t *testing.T) {
	raw := "::warning::text\n##[add-mask]secret\n"
	result := &RunResult{
		Files: []FileResult{
			{
				File:   "test.star",
				Output: raw,
				Tests: []TestResult{
					{
						Name:   "test",
						Passed: true,
						Output: raw,
					},
				},
			},
		},
	}

	var out strings.Builder
	if err := (&JSONReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}
	var jsonResult struct {
		Results []struct {
			Output string
			Tests  []struct{ Output string }
		}
	}
	if err := json.Unmarshal([]byte(out.String()), &jsonResult); err != nil {
		t.Fatal(err)
	}
	if jsonResult.Results[0].Output != raw || jsonResult.Results[0].Tests[0].Output != raw {
		t.Fatal("JSON changed captured output")
	}

	out.Reset()
	if err := (&JUnitReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}
	var xmlResult struct {
		Suite struct {
			Output string `xml:"system-out"`
			Cases  []struct {
				Output string `xml:"system-out"`
			} `xml:"testcase"`
		} `xml:"testsuite"`
	}
	if err := xml.Unmarshal([]byte(out.String()), &xmlResult); err != nil {
		t.Fatal(err)
	}
	if xmlResult.Suite.Output != raw || xmlResult.Suite.Cases[0].Output != raw {
		t.Fatal("JUnit changed captured output")
	}
}

func TestTextReporterErrorLinesCannotStartCommands(t *testing.T) {
	results := []*FileResult{
		{File: "test.star", SetupError: errors.New("::warning::evil\n##[add-mask]secret")},
		{File: "test.star", TeardownError: errors.New("::error::evil\n##[add-mask]secret")},
	}
	for _, result := range results {
		var out strings.Builder
		if err := (&TextReporter{}).Report(&out, result); err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(out.String(), "\n") {
			if runnerCommand(line) {
				t.Errorf("unsafe error line %q", line)
			}
		}
	}
}

func TestGitHubV2AnnotationPreservesLegacyMarkerInValue(t *testing.T) {
	t.Setenv("GITHUB_WORKSPACE", "")
	result := &FileResult{
		File:       "dir/##[add-mask]literal.star",
		SetupError: errors.New("##[add-mask]literal"),
	}

	var out strings.Builder
	if err := (&GitHubReporter{}).Report(&out, result); err != nil {
		t.Fatal(err)
	}

	found := false
	for _, line := range strings.Split(out.String(), "\n") {
		trimmed := strings.TrimLeftFunc(line, unicode.IsSpace)
		// Actions tries V2 first. A complete V2 command is consumed before the
		// legacy parser searches for its marker anywhere in the line.
		v2 := strings.HasPrefix(trimmed, "::") && strings.Contains(trimmed[2:], "::")
		if strings.HasPrefix(trimmed, "::error ") {
			found = true
			validAnnotation := v2 &&
				strings.Contains(trimmed, "file=dir/##[add-mask]literal.star") &&
				strings.HasSuffix(trimmed, "::##[add-mask]literal")
			if !validAnnotation {
				t.Errorf("annotation changed: %q", trimmed)
			}
		} else if !v2 && strings.Contains(line, "##[") {
			t.Errorf("legacy command escaped from data: %q", line)
		}
	}
	if !found {
		t.Fatal("missing error annotation")
	}
}

func TestJSONFailureDetails(t *testing.T) {
	src := []byte(`def test_values():
    assert.eq("a == b", "c")

def test_private():
    assert.eq("private", "secret", "custom message")
`)
	result, err := New(DefaultOptions()).RunFile("values_test.star", src)
	if err != nil {
		t.Fatal(err)
	}

	var buf strings.Builder
	if err := (&JSONReporter{}).ReportSummary(&buf, &RunResult{Files: []FileResult{*result}}); err != nil {
		t.Fatal(err)
	}

	var report struct {
		Results []struct {
			Tests []struct {
				Name     string
				Error    string
				Line     int
				Expected string
				Actual   string
			}
		}
	}
	if err := json.Unmarshal([]byte(buf.String()), &report); err != nil {
		t.Fatal(err)
	}

	tests := report.Results[0].Tests
	if len(tests) != 2 {
		t.Fatalf("want two results: %s", buf.String())
	}
	for _, test := range tests {
		switch test.Name {
		case "test_values":
			validDetails := test.Line == 2 &&
				test.Actual == `"a == b"` &&
				test.Expected == `"c"` &&
				strings.Contains(test.Error, "Traceback")
			if !validDetails {
				t.Errorf("missing comparison or source line: %+v", test)
			}
		case "test_private":
			validPrivate := test.Line == 5 &&
				test.Actual == "" &&
				test.Expected == "" &&
				strings.Contains(test.Error, "custom message")
			if !validPrivate {
				t.Errorf("custom assertion should omit comparison: %+v", test)
			}
		default:
			t.Fatalf("unexpected test: %s", test.Name)
		}
	}
}

type failingWriter struct{ err error }

func (f failingWriter) Write([]byte) (int, error) { return 0, f.err }

// shortWriter accepts one byte fewer than offered and reports no error.
type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return len(p) - 1, nil
}

// failAfter succeeds for the first n bytes and then reports an error.
type failAfter struct {
	n   int
	err error
}

func (f *failAfter) Write(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, f.err
	}
	if len(p) > f.n {
		n := f.n
		f.n = 0
		return n, f.err
	}
	f.n -= len(p)
	return len(p), nil
}

// failOnceWriter fails only on the first Write call.
type failOnceWriter struct {
	failed bool
	err    error
}

func (f *failOnceWriter) Write(p []byte) (int, error) {
	if !f.failed {
		f.failed = true
		return 0, f.err
	}
	return len(p), nil
}

func TestReportSummaryReturnsWriteErrors(t *testing.T) {
	result := &RunResult{
		Duration:        25 * time.Millisecond,
		SelectionErrors: []string{"unmatched selector"},
		Files: []FileResult{
			{
				File:     "math_test.star",
				Duration: 25 * time.Millisecond,
				Tests: []TestResult{
					{
						Name:     "test_pass",
						Passed:   true,
						Duration: 10 * time.Millisecond,
					},
					{
						Name:     "test_fail",
						Passed:   false,
						Duration: 15 * time.Millisecond,
						Error:    errors.New("assertion failed"),
					},
					{
						Name:       "test_skip",
						Passed:     true,
						Skipped:    true,
						SkipReason: "pending",
					},
				},
			},
		},
	}

	reporters := map[string]Reporter{
		"text":     &TextReporter{ShowDuration: true},
		"junit":    &JUnitReporter{},
		"markdown": &MarkdownReporter{},
		"json":     &JSONReporter{},
		"github":   &GitHubReporter{},
	}

	diskFull := errors.New("disk full")
	for name, r := range reporters {
		t.Run(name, func(t *testing.T) {
			if err := r.ReportSummary(failingWriter{err: diskFull}, result); !errors.Is(err, diskFull) {
				t.Errorf("failing writer: error = %v, want %v", err, diskFull)
			}
			if err := r.ReportSummary(shortWriter{}, result); !errors.Is(err, io.ErrShortWrite) {
				t.Errorf("short writer: error = %v, want io.ErrShortWrite", err)
			}
			if err := r.ReportSummary(&failAfter{n: 20, err: diskFull}, result); !errors.Is(err, diskFull) {
				t.Errorf("late failure: error = %v, want %v", err, diskFull)
			}
			if err := r.ReportSummary(&failOnceWriter{err: diskFull}, result); !errors.Is(err, diskFull) {
				t.Errorf("first-write failure: error = %v, want %v", err, diskFull)
			}

			var sb strings.Builder
			if err := r.ReportSummary(&sb, result); err != nil {
				t.Errorf("healthy writer: %v", err)
			}
		})
	}
}
