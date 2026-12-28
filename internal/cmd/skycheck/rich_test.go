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
	colored := run(exitError, "--format=rich", "--color=always", "hello.star")
	for _, token := range []string{"\x1b[35mdef\x1b[0m", "\x1b[36mgreet\x1b[0m", "\x1b[35mreturn\x1b[0m", "\x1b[32m\"Hi \"\x1b[0m", "\x1b[31m^^^\x1b[0m"} {
		if !strings.Contains(colored, token) {
			t.Errorf("missing %q in %q", token, colored)
		}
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

func TestRichDialectWarning(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("requires control characters in filenames")
	}
	t.Chdir(t.TempDir())
	t.Setenv("SKY_CONFIG", "")
	for path, contents := range map[string]string{"d\x1b[31m.pyi": "dialect(name = \"d\", files = [\"MODULE.bazel\"])\nclass Env: ...", "a.star": "x = 1\n"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out, stderr bytes.Buffer
	RunWithIO(t.Context(), []string{"--format=rich", "--dialect=./d\x1b[31m.pyi", "a.star"}, nil, &out, &stderr)
	if !strings.Contains(stderr.String(), "warning:") || strings.ContainsAny(stderr.String(), "\x1b\r") {
		t.Fatalf("unsafe or missing dialect warning: %q", stderr.String())
	}
}

func TestRichParseErrorContext(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("SKY_CONFIG", "")
	src := "def greet(name)\r\n    return \"Hi \" + name\r\n"
	if err := os.WriteFile("colon.star", []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"rich", "json"} {
		var out, stderr bytes.Buffer
		if code := RunWithIO(t.Context(), []string{"--format=" + format, "--color=never", "colon.star"}, nil, &out, &stderr); code != exitError {
			t.Fatalf("%s exit %d: %s", format, code, stderr.String())
		}
		if format == "rich" {
			for _, part := range []string{"colon.star:2:1", "1 | def greet(name)", "2 |     return \"Hi \" + name"} {
				if !strings.Contains(out.String(), part) {
					t.Errorf("missing %q: %q", part, out.String())
				}
			}
			if strings.ContainsAny(out.String(), "^\x1b") {
				t.Errorf("unexpected marker/color: %q", out.String())
			}
		} else if !json.Valid(out.Bytes()) || strings.Contains(out.String(), "end_column") || strings.Contains(out.String(), "suggestions") {
			t.Errorf("JSON changed: %s", out.String())
		}
	}
}
