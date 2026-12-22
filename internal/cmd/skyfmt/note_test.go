package skyfmt

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// A plain file with tabs is cleaned lightly. The exit code is for that, and a
// note says so in every mode.
func TestLightFormattingNote(t *testing.T) {
	const dirty, clean = "def f(a):\n\treturn  a  \n", "def f(a):\n\treturn  a\n"
	for _, tc := range []struct {
		name, content, args string
		code                int
		stdout, stderr      string
	}{
		{"write", dirty, "-w x.star", exitOK, "", "skyfmt: x.star: note: only"},
		{"check dirty", dirty, "-check x.star", exitNeedsFormat, "x.star\n", "skyfmt: x.star: note: only"},
		{"check clean", clean, "-check x.star", exitOK, "", "skyfmt: x.star: note: only"},
		{"print", dirty, "x.star", exitOK, clean, "skyfmt: x.star: note: only"},
		{"stdin", dirty, "", exitOK, clean, "skyfmt: <stdin>: note: only"},
		{"stdin check clean", clean, "-check", exitOK, "", "skyfmt: <stdin>: note: only"},
		{"no note", "x = 1\n", "-check x.star", exitOK, "", ""},
		{"Bazel", clean, "-type=bzl x.star", exitError, "", "tab indentation"},
		{"engine", clean, "-engine=buildtools x.star", exitError, "", "tab indentation"},
		{"cst engine", dirty, "-engine=cst x.star", exitOK, clean, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enter(t, map[string]string{"x.star": tc.content})
			var stdout, stderr bytes.Buffer
			code := RunWithIO(context.Background(), strings.Fields(tc.args), strings.NewReader(tc.content), &stdout, &stderr)
			if code != tc.code || stdout.String() != tc.stdout {
				t.Errorf("exit %d, stdout %q; want %d, %q", code, stdout.String(), tc.code, tc.stdout)
			}
			if got := stderr.String(); !strings.Contains(got, tc.stderr) || tc.stderr == "" && got != "" || strings.Count(got, "\n") > 1 {
				t.Errorf("stderr %q, want one line with %q", got, tc.stderr)
			}
			if got, err := os.ReadFile("x.star"); err != nil || tc.name == "write" && string(got) != clean {
				t.Errorf("file %q, %v", got, err)
			}
		})
	}
}
