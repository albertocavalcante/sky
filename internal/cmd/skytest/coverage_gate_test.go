package skytest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/ci"
	"github.com/albertocavalcante/sky/internal/cmd/skycov"
	"github.com/albertocavalcante/sky/internal/starlark/coverage"
	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

// gateFixture writes a test file with an uncovered branch and a config that
// sets coverage.fail_under, returning the arguments for RunWithIO.
func gateFixture(t *testing.T, failUnder string) []string {
	t.Helper()
	dir := t.TempDir()
	// The compiled but uncalled function contributes uncovered statements.
	src := "def unused():\n    a = len(\"a\")\n    b = len(\"b\")\n    return a + b\n\ndef test_a():\n    assert.eq(len(\"a\"), 1)\n"
	file := filepath.Join(dir, "test_a.star")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "sky.toml")
	if err := os.WriteFile(cfg, []byte("[test.coverage]\nfail_under = "+failUnder+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return []string{"--config", cfg, "--coverage", "--coverprofile=" + filepath.Join(dir, "cov.json"), file}
}

func TestRun_FailUnderMetPasses(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), gateFixture(t, "1"), nil, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want 0\nstderr: %s", code, stderr.String())
	}
}

// The fixture measures 3 of 6 lines (50%): the gate must decide the exit code
// of a real coverage run, not just of checkCoverageThreshold.
func TestRun_FailUnderBelowThresholdExits1(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), gateFixture(t, "80"), nil, &stdout, &stderr)
	if code != exitFailed {
		t.Fatalf("exit = %d, want %d\nstderr: %s", code, exitFailed, stderr.String())
	}
	if !strings.Contains(stderr.String(), "below threshold") {
		t.Errorf("stderr = %q, want a below-threshold diagnostic", stderr.String())
	}
}

// sizedGateFixture is like gateFixture but measures exactly total lines of
// which covered are hit: unused() holds the uncovered call lines, test_a the
// covered ones (plus the two def lines and one assert). The uncalled
// function's return is also a measured, uncovered statement.
func sizedGateFixture(t *testing.T, failUnder string, covered, total int) []string {
	t.Helper()
	var src strings.Builder
	src.WriteString("def unused():\n")
	for i := 0; i < total-covered-1; i++ {
		src.WriteString("    a" + strconv.Itoa(i) + " = len(\"a\")\n")
	}
	src.WriteString("    return 1\n\ndef test_a():\n")
	for i := 0; i < covered-3; i++ {
		src.WriteString("    b" + strconv.Itoa(i) + " = len(\"b\")\n")
	}
	src.WriteString("    assert.eq(len(\"a\"), 1)\n")
	dir := t.TempDir()
	file := filepath.Join(dir, "test_a.star")
	if err := os.WriteFile(file, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "sky.toml")
	if err := os.WriteFile(cfg, []byte("[test.coverage]\nfail_under = "+failUnder+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return []string{"--config", cfg, "--coverage", "--coverprofile=" + filepath.Join(dir, "cov.json"), file}
}

func assertGateFixtureCounts(t *testing.T, args []string, covered, total int) {
	t.Helper()
	path := strings.TrimPrefix(args[3], "--coverprofile=")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading coverage profile: %v", err)
	}
	report, err := coverage.DecodeJSON(data)
	if err != nil {
		t.Fatalf("decoding coverage profile: %v", err)
	}
	report.Compute()
	if report.CoveredLines != covered || report.TotalLines != total {
		t.Fatalf("coverage fixture measured %d/%d lines; want %d/%d", report.CoveredLines, report.TotalLines, covered, total)
	}
}

// 64.4*250 is 16100.000000000002 in float64, so a float product comparison
// fails 161 of 250 lines (exactly 64.4%) at fail_under = 64.4.
func TestRun_FailUnderEqualToCoveragePasses(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := sizedGateFixture(t, "64.4", 161, 250)
	code := RunWithIO(context.Background(), args, nil, &stdout, &stderr)
	assertGateFixtureCounts(t, args, 161, 250)
	if code != exitOK {
		t.Fatalf("exit = %d, want 0 (161 of 250 lines = 64.4%%, threshold 64.4)\nstderr: %s", code, stderr.String())
	}
}

// Guard, not proof: 160 of 250 (64%) also failed under the old float
// comparison. TestRun_FailUnderEqualToCoveragePasses (161 of 250) is the case
// that proves the exact comparison.
func TestRun_FailUnderOneLineShortStillFails_Guard(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := sizedGateFixture(t, "64.4", 160, 250)
	code := RunWithIO(context.Background(), args, nil, &stdout, &stderr)
	assertGateFixtureCounts(t, args, 160, 250)
	if code != exitFailed {
		t.Fatalf("exit = %d, want %d (160 of 250 lines = 64%%, threshold 64.4)\nstderr: %s", code, exitFailed, stderr.String())
	}
}

// --watch never reaches the gate, so combining it with an enforced threshold
// must be refused instead of silently exiting 0.
func TestRun_FailUnderWithWatchIsRejected(t *testing.T) {
	args := append([]string{"--watch"}, gateFixture(t, "80")...)
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), args, nil, &stdout, &stderr)
	if code != exitError {
		t.Fatalf("exit = %d, want %d\nstderr: %s", code, exitError, stderr.String())
	}
	if !strings.Contains(stderr.String(), "--watch") || !strings.Contains(stderr.String(), "fail_under") {
		t.Errorf("stderr = %q, want a message naming --watch and fail_under", stderr.String())
	}
}

