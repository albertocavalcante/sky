package skyquery

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun_Version(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-version"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-version) returned %d, want 0", code)
	}
	if stdout.Len() == 0 {
		t.Error("RunWithIO(-version) produced no output")
	}
}

func TestRun_Help(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-help"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-help) returned %d, want 0", code)
	}
}

func TestRun_CancelledContextStopsEvenWithKeepGoing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.star"), []byte("x = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	code := RunWithIO(ctx, []string{"--keep_going", "--workspace", dir, "files(//...)"}, nil, &stdout, &stderr)
	if code != exitError || stdout.Len() != 0 || !strings.Contains(stderr.String(), context.Canceled.Error()) {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := RunWithIO(ctx, []string{"--help"}, nil, &stdout, &stderr); code != exitOK || !strings.Contains(stderr.String(), "Usage:") {
		t.Fatalf("help with cancelled context: exit %d stderr %q", code, stderr.String())
	}
}

func TestRun_QueryLoads(t *testing.T) {
	dir := t.TempDir()

	// Create a simple dependency graph
	libFile := filepath.Join(dir, "lib.star")
	if err := os.WriteFile(libFile, []byte("def helper():\n    return 42\n"), 0644); err != nil {
		t.Fatalf("failed to write lib file: %v", err)
	}

	mainFile := filepath.Join(dir, "main.star")
	mainContent := `load("lib.star", "helper")

result = helper()
`
	if err := os.WriteFile(mainFile, []byte(mainContent), 0644); err != nil {
		t.Fatalf("failed to write main file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-workspace", dir, "loads(//...)"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(loads query) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	// Should list lib.star as the loaded module
	if !strings.Contains(stdout.String(), "lib.star") {
		t.Errorf("loads query did not return lib.star\noutput: %s", stdout.String())
	}
}

func TestRun_QueryLoadedBy(t *testing.T) {
	dir := t.TempDir()

	// Create a dependency graph
	libFile := filepath.Join(dir, "lib.star")
	if err := os.WriteFile(libFile, []byte("def helper():\n    return 42\n"), 0644); err != nil {
		t.Fatalf("failed to write lib file: %v", err)
	}

	mainFile := filepath.Join(dir, "main.star")
	mainContent := `load("lib.star", "helper")
result = helper()
`
	if err := os.WriteFile(mainFile, []byte(mainContent), 0644); err != nil {
		t.Fatalf("failed to write main file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-workspace", dir, `loadedby("lib.star")`}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(loadedby query) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	// Should list main.star as a file that loads lib.star
	if !strings.Contains(stdout.String(), "main.star") {
		t.Errorf("loadedby query did not return main.star\noutput: %s", stdout.String())
	}
}

func TestRun_QueryFiles(t *testing.T) {
	dir := t.TempDir()

	file1 := filepath.Join(dir, "a.star")
	file2 := filepath.Join(dir, "b.star")

	if err := os.WriteFile(file1, []byte("x = 1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file2, []byte("y = 2\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-workspace", dir, "files(//...)"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(files query) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	output := stdout.String()
	if !strings.Contains(output, "a.star") {
		t.Errorf("files query did not return a.star\noutput: %s", output)
	}
	if !strings.Contains(output, "b.star") {
		t.Errorf("files query did not return b.star\noutput: %s", output)
	}
}

func TestUTF8BOM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "build.star")
	if err := os.WriteFile(path, []byte("\xef\xbb\xbfdef library(name):\n    pass\nlibrary(name = \"x\")\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"-workspace", dir, "calls(library, //...)"}, nil, &out, &stderr); code != 0 || !strings.Contains(out.String(), "library") {
		t.Fatalf("exit %d, output %q, stderr %q", code, out.String(), stderr.String())
	}
}

func TestRun_QueryCalls(t *testing.T) {
	dir := t.TempDir()

	file := filepath.Join(dir, "build.star")
	content := `def library(name, srcs):
    pass

def binary(name, deps):
    pass

library(name = "mylib", srcs = ["a.star"])
binary(name = "mybin", deps = [":mylib"])
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-workspace", dir, "calls(library, //...)"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(calls query) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	// Should find the library call
	if !strings.Contains(stdout.String(), "library") {
		t.Errorf("calls query did not return library call\noutput: %s", stdout.String())
	}
}

func TestRun_QueryFilter(t *testing.T) {
	dir := t.TempDir()

	file1 := filepath.Join(dir, "foo_test.star")
	file2 := filepath.Join(dir, "bar_test.star")
	file3 := filepath.Join(dir, "lib.star")

	if err := os.WriteFile(file1, []byte("x = 1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file2, []byte("y = 2\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file3, []byte("z = 3\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-workspace", dir, `filter(".*_test\.star", files(//...))`}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(filter query) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	output := stdout.String()
	if !strings.Contains(output, "foo_test.star") {
		t.Errorf("filter query did not return foo_test.star\noutput: %s", output)
	}
	if !strings.Contains(output, "bar_test.star") {
		t.Errorf("filter query did not return bar_test.star\noutput: %s", output)
	}
	if strings.Contains(output, "lib.star") {
		t.Errorf("filter query incorrectly returned lib.star\noutput: %s", output)
	}
}

func TestRun_OutputFormats(t *testing.T) {
	dir := t.TempDir()

	file := filepath.Join(dir, "test.star")
	if err := os.WriteFile(file, []byte("x = 1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Test the supported output formats: name, location, json, count
	formats := []string{"name", "location", "json", "count"}
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := RunWithIO(context.Background(), []string{"-workspace", dir, "-output", format, "files(//...)"}, nil, &stdout, &stderr)

			if code != 0 {
				t.Errorf("RunWithIO(-output %s) returned %d, want 0\nstderr: %s", format, code, stderr.String())
			}

			// Verify output is not empty (should have at least one file)
			if stdout.Len() == 0 {
				t.Errorf("RunWithIO(-output %s) produced no output", format)
			}
		})
	}
}

func TestRun_InvalidQuery(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"invalid_function()"}, nil, &stdout, &stderr)

	if code == 0 {
		t.Error("RunWithIO(invalid query) returned 0, want non-zero")
	}
}

func TestRun_NoQuery(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{}, nil, &stdout, &stderr)

	// Should show usage or error when no query provided
	if code == 0 && stdout.Len() == 0 && stderr.Len() == 0 {
		t.Error("RunWithIO() with no args produced no output")
	}
}

func TestRun_KeepGoing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "good.star"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.star"), []byte("def (:\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"-workspace", dir, "files(//...)"}, nil, &stdout, &stderr); code == 0 {
		t.Errorf("parse errors without --keep_going should be non-zero\nstderr: %s", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := RunWithIO(context.Background(), []string{"-workspace", dir, "--keep_going", "files(//...)"}, nil, &stdout, &stderr); code != 0 {
		t.Errorf("--keep_going returned %d, want 0\nstderr: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "good.star") {
		t.Errorf("missing good.star in output: %s", stdout.String())
	}
}

func TestAllLoadsFormatsProvenance(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"a.bzl": "\nload(\"//:b.bzl\", \"x\")\n",
		"b.bzl": "\n\nload(\"//:c.bzl\", \"x\")\n",
		"c.bzl": "\n\n\nload(\"//:a.bzl\", \"x\")\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, format := range []string{"name", "location", "json", "count"} {
		t.Run(format, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := RunWithIO(context.Background(), []string{"-workspace", root, "-output", format, "allloads(//:a.bzl)"}, nil, &stdout, &stderr); code != 0 {
				t.Fatalf("code %d: %s", code, stderr.String())
			}
			got := stdout.String()
			switch format {
			case "name":
				for _, name := range []string{"//:a.bzl", "//:b.bzl", "//:c.bzl"} {
					if !strings.Contains(got, name) {
						t.Errorf("missing %s: %s", name, got)
					}
				}
			case "location":
				for _, line := range []string{"a.bzl:2: //:b.bzl", "b.bzl:3: //:c.bzl", "c.bzl:4: //:a.bzl"} {
					if !strings.Contains(got, line) {
						t.Errorf("missing %s: %s", line, got)
					}
				}
			case "count":
				if got != "3\n" {
					t.Errorf("count %q", got)
				}
			case "json":
				var data struct {
					Results []struct {
						Name, File, Root string
						Line             int
					}
				}
				if err := json.Unmarshal(stdout.Bytes(), &data); err != nil {
					t.Fatal(err)
				}
				want := map[string]struct {
					file string
					line int
				}{"//:b.bzl": {"a.bzl", 2}, "//:c.bzl": {"b.bzl", 3}, "//:a.bzl": {"c.bzl", 4}}
				if len(data.Results) != len(want) {
					t.Fatalf("got %+v", data.Results)
				}
				for _, item := range data.Results {
					w := want[item.Name]
					if item.Root != "a.bzl" || item.File != w.file || item.Line != w.line {
						t.Errorf("item %+v", item)
					}
				}
			}
		})
	}
}

func TestUnsupportedLiteralReportsAndKeepGoing(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"x = b\"PK\"\n", "bytes literal"},
		{"x = 5.e10\n", "floating-point exponent"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "bad.star"), []byte(tc.src), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "good.star"), []byte("def visible():\n    pass\n"), 0600); err != nil {
			t.Fatal(err)
		}
		var out, stderr bytes.Buffer
		code := RunWithIO(context.Background(), []string{"--workspace", dir, "defs(//...)"}, nil, &out, &stderr)
		if code != exitError || !strings.Contains(stderr.String(), tc.want) || !strings.Contains(stderr.String(), "--keep_going") {
			t.Fatalf("code=%d out=%s err=%s", code, &out, &stderr)
		}
		if err := os.Remove(filepath.Join(dir, "good.star")); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		stderr.Reset()
		code = RunWithIO(context.Background(), []string{"--workspace", dir, "defs(//...)"}, nil, &out, &stderr)
		if code != exitError || !strings.Contains(stderr.String(), tc.want) || !strings.Contains(stderr.String(), "--keep_going") {
			t.Fatalf("only bad file: code=%d out=%s err=%s", code, &out, &stderr)
		}
		if err := os.WriteFile(filepath.Join(dir, "good.star"), []byte("def visible():\n    pass\n"), 0600); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		stderr.Reset()
		code = RunWithIO(context.Background(), []string{"--workspace", dir, "--keep_going", "defs(//...)"}, nil, &out, &stderr)
		if code != exitOK || !strings.Contains(out.String(), "visible") || !strings.Contains(stderr.String(), tc.want) {
			t.Fatalf("code=%d out=%s err=%s", code, &out, &stderr)
		}
	}
}

