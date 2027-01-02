package tester

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"strings"
	"testing"

	"go.starlark.net/starlark"
)

func TestJSONReporterControlCharactersAreValidJSON(t *testing.T) {
	name := "test_\a\x00\x01_\"q\"\\   é <&>"
	msg := "fail: \a \x1b[31m \x00 \x7f\ttab\nnewline"
	file := "bel\a_test.star"
	result := &RunResult{Files: []FileResult{{
		File: file,
		Tests: []TestResult{
			{Name: name, Passed: false, Error: errors.New(msg)},
			{Name: "ok", Passed: true},
		},
	}}}

	var buf strings.Builder
	if err := (&JSONReporter{}).ReportSummary(&buf, result); err != nil {
		t.Fatal(err)
	}

	var got struct {
		Passed  int `json:"passed"`
		Failed  int `json:"failed"`
		Total   int `json:"total"`
		Files   int `json:"files"`
		Results []struct {
			File  string `json:"file"`
			Tests []struct {
				Name   string `json:"name"`
				Passed bool   `json:"passed"`
				Error  string `json:"error"`
			} `json:"tests"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(buf.String()), &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, buf.String())
	}
	if got.Passed != 1 || got.Failed != 1 || got.Total != 2 || got.Files != 1 {
		t.Errorf("counts = %+v", got)
	}
	if len(got.Results) != 1 || got.Results[0].File != file {
		t.Fatalf("results = %+v", got.Results)
	}
	tc := got.Results[0].Tests
	if len(tc) != 2 || tc[0].Name != name || tc[0].Error != msg || tc[1].Error != "" {
		t.Errorf("tests = %+v", tc)
	}
}

func TestJSONReporterEmptyResultsAreValidJSON(t *testing.T) {
	var buf strings.Builder
	if err := (&JSONReporter{}).ReportSummary(&buf, &RunResult{Files: []FileResult{{File: "a\a.star"}}}); err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(buf.String()), &v); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, buf.String())
	}
	if _, ok := v["results"].([]any); !ok {
		t.Errorf("results is not an array: %v", v["results"])
	}
}

func TestGitHubReporterEscapesNamesAndPaths(t *testing.T) {
	evil := "case\n::error::injected"
	file := "dir/a\n::warning::file.star"
	fr := &FileResult{
		File: file,
		Tests: []TestResult{
			{Name: evil + "p", Passed: true},
			{Name: evil + "f", Passed: false, Error: errors.New("boom")},
			{Name: evil + "s", Passed: true, Skipped: true},
			{Name: evil + "x", Passed: false, XPass: true},
			{Name: evil + "xf", Passed: true, XFail: true},
		},
	}
	var buf strings.Builder
	if err := (&GitHubReporter{}).Report(&buf, fr); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.HasPrefix(line, "::error::injected") || strings.HasPrefix(line, "::warning::file.star") {
			t.Errorf("injected workflow command at start of line: %q\nfull output:\n%s", line, buf.String())
		}
	}
	if !strings.Contains(buf.String(), `case\n::error::injectedp`) {
		t.Errorf("expected escaped name in status line:\n%s", buf.String())
	}
}

func TestReportersIncludeWrappedStarlarkBacktrace(t *testing.T) {
	_, evalErr := starlark.ExecFile(&starlark.Thread{Name: "test"}, "trace.star", "def f():\n    fail('boom')\nf()\n", nil)
	if evalErr == nil {
		t.Fatal("expected failure")
	}
	failure := errors.Join(evalErr, errors.New("teardown failed"))
	file := FileResult{File: "trace.star", Tests: []TestResult{{Name: "test_a", Error: failure}}}
	for name, reporter := range map[string]Reporter{"text": &TextReporter{}, "github": &GitHubReporter{}, "junit": &JUnitReporter{}, "json": &JSONReporter{}, "markdown": &MarkdownReporter{}} {
		var out strings.Builder
		if err := reporter.Report(&out, &file); err != nil {
			t.Fatal(err)
		}
		if err := reporter.ReportSummary(&out, &RunResult{Files: []FileResult{file}}); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if !strings.Contains(text, "Traceback") || !strings.Contains(text, "trace.star") || !strings.Contains(text, "teardown failed") {
			t.Errorf("%s missing trace or joined error: %s", name, text)
		}
	}
}

func TestErrorTextIncludesNestedLoadFrames(t *testing.T) {
	thread := &starlark.Thread{Name: "test"}
	thread.Load = func(thread *starlark.Thread, _ string) (starlark.StringDict, error) {
		return starlark.ExecFile(thread, "inner.star", "def inner():\n    fail('boom')\ninner()\n", nil)
	}
	_, err := starlark.ExecFile(thread, "outer.star", "load('inner.star', 'x')\n", nil)
	text := errorText(err)
	for _, want := range []string{"inner.star", "outer.star", "inner", "boom"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
}

func TestSelectionErrorReportEscaping(t *testing.T) {
	problem := "no match in dir%20/<a>&`b`\nnext line"
	result := &RunResult{SelectionErrors: []string{problem}}
	var out strings.Builder
	if err := (&JUnitReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}
	var suites junitTestSuites
	if err := xml.Unmarshal([]byte(out.String()), &suites); err != nil {
		t.Fatal(err)
	}
	if suites.Tests != 1 || suites.Errors != 1 || len(suites.Suites) != 1 || len(suites.Suites[0].TestCases) != 1 {
		t.Fatalf("invalid suites: %+v", suites)
	}
	detail := suites.Suites[0].TestCases[0].Error
	if detail == nil || detail.Type != "SelectionError" || detail.Message != problem || detail.Content != problem {
		t.Fatalf("selection error = %+v", detail)
	}
	out.Reset()
	if err := (&GitHubReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "dir%2520/<a>&`b`%0Anext line") || strings.Contains(out.String(), "✓") {
		t.Errorf("GitHub summary: %s", out.String())
	}
	out.Reset()
	if err := (&MarkdownReporter{}).ReportSummary(&out, result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "- ``no match in dir%20/<a>&`b` next line``") {
		t.Errorf("Markdown summary: %s", out.String())
	}
}