func TestRun_FailUnderWithoutCoverageWarns(t *testing.T) {
	args := gateFixture(t, "80")
	// Drop "--coverage" and "--coverprofile=..." (indexes 2 and 3).
	args = append(args[:2:2], args[4:]...)
	var stdout, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), args, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit = %d, want 0\nstderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "not enforced") {
		t.Errorf("expected a warning that fail_under is not enforced, got %q", stderr.String())
	}
}

func TestRun_FailUnderInvalidIsRejected(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test_a.star")
	if err := os.WriteFile(file, []byte("def test_a():\n    pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "sky.toml")
	if err := os.WriteFile(cfg, []byte("[test.coverage]\nfail_under = nan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--config", cfg, file}, nil, &stdout, &stderr); code != exitError {
		t.Fatalf("exit = %d, want %d\nstderr: %s", code, exitError, stderr.String())
	}
}

func TestCheckCoverageThreshold(t *testing.T) {
	tests := []struct {
		name      string
		report    *coverage.Report
		threshold float64
		want      int
		msg       string
	}{
		{"below", &coverage.Report{TotalLines: 10, CoveredLines: 7}, 80, exitFailed, "below threshold"},
		{"equal passes", &coverage.Report{TotalLines: 10, CoveredLines: 8}, 80, exitOK, ""},
		// Proving cases: the float comparison wrongly failed these equalities.
		// 57/100*100 is 56.99999999999999 in float64; exact equality passes.
		{"exact equality 57 of 100", &coverage.Report{TotalLines: 100, CoveredLines: 57}, 57, exitOK, ""},
		{"exact equality 161 of 250 at 64.4", &coverage.Report{TotalLines: 250, CoveredLines: 161}, 64.4, exitOK, ""},
		{"guard: 160 of 250 at 64.4 (old code also failed)", &coverage.Report{TotalLines: 250, CoveredLines: 160}, 64.4, exitFailed, "below threshold"},
		{"one line short", &coverage.Report{TotalLines: 100, CoveredLines: 56}, 57, exitFailed, "below threshold"},
		{"above passes", &coverage.Report{TotalLines: 10, CoveredLines: 10}, 80, exitOK, ""},
		// Like sky-ci, zero measured lines is "unavailable", never 100%.
		{"zero lines", &coverage.Report{}, 80, exitError, "coverage unavailable"},
		{"nil report", nil, 80, exitError, "coverage unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if got := checkCoverageThreshold(tt.report, tt.threshold, true, &stderr); got != tt.want {
				t.Errorf("exit = %d, want %d (stderr %q)", got, tt.want, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.msg) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.msg)
			}
		})
	}
}