func TestColonLoadsUseImporterPackage(t *testing.T) {
	for _, tc := range []struct{ file, label string }{
		{"BUCK", "//pkg:defs.bzl"},
		{"query.bxl", "//pkg:defs.bzl"},
		{"rules.bzl", "//pkg:defs.bzl"},
		{"plain.star", "//:defs.bzl"},
		{"Tiltfile", "//:defs.bzl"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "pkg"), 0755); err != nil {
				t.Fatal(err)
			}
			importer := "pkg/" + tc.file
			for name, contents := range map[string]string{
				".buckconfig":  "",
				"BUILD.bazel":  "",
				"defs.bzl":     "x = 1\n",
				"pkg/defs.bzl": "x = 2\n",
				importer:       "load(\":defs.bzl\", \"x\")\n",
			} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0644); err != nil {
					t.Fatal(err)
				}
			}
			check := func(query, want string) {
				t.Helper()
				if got := strings.TrimSpace(runQuery(t, root, "name", query)); got != want {
					t.Errorf("%s = %q, want %q", query, got, want)
				}
			}
			check("allloads(//"+importer+")", tc.label)
			if tc.label == "//pkg:defs.bzl" {
				check("loadedby(//pkg/defs.bzl)", importer)
				check("loadedby(//defs.bzl)", "")
			} else {
				check("loadedby(//pkg/defs.bzl)", "")
				check("loadedby(//defs.bzl)", importer)
			}
		})
	}
}
