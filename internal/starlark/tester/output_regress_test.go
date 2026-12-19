package tester

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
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
	var buf strings.Builder
	_ = (&TextReporter{}).Report(&buf, &FileResult{File: filepath.Join(cwd, "pkg", "a_test.star"), Tests: []TestResult{{Name: "t", Passed: true}}})
	if !strings.Contains(buf.String(), "FILE  "+filepath.Join("pkg", "a_test.star")+"\n") {
		t.Errorf("got %q", buf.String())
	}
}
