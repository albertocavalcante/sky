package skytest

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/ci"
)

func brokenFileProject(t *testing.T, brokenContent string) (root, broken string) {
	t.Helper()
	root = t.TempDir()
	const okTest = "def test_ok():\n    assert.eq(1, 1)\n"
	for _, name := range []string{"a_test.star", "z_test.star"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(okTest), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	broken = filepath.Join(root, "m_test.star")
	if err := os.WriteFile(broken, []byte(brokenContent), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, broken
}

// A syntax error or load error in one test file must not hide the results of
// the other files, and every report format must record the broken file as failed.
func TestBrokenFileKeepsOtherResults(t *testing.T) {
	cases := []struct {
		name      string
		content   string
		wantError string
	}{
		{
			name:      "syntax_error",
			content:   "def test_broken(\n",
			wantError: "got end of file",
		},
		{
			name:      "nul_byte",
			content:   "def test_first():\n    pass\n\x00\ndef test_rest():\n    fail(\"never ran\")\n",
			wantError: "unexpected input character",
		},
		{
			name:      "load_error",
			content:   "load(\"nonexistent.star\", \"x\")\ndef test_ok():\n    pass\n",
			wantError: "nonexistent.star",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, broken := brokenFileProject(t, tc.content)

			for _, workers := range []string{"1", "2"} {
				for format, want := range map[string][]string{
					"-v":        {"FILE  ", "a_test.star", "z_test.star", "FAIL  load file", "Results: 2 passed, 1 failed, 3 total in 3 file(s)"},
					"-json":     {`"passed": 2`, `"failed": 1`, `"name": "load file"`},
					"-junit":    {`tests="3" failures="1"`, `name="load file"`},
					"-markdown": {"Passed | 2 |", "Failed | 1 |", "m_test.star::load file"},
					"-github":   {"a_test.star", "z_test.star", "title=Test Failed::", "FAIL  load file", "1/3 tests failed"},
				} {
					t.Run("j"+workers+format, func(t *testing.T) {
						code, stdout, stderr := runSkytest(t, "-j", workers, format, root)
						if code != exitError {
							t.Errorf("exit %d, want %d", code, exitError)
						}
						for _, text := range want {
							if !strings.Contains(stdout, text) {
								t.Errorf("no %q in stdout:\n%s", text, stdout)
							}
						}
						if !strings.Contains(strings.ToLower(stdout), tc.wantError) {
							t.Errorf("expected %q in stdout:\n%s", tc.wantError, stdout)
						}
						if strings.Count(stderr, "skytest: "+broken+": ") != 1 {
							t.Errorf("stderr %q, want one error about %s", stderr, broken)
						}
					})
				}
			}

			// sky-ci consuming -json output sees the failed load.
			t.Run("sky_ci", func(t *testing.T) {
				t.Chdir(root)
				_, report, _ := runSkytest(t, "-json", root)
				var out, stderr bytes.Buffer
				code := ci.Run([]string{"--system=generic"}, strings.NewReader(report), &out, &stderr)
				if code != 1 || !strings.Contains(out.String(), "load file") {
					t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
				}
			})
		})
	}
}

// The reports say where the error is, so that GitHub can show it on the line.
func TestBrokenFileLocation(t *testing.T) {
	for name, content := range map[string]string{
		"syntax error":   "x = 1\ny = )\n",
		"undefined name": "x = 1\ny = zz\n",
	} {
		t.Run(name, func(t *testing.T) {
			root, _ := brokenFileProject(t, content)
			t.Chdir(root)
			t.Setenv("GITHUB_WORKSPACE", "")

			_, stdout, _ := runSkytest(t, "-github", ".")
			if want := "::error file=m_test.star,line=2,title=Test Failed::"; !strings.Contains(stdout, want) {
				t.Errorf("no %q in:\n%s", want, stdout)
			}
			if _, stdout, _ = runSkytest(t, "-json", "."); !strings.Contains(stdout, `"line": 2`) {
				t.Errorf("no line in:\n%s", stdout)
			}
		})
	}
}

func TestBrokenFileExitCodeAndBail(t *testing.T) {
	root, broken := brokenFileProject(t, "def test_broken(\n")

	// A failed test takes precedence over a file-level load error.
	failing := filepath.Join(root, "z_test.star")
	if err := os.WriteFile(failing, []byte("def test_bad():\n    assert.eq(1, 2)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, stdout, _ := runSkytest(t, root); code != exitFailed || !strings.Contains(stdout, "FAIL  test_bad") {
		t.Errorf("with a failed test: exit %d, stdout %q", code, stdout)
	}

	// -bail stops at the broken file without reporting later files.
	for _, workers := range []string{"1", "2"} {
		code, stdout, _ := runSkytest(t, "-bail", "-j", workers, root)
		if code != exitError || strings.Contains(stdout, "test_bad") {
			t.Errorf("-bail -j %s: exit %d, stdout %q", workers, code, stdout)
		}
	}

	// Selector targeting a broken file does not add a misleading "no test named" error.
	code, _, stderr := runSkytest(t, broken+"::test_ok")
	if code != exitError || strings.Contains(stderr, "no test named") {
		t.Errorf("selector: exit %d, stderr %q", code, stderr)
	}
}
