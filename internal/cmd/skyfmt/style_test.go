package skyfmt

import (
	"os"
	"strings"
	"testing"
)

const (
	commaCall = "f(\n    a,\n    **b,\n)\n"
	tightCall = "f(\n    a,\n    **b\n)\n"
)

// enterStyles enters a project where *.cfg files have the style of lucicfg.
func enterStyles(t *testing.T) {
	t.Helper()
	enter(t, map[string]string{
		"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
		"d.pyi":    "dialect(name = \"luci\", files = [\"*.cfg\"], format_style = \"lucicfg\")\n",
		"a.cfg":    commaCall, "a.star": commaCall, "same.star": "x = 1\n", "bad.star": "f(\n",
	})
}

func TestStyle(t *testing.T) {
	for _, tc := range []struct{ args, want string }{
		{"--style=buildifier@10.2 a.star", tightCall},
		{"--style=lucicfg -engine=cst a.star", tightCall},
		{"--style=lucicfg", tightCall}, // standard input
		{"--style=lucicfg --type=build a.star", tightCall},
		{"--style=default a.star", commaCall},
		{"--style=default a.cfg", tightCall}, // what the project says
	} {
		enterStyles(t)
		if code, stdout, stderr := skyfmt(commaCall, strings.Fields(tc.args)...); code != exitOK || stdout != tc.want {
			t.Errorf("%q: code %d, stderr %q, got\n%s", tc.args, code, stderr, stdout)
		}
	}
	enterStyles(t)
	if code, _, stderr := skyfmt("", "--style=lucicfg", "-check", "a.star"); code != exitNeedsFormat {
		t.Errorf("-check before -w: code %d, %s", code, stderr)
	}
	if code, _, stderr := skyfmt("", "--style=lucicfg", "-w", "a.star"); code != exitOK {
		t.Errorf("-w: code %d, %s", code, stderr)
	}
	if got, err := os.ReadFile("a.star"); err != nil || string(got) != tightCall {
		t.Errorf("-w wrote %q, %v", got, err)
	}
}

func TestCompareStyles(t *testing.T) {
	diff := func(path, a, b string) string {
		return "--- " + path + " [" + a + "]\n+++ " + path + " [" + b + "]\n"
	}
	for _, tc := range []struct {
		args string
		code int
		want string // the start of the output
	}{
		{"--compare=default,lucicfg a.star", exitNeedsFormat, diff("a.star", "default", "lucicfg")},
		{"--compare=lucicfg,default a.star", exitNeedsFormat, diff("a.star", "lucicfg", "default")},
		{"--compare=default,lucicfg -engine=cst a.star", exitNeedsFormat, diff("a.star", "default", "lucicfg")},
		{"--compare=default,lucicfg", exitNeedsFormat, diff(stdinName, "default", "lucicfg")},
		{"--compare=default,lucicfg a.cfg same.star", exitOK, ""},
		{"--compare=buildifier@10.2,lucicfg a.star", exitOK, ""},
	} {
		enterStyles(t)
		code, stdout, stderr := skyfmt(commaCall, strings.Fields(tc.args)...)
		if code != tc.code || !strings.HasPrefix(stdout, tc.want) || (stdout == "") != (tc.want == "") {
			t.Errorf("%q: code %d, stderr %q, got\n%s", tc.args, code, stderr, stdout)
		}
		if got, err := os.ReadFile("a.star"); err != nil || string(got) != commaCall {
			t.Errorf("%q changed the file: %q, %v", tc.args, got, err)
		}
	}
	enterStyles(t)
	_, stdout, _ := skyfmt("", "--compare=default,lucicfg", "a.star")
	if !strings.Contains(stdout, "-    **b,\n+    **b\n") {
		t.Errorf("the diff goes from the first style to the second, got\n%s", stdout)
	}
	// A file that no style can format is an error, and the others are still compared.
	code, stdout, stderr := skyfmt("", "--compare=default,lucicfg", "bad.star", "a.star")
	if code != exitError || !strings.Contains(stderr, "bad.star: default failed") || !strings.Contains(stdout, "+++ a.star [lucicfg]") {
		t.Errorf("syntax error: code %d, stderr %q, got\n%s", code, stderr, stdout)
	}
}

func TestStyleErrors(t *testing.T) {
	for _, tc := range []struct{ args, want string }{
		{"--style=black", `unknown style "black" (known: default, buildifier@10.2, lucicfg)`},
		{"--compare=default,black", `unknown style "black"`},
		{"--compare=black,default", `unknown style "black"`},
		{"--compare=lucicfg", "needs two styles"},
		{"--compare=lucicfg,", "needs two styles"},
		{"--compare=a,b,c", "needs two styles"},
		{"--compare=lucicfg,lucicfg", "two different styles"},
		{"--compare=default,lucicfg -w", "cannot be combined"},
		{"--compare=default,lucicfg --style=lucicfg", "cannot be combined"},
		{"--compare=default,lucicfg -engine=compare", "cannot be combined"},
	} {
		enterStyles(t)
		code, stdout, stderr := skyfmt("", append(strings.Fields(tc.args), "a.star")...)
		if code != exitError || stdout != "" || !strings.Contains(stderr, tc.want) {
			t.Errorf("%q: code %d, stderr %q, stdout %q", tc.args, code, stderr, stdout)
		}
	}
}
