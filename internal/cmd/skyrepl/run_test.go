package skyrepl

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"

	"go.starlark.net/starlark"
	"strings"
	"testing"
)

func TestRun_Version(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-version"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-version) returned %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "skyrepl") {
		t.Errorf("version output = %q, want to contain 'skyrepl'", stdout.String())
	}
}

func TestRun_Help(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-help"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-help) returned %d, want 0", code)
	}
	if !strings.Contains(stderr.String(), "Usage:") {
		t.Errorf("help output = %q, want to contain 'Usage:'", stderr.String())
	}
}

func TestRun_EvalExpression(t *testing.T) {
	tests := []struct {
		name     string
		expr     string
		wantOut  string
		wantCode int
	}{
		{
			name:     "simple addition",
			expr:     "1 + 1",
			wantOut:  "2\n",
			wantCode: 0,
		},
		{
			name:     "string concat",
			expr:     `"hello" + " world"`,
			wantOut:  `"hello world"` + "\n",
			wantCode: 0,
		},
		{
			name:     "list comprehension",
			expr:     "[x*2 for x in [1,2,3]]",
			wantOut:  "[2, 4, 6]\n",
			wantCode: 0,
		},
		{
			name:     "None returns nothing",
			expr:     "None",
			wantOut:  "",
			wantCode: 0,
		},
		{
			name:     "print returns None",
			expr:     "print('hello')",
			wantOut:  "hello\n",
			wantCode: 0,
		},
		{
			name:     "undefined variable",
			expr:     "undefined_var",
			wantOut:  "",
			wantCode: 1,
		},
		{
			name:     "syntax error",
			expr:     "1 +",
			wantOut:  "",
			wantCode: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := RunWithIO(context.Background(), []string{"-e", tc.expr}, nil, &stdout, &stderr)

			if code != tc.wantCode {
				t.Errorf("RunWithIO(-e %q) returned %d, want %d\nstderr: %s", tc.expr, code, tc.wantCode, stderr.String())
			}
			if stdout.String() != tc.wantOut {
				t.Errorf("RunWithIO(-e %q) output = %q, want %q", tc.expr, stdout.String(), tc.wantOut)
			}
		})
	}
}

func TestRun_BuiltinModules(t *testing.T) {
	// Test that json, math, time modules are available
	tests := []struct {
		name string
		expr string
	}{
		{"json module", `json.encode({"a": 1})`},
		{"math module", "math.sqrt(4)"},
		{"time module", "time.now()"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := RunWithIO(context.Background(), []string{"-e", tc.expr}, nil, &stdout, &stderr)

			if code != 0 {
				t.Errorf("RunWithIO(-e %q) returned %d, want 0\nstderr: %s", tc.expr, code, stderr.String())
			}
		})
	}
}

func TestRun_TooManyArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"file1.star", "file2.star"}, nil, &stdout, &stderr)

	if code != 2 {
		t.Errorf("RunWithIO(file1, file2) returned %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "at most one file") {
		t.Errorf("error = %q, want to contain 'at most one file'", stderr.String())
	}
}

func TestRun_Recursion(t *testing.T) {
	// Without -recursion flag, recursion should fail
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-e", "def f(): return f()\nf()"}, nil, &stdout, &stderr)

	// Should fail due to recursion not being allowed by default
	if code != 1 {
		t.Errorf("recursion without flag returned %d, want 1", code)
	}
}

func TestLocalModulesAndCapturedErrors(t *testing.T) {
	before := starlark.Universe["json"]
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"-e", `print("hello")`}, nil, &out, &stderr); code != 0 || out.String() != "hello\n" {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
	if starlark.Universe["json"] != before {
		t.Fatal("global universe mutated")
	}
	out.Reset()
	stderr.Reset()
	if code := RunWithIO(context.Background(), []string{"-e", "missing_name"}, nil, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "missing_name") {
		t.Fatalf("code=%d err=%q", code, stderr.String())
	}
	out.Reset()
	stderr.Reset()
	if code := RunWithIO(context.Background(), []string{"-e=", "-showenv"}, nil, &out, &stderr); code != 1 {
		t.Fatalf("empty expression: code=%d", code)
	}
}