func TestCheckCoverageThresholdDisabledWarns(t *testing.T) {
	var stderr bytes.Buffer
	if code := checkCoverageThreshold(&coverage.Report{TotalLines: 1}, 80, false, &stderr); code != exitOK {
		t.Errorf("exit = %d, want 0", code)
	}
	if !strings.Contains(stderr.String(), "not enforced") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestRun_CoverprofileDirectoryIsRefused(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test_a.star")
	if err := os.WriteFile(file, []byte("def test_a():\n    pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "covdir")
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--coverage", "--coverprofile=" + out, file}, nil, &stdout, &stderr)
	if code != exitError {
		t.Errorf("exit = %d, want %d\nstderr: %s", code, exitError, stderr.String())
	}
	if fi, err := os.Stat(out); err != nil || !fi.IsDir() {
		t.Errorf("directory %s must be kept, got %v (err %v)", out, fi, err)
	}
}

func TestCoverageJSONVersionsAreReadable(t *testing.T) {
	opts := tester.DefaultOptions()
	opts.Coverage = true
	runner := tester.New(opts)
	if _, err := runner.RunFile("a.star", []byte("def test_a(): assert.eq(1, 1)\n")); err != nil {
		t.Fatal(err)
	}
	for _, version := range []int{1, 2} {
		out := filepath.Join(t.TempDir(), "coverage.json")
		if err := writeCoverageReportVersion(runner, out, 0600, true, &bytes.Buffer{}, version); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		var envelope struct {
			Version int             `json:"schema_version"`
			Files   json.RawMessage `json:"files"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil {
			t.Fatal(err)
		}
		if version == 1 && (envelope.Version != 0 || len(envelope.Files) == 0 || envelope.Files[0] != '{') {
			t.Fatalf("legacy: %s", data)
		}
		if version == 2 && (envelope.Version != 2 || len(envelope.Files) == 0 || envelope.Files[0] != '[') {
			t.Fatalf("v2: %s", data)
		}
		if _, err := coverage.DecodeJSON(data); err != nil {
			t.Fatalf("decode %d: %v", version, err)
		}
	}
}

func TestRunShowsNestedLoadTraceback(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test_main.star")
	if err := os.WriteFile(file, []byte("load('inner.star', 'x')\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inner.star"), []byte("def broken():\n    fail('boom')\nbroken()\n"), 0644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "test_other.star")
	if err := os.WriteFile(other, []byte("def test_ok(): pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, workers := range []string{"1", "2"} {
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), []string{"-j", workers, file, other}, nil, &stdout, &stderr); code == exitOK {
			t.Fatalf("workers=%s: succeeded", workers)
		}
		for _, want := range []string{"Traceback", "inner.star", "broken", "boom"} {
			if !strings.Contains(stderr.String(), want) {
				t.Errorf("workers=%s: missing %q in %s", workers, want, &stderr)
			}
		}
	}
}

func TestWatchCoveragePreservesExistingReport(t *testing.T) {
	dir := t.TempDir()
	testFile := filepath.Join(dir, "test_a.star")
	report := filepath.Join(dir, "coverage.json")
	if err := os.WriteFile(testFile, []byte("def test_a():\n    pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(report, []byte("previous report"), 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	var out, stderr bytes.Buffer
	go func() {
		done <- RunWithIO(ctx, []string{"--watch", "--coverage", "--coverprofile=" + report, testFile}, nil, &out, &stderr)
	}()
	select {
	case code := <-done:
		if code != exitError || !strings.Contains(stderr.String(), "coverage") {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("watch with coverage did not reject unsupported combination")
	}
	data, err := os.ReadFile(report)
	if err != nil || string(data) != "previous report" {
		t.Fatalf("report=%q err=%v", data, err)
	}
}

func TestWatchHonorsCancelledContext(t *testing.T) {
	dir := t.TempDir()
	testFile := filepath.Join(dir, "test_a.star")
	if err := os.WriteFile(testFile, []byte("def test_a():\n    pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan int, 1)
	go func() { done <- RunWithIO(ctx, []string{"--watch", testFile}, nil, io.Discard, io.Discard) }()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("code=%d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watch did not stop on context cancellation")
	}
}

func TestCoverageDefaultAndLegacyProfilesWorkAcrossTools(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flags   []string
		version int
		shape   byte
	}{
		{"default", nil, 2, '['},
		{"legacy", []string{"--coverage-json-version=1"}, 0, '{'},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file, profile := filepath.Join(dir, "a_test.star"), filepath.Join(dir, "coverage.json")
			if err := os.WriteFile(file, []byte("def test_a():\n    assert.eq(len(\"a\"), 1)\n"), 0644); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"--json", "--coverage", "--coverprofile=" + profile}, tc.flags...)
			args = append(args, file)
			var result, stderr bytes.Buffer
			if code := RunWithIO(context.Background(), args, nil, &result, &stderr); code != 0 {
				t.Fatalf("skytest=%d stderr=%s", code, stderr.String())
			}
			data, err := os.ReadFile(profile)
			if err != nil {
				t.Fatal(err)
			}
			var envelope struct {
				Version int             `json:"schema_version"`
				Files   json.RawMessage `json:"files"`
			}
			if err := json.Unmarshal(data, &envelope); err != nil || envelope.Version != tc.version || len(envelope.Files) == 0 || envelope.Files[0] != tc.shape {
				t.Fatalf("profile=%s err=%v", data, err)
			}
			var out, errOut bytes.Buffer
			if code := skycov.RunWithIO(context.Background(), []string{profile}, nil, &out, &errOut); code != 0 {
				t.Fatalf("skycov=%d stderr=%s", code, errOut.String())
			}
			out.Reset()
			errOut.Reset()
			if code := ci.Run([]string{"--system=generic", "--coverage-threshold=1", "--coverage-file=" + profile}, bytes.NewReader(result.Bytes()), &out, &errOut); code != 0 {
				t.Fatalf("sky-ci=%d stdout=%s stderr=%s", code, out.String(), errOut.String())
			}
		})
	}
}

func TestInvalidSelectionReportsAndCoverage(t *testing.T) {
	dir, file := writeSelectionFile(t)
	profile := filepath.Join(dir, "coverage.json")
	for _, selected := range [][]string{{file + "::missing"}, {file + "::test_one", file + "::missing"}} {
		if code, _, stderr := runSkytest(t, "-coverage", "-coverprofile", profile, file); code != exitOK {
			t.Fatal(code, stderr)
		}
		args := append([]string{"-json", "-coverage", "-coverprofile", profile}, selected...)
		code, report, stderr := runSkytest(t, args...)
		if code != exitError || !strings.Contains(stderr, "missing") {
			t.Fatalf("exit=%d stderr=%s", code, stderr)
		}
		var got struct {
			Passed, Failed, Total int
			Errors                []string `json:"selection_errors"`
		}
		if err := json.Unmarshal([]byte(report), &got); err != nil {
			t.Fatal(err)
		}
		if got.Passed != len(selected)-1 || got.Failed != 1 || got.Total != len(selected) {
			t.Errorf("invalid counts: %+v", got)
		}
		if len(got.Errors) != 1 || !strings.Contains(got.Errors[0], "missing") {
			t.Errorf("selection errors: %v", got.Errors)
		}
		if _, err := os.Stat(profile); !os.IsNotExist(err) {
			t.Errorf("invalid selection left coverage at %s (stat: %v)", profile, err)
		}
		var out, errOut bytes.Buffer
		if code := ci.Run([]string{"--system=generic", "--coverage-threshold=0"}, strings.NewReader(report), &out, &errOut); code != exitError || !strings.Contains(errOut.String(), "missing") {
			t.Errorf("sky ci exit=%d stdout=%s stderr=%s", code, &out, &errOut)
		}
	}
}

func TestInvalidSelectionReportFormats(t *testing.T) {
	_, file := writeSelectionFile(t)
	for _, tc := range []struct{ flag, want string }{
		{"-junit", `errors="1"`},
		{"-markdown", "Selection errors"},
		{"-github", "::error"},
	} {
		code, report, _ := runSkytest(t, tc.flag, file+"::test_one", file+"::missing")
		if code != exitError || !strings.Contains(report, tc.want) || !strings.Contains(report, "missing") {
			t.Errorf("%s exit=%d report=%s", tc.flag, code, report)
		}
	}
}

func TestCoverageWithFailedAssertionAndSelection(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "fail_test.star")
	if err := os.WriteFile(file, []byte("def test_bad():\n    assert.eq(1, 2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(dir, "coverage.json")
	args := []string{"-json", "-coverage", "-coverprofile", profile, file + "::test_bad"}
	if code, _, stderr := runSkytest(t, args...); code != exitFailed {
		t.Fatalf("failed assertion: exit=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(profile); err != nil {
		t.Fatalf("missing failed test coverage: %v", err)
	}
	code, report, stderr := runSkytest(t, append(args, file+"::missing")...)
	if code != exitFailed || !strings.Contains(report, "missing") || !strings.Contains(report, "test_bad") {
		t.Fatalf("mixed failure: exit=%d report=%s stderr=%s", code, report, stderr)
	}
	var out, errOut bytes.Buffer
	if code := ci.Run([]string{"--system=generic"}, strings.NewReader(report), &out, &errOut); code != exitFailed || !strings.Contains(errOut.String(), "missing") || !strings.Contains(out.String(), "test_bad") {
		t.Errorf("sky ci exit=%d stdout=%s stderr=%s", code, &out, &errOut)
	}
	summary := filepath.Join(dir, "summary.md")
	output := filepath.Join(dir, "output")
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	t.Setenv("GITHUB_OUTPUT", output)
	out.Reset()
	errOut.Reset()
	code = ci.Run([]string{"--system=github", "--coverage-threshold=75"}, strings.NewReader(report), &out, &errOut)
	if code != exitFailed || !strings.Contains(out.String(), "test_bad") || !strings.Contains(out.String(), "missing") {
		t.Errorf("GitHub exit=%d stdout=%s stderr=%s", code, &out, &errOut)
	}
	if data, err := os.ReadFile(summary); err != nil || !bytes.Contains(data, []byte("test_bad")) || !bytes.Contains(data, []byte("missing")) {
		t.Errorf("summary=%s err=%v", data, err)
	}
	if data, err := os.ReadFile(output); err != nil || !bytes.Contains(data, []byte("failed=2\n")) || bytes.Contains(data, []byte("coverage=")) {
		t.Errorf("output=%s err=%v", data, err)
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Errorf("invalid selection left coverage at %s (stat: %v)", profile, err)
	}
}
