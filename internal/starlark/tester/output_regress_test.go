package tester

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"go.starlark.net/starlark"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode"
)

func TestMarkdownReporterFenceSurvivesBackticks(t *testing.T) {
	result := &RunResult{Files: []FileResult{{
		File:  "a_test.star",
		Tests: []TestResult{{Name: "test_x", Error: &testError{msg: "got ```\n# injected\n``` end"}}},
	}}}
	var buf strings.Builder
	reporter := &MarkdownReporter{}
	reporter.ReportSummary(&buf, result)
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
	if out := buf.String(); !strings.Contains(out, "FILE  pkg/math_test.star\n") || !strings.Contains(out, "PASS  test_add") {
		t.Errorf("output = %q", out)
	}
}

func TestDiscoverFilesSkipsHiddenAndVendoredDirs(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"a_test.star", "sub/b_test.star", ".git/c_test.star", "node_modules/pkg/d_test.star", "sub/vendor/e_test.star", ".hidden/x/f_test.star"} {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("def test_x(): pass\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rel := func(files []string) string {
		var out []string
		for _, f := range files {
			r, _ := filepath.Rel(root, f)
			out = append(out, filepath.ToSlash(r))
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}

	got, err := DiscoverFiles(root, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "a_test.star,sub/b_test.star,sub/vendor/e_test.star"; rel(got) != want {
		t.Errorf("recursive = %s, want %s", rel(got), want)
	}

	// Naming a skipped directory explicitly still searches it.
	got, err = DiscoverFiles(filepath.Join(root, "node_modules"), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "node_modules/pkg/d_test.star"; rel(got) != want {
		t.Errorf("explicit = %s, want %s", rel(got), want)
	}
}

func TestMarkdownReporterEscapesNamesAndReasons(t *testing.T) {
	name := "test_<b>|`x`\nnext"
	result := &RunResult{Files: []FileResult{{
		File: "a_test.star",
		Tests: []TestResult{
			{Name: name, Error: &testError{msg: "boom"}},
			{Name: name, Passed: true, Skipped: true, SkipReason: "<script>\nwhy"},
		},
	}}}
	var buf strings.Builder
	(&MarkdownReporter{}).ReportSummary(&buf, result)
	out := buf.String()
	if strings.Contains(out, "<script>") {
		t.Errorf("raw HTML leaked:\n%s", out)
	}
	if !strings.Contains(out, "<summary><code>a_test.star::test_&lt;b&gt;|`x` next</code></summary>") {
		t.Errorf("summary line not escaped on one line:\n%s", out)
	}
	if !strings.Contains(out, "- ``a_test.star::test_<b>|`x` next`` - &lt;script&gt; why") {
		t.Errorf("skipped line not quoted safely:\n%s", out)
	}
}

func TestTextReporterShowsRelativePath(t *testing.T) {
	cwd, _ := os.Getwd()
	result, err := New(DefaultOptions()).RunFile(filepath.Join(cwd, "pkg", "a_test.star"), []byte("def test_t():\n    pass\n"))
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	_ = (&TextReporter{}).Report(&buf, result)
	if !strings.Contains(buf.String(), "FILE  pkg/a_test.star\n") {
		t.Errorf("got %q", buf.String())
	}
}

func TestExpandPathsGlobDirectoriesAndDuplicatePaths(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "suite")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "x_test.star")
	if err := os.WriteFile(file, nil, 0644); err != nil {
		t.Fatal(err)
	}
	got, err := ExpandPaths([]string{filepath.Join(root, "s*"), file, filepath.Join(dir, ".", "x_test.star")}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != file {
		t.Fatalf("got %v, want [%s]", got, file)
	}
}

func TestErrorLocationWrappedAndWindows(t *testing.T) {
	_, err := starlark.ExecFile(&starlark.Thread{Name: "test"}, "actual.star", "\nfail(\"broken\")\n", nil)
	if err == nil {
		t.Fatal("expected failure")
	}
	file, line := parseErrorLocation("default.star", fmt.Errorf("wrapped: %w", err))
	if file != "actual.star" || line != 2 {
		t.Errorf("wrapped: %s:%d", file, line)
	}
	file, line = parseErrorLocation("fallback.star", fmt.Errorf(`C:\repo\test.star:42:1: failure`))
	if file != `C:\repo\test.star` || line != 42 {
		t.Errorf("windows: %s:%d", file, line)
	}
}

func TestReportersIncludeOutcomeCounts(t *testing.T) {
	result := &RunResult{Files: []FileResult{{File: "x.star", SetupError: fmt.Errorf("setup"), TeardownError: fmt.Errorf("teardown"), Tests: []TestResult{{Name: "skip", Skipped: true, SkipReason: "why"}, {Name: "xfail", XFail: true, Passed: true, XFailReason: "known"}, {Name: "xpass", XPass: true}}}}}
	var out strings.Builder
	(&JSONReporter{}).ReportSummary(&out, result)
	var raw struct {
		Results []struct {
			SetupError    string `json:"setup_error"`
			TeardownError string `json:"teardown_error"`
			Tests         []struct{ Skipped, XFail, XPass bool }
		}
	}
	if err := json.Unmarshal([]byte(out.String()), &raw); err != nil {
		t.Fatal(err)
	}
	if raw.Results[0].SetupError != "setup" || raw.Results[0].TeardownError != "teardown" {
		t.Errorf("JSON setup/teardown errors: %s", out.String())
	}
	tests := raw.Results[0].Tests
	if !tests[0].Skipped || !tests[1].XFail || !tests[2].XPass {
		t.Errorf("JSON: %s", out.String())
	}
	out.Reset()
	(&JUnitReporter{}).ReportSummary(&out, result)
	var suites struct {
		Tests    int `xml:"tests,attr"`
		Failures int `xml:"failures,attr"`
		Skipped  int `xml:"skipped,attr"`
		Suite    struct {
			Tests   int `xml:"tests,attr"`
			Skipped int `xml:"skipped,attr"`
		} `xml:"testsuite"`
	}
	if err := xml.Unmarshal([]byte(out.String()), &suites); err != nil {
		t.Fatal(err)
	}
	if suites.Tests != 5 || suites.Failures != 1 || suites.Skipped != 1 || suites.Suite.Tests != 5 || suites.Suite.Skipped != 1 {
		t.Errorf("XML: %s", out.String())
	}
}

func TestReportersPreserveCapturedOutput(t *testing.T) {
	result := &RunResult{Files: []FileResult{{File: "a.star", Output: "module\n", Tests: []TestResult{{Name: "test_a", Passed: true, Output: "hello\n"}}}}}
	var out strings.Builder
	(&JSONReporter{}).ReportSummary(&out, result)
	var data struct {
		Results []struct {
			Output string
			Tests  []struct{ Output string }
		}
	}
	if err := json.Unmarshal([]byte(out.String()), &data); err != nil {
		t.Fatal(err)
	}
	if data.Results[0].Output != "module\n" || data.Results[0].Tests[0].Output != "hello\n" {
		t.Errorf("JSON: %s", out.String())
	}
	out.Reset()
	(&JUnitReporter{}).ReportSummary(&out, result)
	var suites struct {
		Suite struct {
			Output string `xml:"system-out"`
			Cases  []struct {
				Output string `xml:"system-out"`
			} `xml:"testcase"`
		} `xml:"testsuite"`
	}
	if err := xml.Unmarshal([]byte(out.String()), &suites); err != nil {
		t.Fatal(err)
	}
	if suites.Suite.Output != "module\n" || suites.Suite.Cases[0].Output != "hello\n" {
		t.Errorf("XML: %s", out.String())
	}
}

func TestDiscoveryFollowsRegularSymlinksAndLiteralGlobMatches(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(real, "actual.star")
	if err := os.WriteFile(target, nil, 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(real, "linked_test.star")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dangling := filepath.Join(real, "dangling[_test.star")
	if err := os.Symlink(filepath.Join(root, "missing"), dangling); err != nil {
		t.Fatal(err)
	}
	files, err := DiscoverFiles(real, nil, false)
	if err != nil || len(files) != 1 || files[0] != link {
		t.Fatalf("discover = %v, %v", files, err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	files, err = ExpandPaths([]string{alias}, nil, false)
	if err != nil || len(files) != 1 || files[0] != filepath.Join(alias, "linked_test.star") {
		t.Fatalf("symlink root = %v, %v", files, err)
	}
	files, err = ExpandPaths([]string{filepath.Join(real, "*")}, nil, false)
	if err != nil {
		t.Fatalf("glob with dangling metacharacter symlink: %v", err)
	}
	for _, file := range files {
		if file == dangling {
			t.Fatalf("included dangling symlink: %v", files)
		}
	}
}

func TestDiscoveryRejectsFIFO(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mkfifo unavailable")
	}
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skip("mkfifo unavailable")
	}
	root := t.TempDir()
	fifo := filepath.Join(root, "fifo_test.star")
	if out, err := exec.Command(mkfifo, fifo).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %s: %v", out, err)
	}
	link := filepath.Join(root, "linked_test.star")
	if err := os.Symlink(fifo, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	files, err := DiscoverFiles(root, nil, false)
	if err != nil || len(files) != 0 {
		t.Fatalf("discovered %v, %v", files, err)
	}
	if _, err := ExpandPaths([]string{link}, nil, false); err == nil {
		t.Fatal("explicit FIFO symlink accepted")
	}
}

func TestVerboseTextShowsCapturedModuleOutput(t *testing.T) {
	result := &FileResult{File: "a.star", Output: "module\n::warning::untrusted\n", Tests: []TestResult{{Name: "test_a", Passed: true}}}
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
	result := &RunResult{Files: []FileResult{{File: "a.star", SetupError: fmt.Errorf("setup"), TeardownError: fmt.Errorf("teardown"), Tests: []TestResult{{Name: "xfail", XFail: true, Passed: true}, {Name: "xpass", XFail: true, XPass: true}, {Name: "skip", Skipped: true, Passed: true}}}}}
	var out strings.Builder
	(&JUnitReporter{}).ReportSummary(&out, result)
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
	if suites.Tests != 5 || suites.Suite.Tests != 5 || suites.Failures != 1 || suites.Errors != 2 || suites.Skipped != 1 || len(suites.Suite.Cases) != 5 || suites.Suite.Cases[0].Failure != nil || suites.Suite.Cases[1].Failure == nil {
		t.Fatalf("XML: %s", out.String())
	}
}

// runnerCommand models Actions runner parsing: v2 trims leading whitespace;
// legacy commands may begin anywhere in the line.
func runnerCommand(line string) bool {
	line = strings.TrimLeftFunc(line, unicode.IsSpace)
	return strings.HasPrefix(line, "::") || strings.Contains(line, "##[")
}

func TestHumanOutputNeutralizesWorkflowCommands(t *testing.T) {
	result := &FileResult{File: "path\n::warning::bad##[add-mask]secret", Output: "::warning::bad\n   ::error::bad\npre ##[add-mask]secret\r::notice::bad\n", Tests: []TestResult{{Name: "case\n::error::bad##[add-mask]secret", Passed: true, Output: "::notice::bad\n##[add-mask]secret\n"}, {Name: "skip##[add-mask]secret", Skipped: true, SkipReason: "\n::warning::bad##[add-mask]secret"}}}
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
	if !strings.Contains(output.String(), "::group::") || !strings.Contains(output.String(), "::notice ") || !strings.Contains(output.String(), "::endgroup::") {
		t.Fatalf("missing intended commands: %s", output.String())
	}
}

func TestMachineReadableOutputPreservesWorkflowText(t *testing.T) {
	raw := "::warning::text\n##[add-mask]secret\n"
	result := &RunResult{Files: []FileResult{{File: "test.star", Output: raw, Tests: []TestResult{{Name: "test", Passed: true, Output: raw}}}}}
	var out strings.Builder
	(&JSONReporter{}).ReportSummary(&out, result)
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
	(&JUnitReporter{}).ReportSummary(&out, result)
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
	for _, result := range []*FileResult{
		{File: "test.star", SetupError: errors.New("::warning::evil\n##[add-mask]secret")},
		{File: "test.star", TeardownError: errors.New("::error::evil\n##[add-mask]secret")},
	} {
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
	result := &FileResult{File: "dir/##[add-mask]literal.star", SetupError: errors.New("##[add-mask]literal")}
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
			if !v2 || !strings.Contains(trimmed, "file=dir/##[add-mask]literal.star") || !strings.HasSuffix(trimmed, "::##[add-mask]literal") {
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
	result, err := New(DefaultOptions()).RunFile("values_test.star", []byte(`def test_values():
    assert.eq("a == b", "c")

def test_private():
    assert.eq("private", "secret", "custom message")
`))
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	(&JSONReporter{}).ReportSummary(&buf, &RunResult{Files: []FileResult{*result}})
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
			if test.Line != 2 || test.Actual != `"a == b"` || test.Expected != `"c"` || !strings.Contains(test.Error, "Traceback") {
				t.Errorf("missing comparison or source line: %+v", test)
			}
		case "test_private":
			if test.Line != 5 || test.Actual != "" || test.Expected != "" || !strings.Contains(test.Error, "custom message") {
				t.Errorf("custom assertion should omit comparison: %+v", test)
			}
		default:
			t.Fatalf("unexpected test: %s", test.Name)
		}
	}
}