func TestPreloadsAreChainedAndShown(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.star")
	b := filepath.Join(dir, "b.star")
	main := filepath.Join(dir, "main.star")
	for path, content := range map[string]string{a: "a = 1\n", b: "b = a + 1\n", main: "c = b + 1\n"} {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"-preload", a + "," + b, "-showenv", main}, nil, &out, &stderr); code != 0 || !strings.Contains(out.String(), "a = 1") || !strings.Contains(out.String(), "b = 2") || !strings.Contains(out.String(), "c = 3") {
		t.Fatalf("code=%d out=%s err=%s", code, out.String(), stderr.String())
	}
}

func TestCancelledContextStopsEvaluation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, stderr bytes.Buffer
	if code := RunWithIO(ctx, []string{"-e", "1 + 1"}, nil, &out, &stderr); code == 0 {
		t.Fatal("cancelled evaluation succeeded")
	}
}

func TestInteractiveUsesStreamsAndReturnsOnExit(t *testing.T) {
	var stdout, stderr bytes.Buffer
	stdin := strings.NewReader("x = 2\nx + 3\nexit()\n")
	code := RunWithIO(context.Background(), []string{"-showenv"}, stdin, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "5\n") || !strings.Contains(stdout.String(), "x = 2") || stderr.Len() != 0 {
		t.Fatalf("code=%d out=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestLoadedModulesUseLocalBuiltinsAndOutput(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "lib.star")
	main := filepath.Join(dir, "main.star")
	if err := os.WriteFile(lib, []byte("print('from module')\nvalue = json.encode([1])\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, []byte("load("+strconv.Quote(lib)+", 'value')\nprint(value)\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{main}, nil, &out, &stderr); code != 0 || out.String() != "from module\n[1]\n" {
		t.Fatalf("code=%d out=%q stderr=%q", code, out.String(), stderr.String())
	}
}

func TestInteractiveMultilineAndQuit(t *testing.T) {
	var stdout, stderr bytes.Buffer
	input := "def twice(x):\n    return x * 2\n\ntwice(4)\nquit()\n"
	code := RunWithIO(context.Background(), nil, strings.NewReader(input), &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "8\n") || stderr.Len() != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestInteractiveLoadsDoNotReexportModuleImports(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("a.star", []byte("hidden = 7\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("b.star", []byte("load('a.star', 'hidden')\nb = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	input := "load('b.star', 'b')\nload('b.star', 'hidden')\nquit()\n"
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), nil, strings.NewReader(input), &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "hidden") {
		t.Fatalf("code=%d out=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestBatchInputCompletesStatementsAndReportsErrors(t *testing.T) {
	for _, tc := range []struct {
		name, input, output, diagnostic string
		code                            int
	}{
		{"call after function", "def f():\n  print(\"x\")\nf()\ny = 2\n", "x\nf = <function f>\ny = 2\n", "", 0},
		{"assignment after function", "def f():\n  print(\"x\")\ny = 2", "f = <function f>\ny = 2\n", "", 0},
		{"incomplete expression", "x = 1\nprint(", "", "<stdin>", 1},
		{"undefined name", "x = undefined_name\n", "", "undefined_name", 1},
		{"parse complete input before quit", "quit()\nprint(", "", "<stdin>", 1},
		{"forward function call", "def f():\n  return g()\ndef g():\n  return 1\nf()\n", "1\nf = <function f>\ng = <function g>\n", "", 0},
		{"invalid top-level block", "if True:\n  print(\"hi\")\n", "", "not within a function", 1},
		{"last result", "1 + 2\n_ + 3\n", "3\n6\n", "", 0},
		{"last expression without newline", "1 + 2", "3\n", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := RunWithIO(context.Background(), []string{"-showenv"}, strings.NewReader(tc.input), &out, &stderr)
			if code != tc.code || out.String() != tc.output || !strings.Contains(stderr.String(), tc.diagnostic) || (tc.code == 0 && stderr.Len() != 0) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
			}
		})
	}
}
