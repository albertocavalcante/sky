//go:build unix

package skytest

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/ci"
)

const passingTest = "def test_ok():\n    assert.eq(1, 1)\n"

// unreadableProject has a passing test before and after a file without read permission.
func unreadableProject(t *testing.T) (root, blocked string) {
	t.Helper()
	root = t.TempDir()
	for _, name := range []string{"a_test.star", "m_test.star", "z_test.star"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(passingTest), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	blocked = filepath.Join(root, "m_test.star")
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(blocked); err == nil {
		t.Skip("permissions do not prevent file reads")
	}
	return root, blocked
}

// One unreadable file must not hide the results of the others, and every report has to
// show it: a reader of the report may not see the exit code of skytest.
func TestUnreadableFileKeepsOtherResults(t *testing.T) {
	root, blocked := unreadableProject(t)

	for _, workers := range []string{"1", "2"} {
		for format, want := range map[string][]string{
			"-v":        {"FILE  ", "a_test.star", "z_test.star", "FAIL  read file", "Results: 2 passed, 1 failed, 3 total in 3 file(s)"},
			"-json":     {`"passed": 2`, `"failed": 1`, `"name": "read file"`},
			"-junit":    {`tests="3" failures="1"`, `name="read file"`},
			"-markdown": {"Passed | 2 |", "Failed | 1 |", "m_test.star::read file"},
			"-github":   {"a_test.star", "z_test.star", "title=Test Failed::read file", "1/3 tests failed"},
		} {
			t.Run("j"+workers+format, func(t *testing.T) {
				code, stdout, stderr := runSkytest(t, "-j", workers, format, root)
				if code != exitError {
					t.Errorf("exit %d, want %d", code, exitError)
				}
				for _, text := range append(want, "permission denied") {
					if !strings.Contains(stdout, text) {
						t.Errorf("no %q in stdout:\n%s", text, stdout)
					}
				}
				if strings.Count(stderr, "skytest: reading file "+blocked+": ") != 1 {
					t.Errorf("stderr %q, want one error about %s", stderr, blocked)
				}
			})
		}
	}
}

// "skytest -json | sky-ci" only sees the report.
func TestUnreadableFileFailsSkyCI(t *testing.T) {
	root, _ := unreadableProject(t)
	t.Chdir(root)

	_, report, _ := runSkytest(t, "-json", root)
	var out, stderr bytes.Buffer
	code := ci.Run([]string{"--system=generic"}, strings.NewReader(report), &out, &stderr)
	if code != 1 || !strings.Contains(out.String(), "read file") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}
}

func TestUnreadableFileExitCode(t *testing.T) {
	root, blocked := unreadableProject(t)

	// A failed test still takes precedence over the error.
	failing := filepath.Join(root, "z_test.star")
	if err := os.WriteFile(failing, []byte("def test_bad():\n    assert.eq(1, 2)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, stdout, _ := runSkytest(t, root); code != exitFailed || !strings.Contains(stdout, "FAIL  test_bad") {
		t.Errorf("with a failed test: exit %d, stdout %q", code, stdout)
	}

	// -bail stops at the unreadable file, as at any other failure.
	for _, workers := range []string{"1", "2"} {
		code, stdout, _ := runSkytest(t, "-bail", "-j", workers, root)
		if code != exitError || strings.Contains(stdout, "test_bad") {
			t.Errorf("-bail -j %s: exit %d, stdout %q", workers, code, stdout)
		}
	}

	// Nobody knows which tests the file has.
	code, _, stderr := runSkytest(t, blocked+"::test_ok")
	if code != exitError || strings.Contains(stderr, "no test named") {
		t.Errorf("selector: exit %d, stderr %q", code, stderr)
	}
}
