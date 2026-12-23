package skytest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/ci"
	"github.com/albertocavalcante/sky/internal/cmd/skycov"
)

// reportProject fails in each way that puts a file name into a report.
var reportProject = map[string]string{
	"MODULE.bazel":      "",
	"lib/BUILD.bazel":   "",
	"lib/defs.bzl":      "def broken():\n    fail(\"in lib\")\n",
	"sub/conftest.star": "def fixture_bad():\n    fail(\"in fixture\")\n",
	"sub/a_test.star": `load("//lib:defs.bzl", "broken")

__test_meta__ = {"test_skipped": {"skip": "later"}, "test_xpass": {"xfail": "bug"}}

def test_direct():
    fail("no")

def test_loaded():
    broken()

def test_fixture(bad):
    pass

def test_snapshot():
    assert.snapshot("value", "one")

def test_skipped():
    pass

def test_xpass():
    pass
`,
	// A directory in place of the snapshot, so that reading it fails.
	"sub/__snapshots__/a_test/test_snapshot__one.snap/x": "",
}

var reportTimes = regexp.MustCompile(`(time|timestamp)="[^"]*"|"(duration_ms|timestamp)": [^,\n]*|in \*\*[^*]*\*\*|Generated: [^<]*`)

// sky-ci leaves this line out for a run of 0 ms.
var reportDuration = regexp.MustCompile(`⏱️ Duration: .*\n\n`)

// allReports runs the tests in dir and returns every report, without times.
func allReports(t *testing.T, dir string, args ...string) map[string]string {
	t.Helper()
	t.Chdir(dir)
	reports := make(map[string]string)
	add := func(name, text string) {
		reports[name] = reportDuration.ReplaceAllString(reportTimes.ReplaceAllString(text, "TIME"), "")
	}
	for _, format := range []string{"v", "json", "junit", "markdown", "github"} {
		_, out, stderr := runSkytest(t, append([]string{"-" + format, "-r"}, args...)...)
		if !strings.Contains(out, "test_direct") {
			t.Fatalf("-%s: %s%s", format, out, stderr)
		}
		add(format, out)
		if format != "json" {
			continue
		}
		summary := filepath.Join(t.TempDir(), "summary")
		t.Setenv("GITHUB_STEP_SUMMARY", summary)
		t.Setenv("GITHUB_OUTPUT", "")
		var annotations bytes.Buffer
		ci.Run([]string{"-system=github"}, strings.NewReader(out), &annotations, io.Discard)
		add("sky-ci annotations", annotations.String())
		text, err := os.ReadFile(summary)
		if err != nil {
			t.Fatal(err)
		}
		add("sky-ci summary", string(text))
	}
	profile := filepath.Join(t.TempDir(), "coverage.json")
	for _, version := range []string{"1", "2"} {
		runSkytest(t, append([]string{"-coverage", "-coverprofile=" + profile, "-coverage-json-version=" + version, "-r"}, args...)...)
		data, err := os.ReadFile(profile)
		if err != nil {
			t.Fatal(err)
		}
		add("coverage.json version "+version, string(data))
	}
	for _, format := range []string{"text", "json", "html", "lcov", "cobertura"} {
		for _, source := range []string{"", "."} {
			var out, stderr bytes.Buffer
			if code := skycov.RunWithIO(context.Background(), []string{"-v", "-format=" + format, "-source=" + source, profile}, nil, &out, &stderr); code != 0 {
				t.Fatalf("skycov -format=%s: %s", format, stderr.String())
			}
			add("skycov "+format+" -source="+source, out.String())
		}
	}
	return reports
}

func TestReportsDoNotDependOnTheDirectory(t *testing.T) {
	t.Setenv("GITHUB_WORKSPACE", "")
	first, second := writeTree(t, reportProject), writeTree(t, reportProject)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(second, link); err != nil {
		t.Skip(err)
	}
	want := allReports(t, first, ".")
	runs := map[string]map[string]string{
		"other directory":   allReports(t, second, "."),
		"absolute argument": allReports(t, second, second),
		"symlink":           allReports(t, link, "."),
		"other spelling":    allReports(t, second, link),
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		text := want[name]
		if strings.Contains(text, filepath.Base(filepath.Dir(first))) || !strings.Contains(text, "sub/a_test.star") && name != "sky-ci summary" {
			t.Errorf("%s:\n%s", name, text)
		}
		if !strings.Contains(text, "lib/defs.bzl") {
			t.Errorf("%s does not name the loaded file:\n%s", name, text)
		}
		if name == "json" && !strings.Contains(text, "sub/__snapshots__/a_test/") {
			t.Errorf("no snapshot error:\n%s", text)
		}
		for run, reports := range runs {
			if reports[name] != text {
				t.Errorf("%s differs with %s:\n%s\nwant:\n%s", name, run, reports[name], text)
			}
		}
	}
}

