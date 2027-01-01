package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestEmptyJSONArrays(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := run([]string{"-json", t.TempDir()}, &out, &stderr); code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr.String())
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"findings", "errors"} {
		if got := string(payload[name]); got != "[]" {
			t.Errorf("%s = %s, want []", name, got)
		}
	}
}

func TestOperationalErrors(t *testing.T) {
	var out, stderr bytes.Buffer
	missing := filepath.Join(t.TempDir(), "missing.star")
	if code := run([]string{"-json", missing}, &out, &stderr); code != 2 {
		t.Errorf("missing file exit = %d, want 2; output=%s", code, out.String())
	}
	var result struct {
		Findings []json.RawMessage `json:"findings"`
		Errors   []string          `json:"errors"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Findings) != 0 || len(result.Errors) != 1 || strings.Contains(result.Errors[0], "--wasi-workspace") {
		t.Errorf("missing file result = %+v", result)
	}
}

func TestWorkspaceErrorHint(t *testing.T) {
	badFD := &os.PathError{Op: "stat", Path: "/workspace/a.star", Err: syscall.EBADF}
	for _, tc := range []struct {
		goos, path string
		err        error
		wantHint   bool
	}{
		{"wasip1", "/workspace/a.star", badFD, true},
		{"darwin", "/workspace/a.star", badFD, false},
		{"wasip1", "/workspace/a.star", os.ErrNotExist, false},
		{"wasip1", "/workspace-other/a.star", badFD, false},
		{"wasip1", "/workspace/../other/a.star", badFD, false},
		{"wasip1", "/workspace", badFD, true},
	} {
		got := inputError(tc.goos, tc.path, tc.err)
		if strings.Contains(got, "--wasi-workspace") != tc.wantHint {
			t.Errorf("inputError(%q, %q, %v) = %q", tc.goos, tc.path, tc.err, got)
		}
	}
}

func TestResultStates(t *testing.T) {
	t.Setenv("SKY_OUTPUT_FORMAT", "")
	dir := t.TempDir()
	clean := filepath.Join(dir, "clean.star")
	finding := filepath.Join(dir, "finding.star")
	missing := filepath.Join(dir, "missing.star")
	for path, content := range map[string]string{clean: "x = 1\n", finding: "print(\"hello\")\n"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name                   string
		paths                  []string
		code, findings, errors int
	}{
		{"clean", []string{clean}, 0, 0, 0},
		{"finding", []string{finding}, 1, 1, 0},
		{"missing", []string{missing}, 2, 0, 1},
		{"partial", []string{finding, missing}, 2, 1, 1},
	} {
		for _, jsonOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/json=%t", tc.name, jsonOutput), func(t *testing.T) {
				var out, stderr bytes.Buffer
				args := append([]string{}, tc.paths...)
				if jsonOutput {
					args = append([]string{"-json"}, args...)
				}
				if code := run(args, &out, &stderr); code != tc.code {
					t.Errorf("exit=%d, want %d: %s", code, tc.code, out.String())
				}
				if jsonOutput {
					var result struct {
						Findings []json.RawMessage `json:"findings"`
						Errors   []string          `json:"errors"`
					}
					if err := json.Unmarshal(out.Bytes(), &result); err != nil {
						t.Fatal(err)
					}
					if len(result.Findings) != tc.findings || len(result.Errors) != tc.errors {
						t.Errorf("result=%+v", result)
					}
				} else {
					if strings.Contains(out.String(), "Errors:") != (tc.errors > 0) || strings.Contains(out.String(), "no-print") != (tc.findings > 0) || strings.Contains(out.String(), "No issues found") != (tc.code == 0) {
						t.Errorf("output=%q", out.String())
					}
				}
			})
		}
	}
}
