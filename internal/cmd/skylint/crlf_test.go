package skylint

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// A file with the line breaks of Windows and a continued line gets the findings
// and the fixes of the same file with "\n".
func TestCRLFContinuation(t *testing.T) {
	const src = "\"\"\"D.\"\"\"\n\nA = 1 + \\\n    2\nB = \"\"\"x\ny\"\"\" + \\\n    PACKAGE_NAME\nC = CcInfo\n"
	crlf := strings.ReplaceAll(src, "\n", "\r\n")
	t.Chdir(t.TempDir())
	run := func(content string, flags ...string) (string, string, int) {
		if err := os.WriteFile("a.bzl", []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, stderr bytes.Buffer
		code := RunWithIO(context.Background(), append(flags, "a.bzl"), nil, &out, &stderr)
		got, err := os.ReadFile("a.bzl")
		if err != nil {
			t.Fatal(err)
		}
		return out.String() + stderr.String(), string(got), code
	}

	want, _, wantCode := run(src, "--format=compact")
	got, _, code := run(crlf, "--format=compact")
	if got != want || code != wantCode || !strings.Contains(got, "a.bzl:7:5:") {
		t.Errorf("exit %d, findings\n%s\nwant exit %d\n%s", code, got, wantCode, want)
	}

	_, fixed, _ := run(src, "--fix")
	_, fixedCRLF, _ := run(crlf, "--fix")
	if fixed == src || fixedCRLF != strings.ReplaceAll(fixed, "\n", "\r\n") {
		t.Errorf("fixed to %q, want the fixes of %q with \\r\\n", fixedCRLF, fixed)
	}
}
