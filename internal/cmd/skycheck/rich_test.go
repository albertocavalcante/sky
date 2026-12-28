package skycheck

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestRichCheck(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("SKY_CONFIG", "")
	t.Setenv("NO_COLOR", "1")
	for name, src := range map[string]string{
		"hello.star": "def greet(name):\n    return \"Hi \" + nam\n",
		"dup.bzl":    "x = {\n    \"é\": 1,\n    \"é\": 2,\n}\n",
		"good.star":  "x = 1\n",
	} {
		if err := os.WriteFile(name, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(want int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if got := RunWithIO(t.Context(), args, nil, &out, &stderr); got != want {
			t.Fatalf("%v: got %d want %d\n%s\n%s", args, got, want, out.String(), stderr.String())
		}
		return out.String()
	}
	got := run(exitError, "--format=rich", "hello.star")
	want := "error[undefined]  Unknown name 'nam'\n  --> hello.star:2:20\n1 | def greet(name):\n2 |     return \"Hi \" + nam\n  |                    ^^^\nhelp  Did you mean 'name'?\n"
	if got != want {
		t.Errorf("got:\n%swant:\n%s", got, want)
	}
	dup := run(exitError, "--format=rich", "dup.bzl")
	for _, part := range []string{"error[duplicate-dict-key]", "--- first key", "^^^", "2 |", "3 |"} {
		if !strings.Contains(dup, part) {
			t.Errorf("missing %q in %s", part, dup)
		}
	}
	if s := run(exitOK, "--format=rich", "good.star"); s != "Checked 1 file, no issues found\n" {
		t.Error(s)
	}
	if s := run(exitError, "--format=rich", "good.star", "missing.star"); !strings.Contains(s, "Incomplete check") || strings.Contains(s, "no issues found") {
		t.Error(s)
	}
	if s := run(exitError, "--format=rich", "--color=always", "hello.star"); !strings.Contains(s, "\x1b[31m") {
		t.Error(s)
	}
	for _, format := range []string{"json", "sarif"} {
		s := run(exitError, "--format="+format, "--color=always", "--hyperlinks", "hello.star")
		if !json.Valid([]byte(s)) || strings.Contains(s, "\x1b") {
			t.Errorf("%s: %q", format, s)
		}
	}
	if s := run(exitError, "--format=rich", "--color=typo", "hello.star"); s != "" {
		t.Error(s)
	}
}
