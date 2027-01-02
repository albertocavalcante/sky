package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const goodHash = "0000000000000000000000000000000000000000000000000000000000000000"

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func entry(file string) AllowEntry {
	return AllowEntry{File: file, Engine: "cst", Oracle: oracleName, Reason: "r", Issue: "#1", OutputSHA256: goodHash}
}

func TestEvaluate(t *testing.T) {
	allow := []AllowEntry{entry("a/build/x"), entry("a/build/stale"), entry("a/build/gone")}
	results := []Result{
		{File: "a/build/x", Engine: "cst", Status: statusDiff, Hash: goodHash},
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
	results := []Result{
		{File: "f", Engine: "cst", Status: statusDiff, Hash: goodHash},
		{File: "f", Engine: "buildtools", Status: statusMatch},
	}
	if got := evaluate(results, []AllowEntry{entry("f")}); len(got) != 0 {
		t.Fatalf("want no problems, got %+v", got)
	}
}

func TestEvaluateChangedHashFails(t *testing.T) {
	other := strings.Repeat("a", 64)
	got := evaluate([]Result{{File: "f", Engine: "cst", Status: statusDiff, Hash: other}}, []AllowEntry{entry("f")})
	if len(got) != 1 || !strings.Contains(got[0].Message, "allowlisted output changed") || !strings.Contains(got[0].Message, other) {
		t.Fatalf("got %+v", got)
	}
}

func TestEvaluateAllowlistedErrorFails(t *testing.T) {
	got := evaluate([]Result{{File: "f", Engine: "cst", Status: statusError, Detail: "panic"}}, []AllowEntry{entry("f")})
	if len(got) != 1 || !strings.Contains(got[0].Message, "now errors") {
		t.Fatalf("got %+v", got)
	}
}

func TestLoadAllowlistValidation(t *testing.T) {
	h := goodHash
	tests := []struct {
		name, json, wantErr string
	}{
		{"ok", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#1","output_sha256":"` + h + `"}]`, ""},
		{"empty list", `[]`, ""},
		{"issue list", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#148, #152","output_sha256":"` + h + `"}]`, ""},
		{"missing reason", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":" ","issue":"#1","output_sha256":"` + h + `"}]`, "needs file, engine and reason"},
		{"missing issue", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","output_sha256":"` + h + `"}]`, "issue"},
		{"bad issue", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"148","output_sha256":"` + h + `"}]`, "must look like"},
		{"missing hash", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#1"}]`, "must be a SHA-256 digest"},
		{"bad hash", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#1","output_sha256":"xyz"}]`, "must be a SHA-256 digest"},
		{"bad oracle", `[{"file":"f","engine":"cst","oracle":"other","reason":"r","issue":"#1","output_sha256":"` + h + `"}]`, "oracle must be"},
		{"bad engine", `[{"file":"f","engine":"x","oracle":"buildifier","reason":"r","issue":"#1","output_sha256":"` + h + `"}]`, "unknown engine"},
		{"duplicate", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#1","output_sha256":"` + h + `"},{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#1","output_sha256":"` + h + `"}]`, "duplicate"},
		{"unknown field", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#1","output_sha256":"` + h + `","extra":1}]`, "unknown field"},
		{"pending rejected in a normal run", `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#1","output_sha256":"pending"}]`, "must be a SHA-256 digest"},
		{"trailing garbage", `[] garbage`, "unexpected data after"},
		{"second value", `[] []`, "unexpected data after"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "allowlist.json")
			writeFile(t, path, tt.json)
			_, err := loadAllowlist(path, false)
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
	root = t.TempDir()
	writeFile(t, filepath.Join(root, "bazell", "build", "f.txt"), "x")
	if _, err := loadCorpus(root); err == nil || !strings.Contains(err.Error(), "unknown dialect") {
		t.Fatalf("error = %v, want unknown dialect", err)
	}
}

func TestBuckOracleUsesItsOwnCorpusAndInvocation(t *testing.T) {
	requireShellScripts(t)
	root := t.TempDir()
	corpus := filepath.Join(root, "corpus")
	writeFile(t, filepath.Join(corpus, "bazel", "build", "a.txt"), "other\n")
	writeFile(t, filepath.Join(corpus, "buck2", "build", "b.txt"), "x=1\n")
	writeFile(t, filepath.Join(corpus, "starlark", "star", "c.txt"), "plain\n")
	oracle, sky := filepath.Join(root, "oracle"), filepath.Join(root, "sky")
	writeFile(t, oracle, "#!/bin/sh\n[ \"$1\" = --config ] && [ \"$3\" = stdin ] && [ \"$4\" = --path ] && [ \"$5\" = BUCK ] || exit 9\ncat\n")
	writeFile(t, sky, "#!/bin/sh\n[ \"$(basename \"$2\")\" = BUCK ] || exit 8\ncat \"$2\"\n")
	config := filepath.Join(root, "config.json")
	writeFile(t, config, "{}")
	files, err := loadCorpusFor(corpus, "buck2")
	if err != nil || len(files) != 1 || files[0].rel != "buck2/build/b.txt" {
		t.Fatalf("files=%v err=%v", files, err)
	}
	results, err := compareBuck(context.Background(), files, sky, oracle, config)
	if err != nil || len(results) != 2 || results[0].Status != statusMatch || results[1].Status != statusMatch {
		t.Fatalf("results=%+v err=%v", results, err)
	}
}

func TestAllowlistRequiresSelectedOracle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allow.json")
	writeFile(t, path, `[{"file":"buck2/build/x","engine":"cst","oracle":"starlark_fmt","reason":"example","issue":"#140","output_sha256":"`+goodHash+`"}]`)
	if _, err := loadAllowlistFor(path, false, "starlark_fmt"); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAllowlistFor(path, false, "buildifier"); err == nil {
		t.Fatal("accepted another oracle's entry")
	}
}

// fakeEnv sets up stand-in binaries: the oracle upper-cases its input, the
// fake skyfmt upper-cases except for the cst engine, which returns its input
// unchanged.
type fakeEnv struct {
	t                  *testing.T
	oracle, sky, allow string
	corpus             string
}

func requireShellScripts(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture executables use POSIX shebang scripts; exercised on Unix CI")
	}
}

func newFakeEnv(t *testing.T) *fakeEnv {
	t.Helper()
	requireShellScripts(t)
	dir := t.TempDir()
	e := &fakeEnv{t: t, oracle: filepath.Join(dir, "oracle"), sky: filepath.Join(dir, "sky"), corpus: filepath.Join(dir, "corpus")}
	writeFile(t, e.oracle, "#!/bin/sh\ntr a-z A-Z\n")
	writeFile(t, e.sky, "#!/bin/sh\ncase \"$1\" in -engine=cst) cat ;; *) tr a-z A-Z ;; esac\n")
	writeFile(t, filepath.Join(e.corpus, "bazel", "build", "one.txt"), "abc\n")
	e.allow = filepath.Join(e.corpus, "allowlist.json")
	return e
}

func (e *fakeEnv) run(allowJSON string, extra ...string) (int, string) {
	e.t.Helper()
	writeFile(e.t, e.allow, allowJSON)
	var out, errb bytes.Buffer
	args := append([]string{"-skyfmt", e.sky, "-buildifier", e.oracle, "-corpus", e.corpus}, extra...)
	code := realMain(args, &out, &errb)
	return code, out.String() + errb.String()
}

func allowJSON(hash string) string {
	return `[{"file":"bazel/build/one.txt","engine":"cst","oracle":"buildifier","reason":"fake","issue":"#1","output_sha256":"` + hash + `"}]`
}

func TestRealMainWithFakeTools(t *testing.T) {
	e := newFakeEnv(t)
	cstHash := hashOf("abc\n")

	if code, out := e.run(`[]`); code != exitMismatch || !strings.Contains(out, "unexpected diff") || !strings.Contains(out, "-ABC") {
		t.Fatalf("empty allowlist: code %d, output:\n%s", code, out)
	}
	if code, out := e.run(allowJSON(cstHash)); code != 0 {
		t.Fatalf("allowlisted: code %d, output:\n%s", code, out)
	}
	// The cst engine now produces different output: the pinned hash no longer
	// matches, even though the pair still "differs".
	writeFile(t, e.sky, "#!/bin/sh\ncase \"$1\" in -engine=cst) echo garbled ;; *) tr a-z A-Z ;; esac\n")
	if code, out := e.run(allowJSON(cstHash)); code != exitMismatch || !strings.Contains(out, "allowlisted output changed") {
		t.Fatalf("changed output: code %d, output:\n%s", code, out)
	}
	// An engine that prints nothing is an error, not an allowed difference.
	writeFile(t, e.sky, "#!/bin/sh\ncase \"$1\" in -engine=cst) : ;; *) tr a-z A-Z ;; esac\n")
	if code, out := e.run(allowJSON(cstHash)); code != exitMismatch || !strings.Contains(out, "empty output") {
		t.Fatalf("empty output: code %d, output:\n%s", code, out)
	}
	// Output the oracle cannot parse is an error too.
	writeFile(t, e.oracle, "#!/bin/sh\ninput=$(cat)\ncase \"$input\" in *BAD*) echo syntax >&2; exit 4 ;; esac\nprintf '%s\\n' \"$input\" | tr a-z A-Z\n")
	writeFile(t, e.sky, "#!/bin/sh\ncase \"$1\" in -engine=cst) echo BAD ;; *) tr a-z A-Z ;; esac\n")
	if code, out := e.run(allowJSON(cstHash)); code != exitMismatch || !strings.Contains(out, "does not re-parse") {
		t.Fatalf("unparseable output: code %d, output:\n%s", code, out)
	}
	writeFile(t, e.oracle, "#!/bin/sh\ntr a-z A-Z\n")
	// Once the cst fake agrees, the entry is stale and must fail.
	writeFile(t, e.sky, "#!/bin/sh\ntr a-z A-Z\n")
	if code, out := e.run(allowJSON(cstHash)); code != exitMismatch || !strings.Contains(out, "stale allowlist entry") {
		t.Fatalf("stale entry: code %d, output:\n%s", code, out)
	}
	// A skyfmt crash is never an allowed difference, even for an allowlisted pair.
	writeFile(t, e.sky, "#!/bin/sh\necho boom >&2\nexit 7\n")
	if code, out := e.run(allowJSON(cstHash)); code != exitMismatch || !strings.Contains(out, "allowlisted pair now errors") || !strings.Contains(out, "boom") {
		t.Fatalf("crash with allowlisted entry: code %d, output:\n%s", code, out)
	}
	if code, out := e.run(`[]`); code != exitMismatch || !strings.Contains(out, "unexpected error") || !strings.Contains(out, "0 allowed mismatch, 1 unexpected") {
		t.Fatalf("crash: code %d, output:\n%s", code, out)
	}
	// An oracle failure is a usage error, not a mismatch.
	writeFile(t, e.oracle, "#!/bin/sh\nexit 3\n")
	if code, _ := e.run(`[]`); code != exitUsage {
		t.Fatalf("oracle failure: code %d, want %d", code, exitUsage)
	}
}

func TestUpdateRepinsHashes(t *testing.T) {
	e := newFakeEnv(t)
	stale := strings.Repeat("b", 64)
	// Wrong pinned hash fails...
	if code, _ := e.run(allowJSON(stale)); code != exitMismatch {
		t.Fatalf("code %d, want %d", code, exitMismatch)
	}
	// ...-update re-pins it and the run passes, keeping reason and issue.
	if code, out := e.run(allowJSON(stale), "-update"); code != 0 || !strings.Contains(out, "re-pinned 1") {
		t.Fatalf("update: code %d, output:\n%s", code, out)
	}
	data, err := os.ReadFile(e.allow)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{hashOf("abc\n"), `"reason": "fake"`, `"issue": "#1"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("allowlist after update lacks %q:\n%s", want, data)
		}
	}
	if _, err := loadAllowlist(e.allow, false); err != nil {
		t.Fatalf("updated allowlist does not load: %v", err)
	}
	// A second plain run is clean and -update with nothing to do changes nothing.
	if code, out := e.run(string(data)); code != 0 {
		t.Fatalf("after update: code %d, output:\n%s", code, out)
	}
	// -update never hides an unexpected difference or an error.
	if code, _ := e.run(`[]`, "-update"); code != exitMismatch {
		t.Fatalf("update with empty allowlist: code %d, want %d", code, exitMismatch)
	}
}

func TestRunTimeout(t *testing.T) {
	requireShellScripts(t)
	old := commandTimeout
	commandTimeout = time.Second
	t.Cleanup(func() { commandTimeout = old })
	script := filepath.Join(t.TempDir(), "slow")
	writeFile(t, script, "#!/bin/sh\nexec sleep 30\n")
	start := time.Now()
	_, err := run(context.Background(), script, nil, nil)
	if !errors.Is(err, errTimeout) || !strings.Contains(err.Error(), "timed out after") {
		t.Fatalf("error = %v, want timed out", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("run did not stop at the timeout")
	}
}

func TestHungToolAbortsWholeRun(t *testing.T) {
	old := commandTimeout
	commandTimeout = 3 * time.Second
	t.Cleanup(func() { commandTimeout = old })
	e := newFakeEnv(t)
	for _, n := range []string{"two", "three", "four"} {
		writeFile(t, filepath.Join(e.corpus, "bazel", "build", n+".txt"), "x\n")
	}
	writeFile(t, e.sky, "#!/bin/sh\nexec sleep 30\n")
	start := time.Now()
	code, out := e.run(`[]`)
	if code != exitUsage || !strings.Contains(out, "aborting: bazel/build/four.txt [buildtools]") || !strings.Contains(out, "timed out") {
		t.Fatalf("code %d, output:\n%s", code, out)
	}
	// Four files x two engines would take 8 timeouts if the run did not abort.
	if time.Since(start) > 10*time.Second {
		t.Fatalf("run took %s; it should abort on the first timeout", time.Since(start))
	}
}

func TestTotalDeadline(t *testing.T) {
	old := totalTimeout
	t.Cleanup(func() { totalTimeout = old })
	e := newFakeEnv(t)
	writeFile(t, e.sky, "#!/bin/sh\nexec sleep 30\n")
	start := time.Now()
	code, out := e.run(`[]`, "-timeout", "1s")
	if code != exitUsage || !strings.Contains(out, "total deadline") {
		t.Fatalf("code %d, output:\n%s", code, out)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("run ignored the total deadline")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestReportPropagatesWriteError(t *testing.T) {
	if err := report(failWriter{}, nil, nil, nil, nil); err == nil {
		t.Fatal("want the write error")
	}
}

func TestRealMainUsageErrors(t *testing.T) {
	var out, errb bytes.Buffer
	if code := realMain(nil, &out, &errb); code != exitUsage {
		t.Fatalf("no flags: code %d", code)
	}
	errb.Reset()
	code := realMain([]string{"-skyfmt", "x", "-buildifier", "y", "-corpus", t.TempDir()}, &out, &errb)
	if code != exitUsage {
		t.Fatalf("empty corpus: code %d, stderr %q", code, errb.String())
	}
}

func TestLoadAllowlistPendingOnlyForUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	entry := func(h string) string {
		return `[{"file":"f","engine":"cst","oracle":"buildifier","reason":"r","issue":"#1","output_sha256":"` + h + `"}]`
	}
	writeFile(t, path, entry(pendingHash))
	if _, err := loadAllowlist(path, true); err != nil {
		t.Fatalf("update run must accept the placeholder: %v", err)
	}
	if _, err := loadAllowlist(path, false); err == nil {
		t.Fatal("a normal run must reject the placeholder")
	}
	writeFile(t, path, entry("junk"))
	if _, err := loadAllowlist(path, true); err == nil {
		t.Fatal("update runs accept only the placeholder, not arbitrary text")
	}
}

// TestDocumentedAddEntryFlow follows the docs: add an entry with the
// placeholder hash, see a normal run refuse it, pin it with -update-file.
func TestDocumentedAddEntryFlow(t *testing.T) {
	e := newFakeEnv(t)
	pending := allowJSON(pendingHash)
	if code, out := e.run(pending); code != exitUsage || !strings.Contains(out, "must be a SHA-256 digest") {
		t.Fatalf("normal run with placeholder: code %d, output:\n%s", code, out)
	}
	if code, out := e.run(pending, "-update-file", "bazel/build/one.txt"); code != 0 || !strings.Contains(out, "re-pinned 1") {
		t.Fatalf("-update-file: code %d, output:\n%s", code, out)
	}
	data, err := os.ReadFile(e.allow)
	if err != nil || !strings.Contains(string(data), hashOf("abc\n")) || strings.Contains(string(data), pendingHash) {
		t.Fatalf("allowlist not pinned (err %v):\n%s", err, data)
	}
	if code, out := e.run(string(data)); code != 0 {
		t.Fatalf("normal run after pinning: code %d, output:\n%s", code, out)
	}
}

func TestUpdateFileRepinsOnlyThatEntry(t *testing.T) {
	e := newFakeEnv(t)
	writeFile(t, filepath.Join(e.corpus, "bazel", "build", "two.txt"), "def\n")
	stale := strings.Repeat("c", 64)
	two := func(a, b string) string {
		return `[{"file":"bazel/build/one.txt","engine":"cst","oracle":"buildifier","reason":"fake","issue":"#1","output_sha256":"` + a + `"},` +
			`{"file":"bazel/build/two.txt","engine":"cst","oracle":"buildifier","reason":"fake","issue":"#1","output_sha256":"` + b + `"}]`
	}
	// Both pins are wrong; re-pin only one.
	code, out := e.run(two(stale, stale), "-update-file", "bazel/build/one.txt")
	if code != exitMismatch || !strings.Contains(out, "re-pinned 1") || !strings.Contains(out, "bazel/build/two.txt [cst]: allowlisted output changed") {
		t.Fatalf("code %d, output:\n%s", code, out)
	}
	data, err := os.ReadFile(e.allow)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), hashOf("abc\n")) || strings.Contains(string(data), hashOf("def\n")) || !strings.Contains(string(data), stale) {
		t.Fatalf("only one.txt should be re-pinned:\n%s", data)
	}
}

func TestUpdateFileErrors(t *testing.T) {
	e := newFakeEnv(t)
	if code, out := e.run(allowJSON(goodHash), "-update-file", "bazel/build/missing.txt"); code != exitUsage || !strings.Contains(out, "no allowlist entry") {
		t.Fatalf("unknown path: code %d, output:\n%s", code, out)
	}
	if code, out := e.run(allowJSON(goodHash), "-update", "-update-file", "bazel/build/one.txt"); code != exitUsage || !strings.Contains(out, "mutually exclusive") {
		t.Fatalf("both flags: code %d, output:\n%s", code, out)
	}
}
