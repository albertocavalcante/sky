package skytest

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const selectionTestFile = `def test_one():
    assert.eq(1, 1)

def test_two():
    assert.eq(2, 2)
`

func writeSelectionFile(t *testing.T) (dir, file string) {
	t.Helper()
	dir = t.TempDir()
	file = filepath.Join(dir, "test_sel.star")
	if err := os.WriteFile(file, []byte(selectionTestFile), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, file
}

func runSkytest(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = RunWithIO(context.Background(), args, nil, &out, &errb)
	return code, out.String(), errb.String()
}

func TestRun_SelectionMatchingNothingIsAnError(t *testing.T) {
	dir, file := writeSelectionFile(t)
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"unknown :: name", []string{file + "::nonexistent"}, `no test named "nonexistent"`},
		{"one of two names unknown", []string{file + "::test_one", file + "::nope"}, `no test named "nope"`},
		{"-k matches nothing", []string{"-k", "nomatch", file}, "-k/-m filter"},
		{"-m matches nothing", []string{"-m", "slow", file}, "-k/-m filter"},
		{"directory selector, unknown name", []string{dir + "::nope"}, `no test named "nope"`},
		{"empty name", []string{file + "::"}, "missing test name"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runSkytest(t, tc.args...)
			if code != exitError {
				t.Fatalf("exit = %d, want %d\nstderr: %s", code, exitError, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.wantErr)
			}
		})
	}
}

func TestRun_DirectorySelectorAppliesToFilesBelow(t *testing.T) {
	dir, _ := writeSelectionFile(t)
	t.Chdir(dir)
	code, stdout, stderr := runSkytest(t, "-v", ".::test_two")
	if code != exitOK {
		t.Fatalf("exit = %d, want 0\nstderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "test_two") || strings.Contains(stdout, "test_one") {
		t.Errorf("only test_two should run; stdout:\n%s", stdout)
	}
}

func TestRun_ValidSelectionStillPasses(t *testing.T) {
	_, file := writeSelectionFile(t)
	for _, args := range [][]string{{file + "::test_one"}, {"-k", "two", file}, {file}} {
		if code, _, stderr := runSkytest(t, args...); code != exitOK {
			t.Errorf("args %v: exit = %d, want 0\nstderr: %s", args, code, stderr)
		}
	}
}

func TestRun_EmptyDirectoryIsAnError(t *testing.T) {
	code, _, stderr := runSkytest(t, t.TempDir())
	if code != exitError || !strings.Contains(stderr, "no test files found") {
		t.Errorf("exit = %d, stderr = %q; want %d and 'no test files found'", code, stderr, exitError)
	}
}

func TestRun_UnwritableCoverageReportFails(t *testing.T) {
	_, file := writeSelectionFile(t)
	bad := filepath.Join(t.TempDir(), "missing-dir", "c.json")
	code, _, stderr := runSkytest(t, "-coverage", "-coverprofile", bad, file)
	if code != exitError {
		t.Fatalf("exit = %d, want %d\nstderr: %s", code, exitError, stderr)
	}
}

func TestParseSelectors(t *testing.T) {
	paths, sels, err := parseSelectors([]string{"a.star::t1", "dir", "::t2", "a.star::t3"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(paths, ","); got != "a.star,dir,.,a.star" {
		t.Errorf("paths = %s", got)
	}
	if len(sels) != 3 || sels[1] != (selector{".", "t2"}) {
		t.Errorf("selectors = %+v", sels)
	}
}
