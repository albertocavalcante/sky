package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestEvaluate(t *testing.T) {
	allow := []AllowEntry{
		{File: "a/build/x", Engine: "cst", Oracle: oracleName, Reason: "r"},
		{File: "a/build/stale", Engine: "cst", Oracle: oracleName, Reason: "r"},
		{File: "a/build/gone", Engine: "cst", Oracle: oracleName, Reason: "r"},
	}
	results := []Result{
		{File: "a/build/x", Engine: "cst", Status: statusDiff},
		{File: "a/build/x", Engine: "buildtools", Status: statusMatch},
		{File: "a/build/stale", Engine: "cst", Status: statusMatch},
		{File: "a/build/new", Engine: "cst", Status: statusDiff},
		{File: "a/build/err", Engine: "buildtools", Status: statusError},
	}
	got := evaluate(results, allow)
	want := map[string]string{
		"a/build/err buildtools": "unexpected error",
		"a/build/gone cst":       "no such corpus file",
		"a/build/new cst":        "unexpected diff",
		"a/build/stale cst":      "stale allowlist entry: outputs now match",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d: %+v", len(got), len(want), got)
	}
	for _, p := range got {
		sub, ok := want[p.File+" "+p.Engine]
		if !ok || !strings.Contains(p.Message, sub) {
			t.Errorf("unexpected problem %+v", p)
		}
	}
}

func TestEvaluateCleanRun(t *testing.T) {
	allow := []AllowEntry{{File: "f", Engine: "cst", Oracle: oracleName, Reason: "r"}}
	results := []Result{
		{File: "f", Engine: "cst", Status: statusDiff},
		{File: "f", Engine: "buildtools", Status: statusMatch},
	}
	if got := evaluate(results, allow); len(got) != 0 {
		t.Fatalf("want no problems, got %+v", got)
	}
}

func TestLoadAllowlistValidation(t *testing.T) {
	tests := []struct {
		name, json, wantErr string
	}{
		{"ok", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#1"}]`, ""},
		{"missing reason", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":" "}]`, "needs file, engine and reason"},
		{"bad oracle", `[{"file":"f","engine":"cst","oracle":"other","reason":"r"}]`, "oracle must be"},
		{"bad engine", `[{"file":"f","engine":"x","oracle":"buildifier","reason":"r"}]`, "unknown engine"},
		{"duplicate", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r"},{"file":"f","engine":"cst","oracle":"buildifier","reason":"r"}]`, "duplicate"},
		{"unknown field", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","extra":1}]`, "unknown field"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "allowlist.json")
			writeFile(t, path, tt.json)
			_, err := loadAllowlist(path)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadCorpusRejectsBadLayout(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "bazel", "nonsense", "f.txt"), "x")
	if _, err := loadCorpus(root); err == nil || !strings.Contains(err.Error(), "unknown type directory") {
		t.Fatalf("error = %v, want unknown type directory", err)
	}
	root = t.TempDir()
	writeFile(t, filepath.Join(root, "f.txt"), "x")
	if _, err := loadCorpus(root); err == nil {
		t.Fatal("want error for a file outside <dialect>/<type>/")
	}
}

// TestRealMainWithFakeTools drives the whole harness with stand-in binaries:
// the oracle upper-cases its input, the fake skyfmt upper-cases except for the
// cst engine, which returns its input unchanged.
func TestRealMainWithFakeTools(t *testing.T) {
	dir := t.TempDir()
	oracle := filepath.Join(dir, "oracle")
	writeFile(t, oracle, "#!/bin/sh\ntr a-z A-Z\n")
	sky := filepath.Join(dir, "sky")
	writeFile(t, sky, "#!/bin/sh\ncase \"$1\" in -engine=cst) cat ;; *) tr a-z A-Z ;; esac\n")
	corpus := filepath.Join(dir, "corpus")
	writeFile(t, filepath.Join(corpus, "bazel", "build", "one.txt"), "abc\n")
	allow := filepath.Join(corpus, "allowlist.json")

	run := func(allowJSON string) (int, string) {
		writeFile(t, allow, allowJSON)
		var out, errb bytes.Buffer
		code := realMain([]string{"-skyfmt", sky, "-buildifier", oracle, "-corpus", corpus}, &out, &errb)
		return code, out.String() + errb.String()
	}

	if code, out := run(`[]`); code != exitMismatch || !strings.Contains(out, "unexpected diff") || !strings.Contains(out, "-ABC") {
		t.Fatalf("empty allowlist: code %d, output:\n%s", code, out)
	}
	entry := `[{"file":"bazel/build/one.txt","engine":"cst","oracle":"buildifier","reason":"fake"}]`
	if code, out := run(entry); code != 0 {
		t.Fatalf("allowlisted: code %d, output:\n%s", code, out)
	}
	// Once the cst fake agrees, the entry is stale and must fail.
	writeFile(t, sky, "#!/bin/sh\ntr a-z A-Z\n")
	if code, out := run(entry); code != exitMismatch || !strings.Contains(out, "stale allowlist entry") {
		t.Fatalf("stale entry: code %d, output:\n%s", code, out)
	}
	// An oracle failure is a usage error, not a mismatch.
	writeFile(t, oracle, "#!/bin/sh\nexit 3\n")
	if code, _ := run(`[]`); code != exitUsage {
		t.Fatalf("oracle failure: code %d, want %d", code, exitUsage)
	}
}