// The runner of GitHub reads a relative name from the root of the checkout,
// not from the directory of the step.
func TestAnnotationsBelowTheWorkspace(t *testing.T) {
	root := writeTree(t, reportProject)
	t.Setenv("GITHUB_WORKSPACE", root)
	reports := allReports(t, filepath.Join(root, "sub"), ".")
	for _, name := range []string{"github", "sky-ci annotations"} {
		for _, line := range strings.Split(reports[name], "\n") {
			if file, ok := strings.CutPrefix(line, "::error file="); ok && !strings.HasPrefix(file, "sub/a_test.star") && !strings.HasPrefix(file, "sub/conftest.star") && !strings.HasPrefix(file, "lib/defs.bzl") {
				t.Errorf("%s: %s", name, line)
			}
		}
		if !strings.Contains(reports[name], "::error file=sub/a_test.star") {
			t.Errorf("%s:\n%s", name, reports[name])
		}
	}
	// Other reports keep to the working directory and name files outside it in full.
	if got := reports["junit"]; !strings.Contains(got, `classname="a_test.star"`) || !strings.Contains(got, filepath.Join(root, "lib", "defs.bzl")) {
		t.Errorf("junit:\n%s", got)
	}
}

// spellings returns a directory that is also the working directory, and a link to it.
func spellings(t *testing.T, files map[string]string) (dir, link string) {
	t.Helper()
	dir = writeTree(t, files)
	link = filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	t.Chdir(dir)
	return dir, link
}

// Reports rename files, but a selection is judged by the path that was asked for.
func TestSelectorWithAnotherSpelling(t *testing.T) {
	dir, link := spellings(t, map[string]string{"sub/a_test.star": "def test_a():\n    pass\n"})
	for _, root := range []string{".", dir, link} {
		for _, path := range []string{filepath.Join(root, "sub", "a_test.star"), filepath.Join(root, "sub")} {
			if code, out, errOut := runSkytest(t, path+"::test_a"); code != exitOK || !strings.Contains(out, "1 passed") {
				t.Errorf("%s::test_a: exit %d\n%s%s", path, code, out, errOut)
			}
			if code, _, errOut := runSkytest(t, path+"::test_nope"); code != exitError || !strings.Contains(errOut, `no test named "test_nope"`) {
				t.Errorf("%s::test_nope: exit %d: %s", path, code, errOut)
			}
		}
	}
}

// A stub file stays one when a test also loads it, and its lines never count.
func TestLoadedStubFileWithAnotherSpelling(t *testing.T) {
	dir, link := spellings(t, map[string]string{
		"host.star": "def native():\n    pass\n\nother = 1\n",
		"a_test.star": `load("host.star", "other")

def test_type():
    native()
    assert.eq((type(native), other), ("builtin_function_or_method", 1))
`,
	})
	for _, root := range []string{".", dir, link} {
		stubs, profile := filepath.Join(root, "host.star"), filepath.Join(t.TempDir(), "coverage.json")
		if code, out, errOut := runSkytest(t, "-coverage", "-coverprofile="+profile, "-stubs", stubs, "a_test.star"); code != exitOK {
			t.Errorf("-stubs %s: exit %d\n%s%s", stubs, code, out, errOut)
		}
		if data, err := os.ReadFile(profile); err != nil || strings.Contains(string(data), "host.star") {
			t.Errorf("-stubs %s: %v\n%s", stubs, err, data)
		}
	}
}

// Statements are counted by the name of their file, whatever its spelling.
func TestCoverageWithAnotherSpelling(t *testing.T) {
	dir, link := spellings(t, map[string]string{
		"lib.star":    "def f():\n    return 1\n",
		"a_test.star": "load(\"lib.star\", \"f\")\n\ndef test_f():\n    assert.eq(f(), 1)\n",
	})
	for _, root := range []string{".", dir, link} {
		profile := filepath.Join(t.TempDir(), "coverage.json")
		runSkytest(t, "-coverage", "-coverprofile="+profile, filepath.Join(root, "a_test.star"))
		data, err := os.ReadFile(profile)
		if err != nil {
			t.Fatal(err)
		}
		var report struct {
			Files []struct{ Path string }
			Total int `json:"total_lines"`
			Hit   int `json:"covered_lines"`
		}
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Files) != 2 || report.Total != 5 || report.Hit != 5 {
			t.Errorf("%s: %+v, want 5 of 5 lines in 2 files", root, report)
		}
	}
}
