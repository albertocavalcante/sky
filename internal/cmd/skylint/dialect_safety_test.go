package skylint

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

func TestNativeRuleOnlyRunsForBazel(t *testing.T) {
	src := "java_library(\n    name = \"a\",\n    srcs = [\"A.java\"],\n)\n"
	for _, tc := range []struct {
		name    string
		wantFix bool
	}{{"BUILD", true}, {"BUCK", false}, {"x.plz", false}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "WORKSPACE"), nil, 0644); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, tc.name)
			if err := os.WriteFile(path, []byte(src), 0644); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if code := RunWithIO(context.Background(), []string{"--disable=all", "--enable=native-java-library", "--fix", path}, nil, &out, &stderr); code != exitOK {
				t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			hasLoad := strings.Contains(string(got), "@rules_java//")
			if hasLoad != tc.wantFix {
				t.Fatalf("source=%s stdout=%s stderr=%s", got, out.String(), stderr.String())
			}
		})
	}
}

// Buck2 lets a file set a global twice. In Bazel and in the Starlark spec that is an
// error.
func TestRedefinedVariableIsNotForBuck2(t *testing.T) {
	for _, tc := range []struct {
		file, dialect string
		want          bool
	}{
		{"BUCK", "", false}, {"defs.bzl", "buck2", false}, {"q.bxl", "", false},
		{"BUILD", "", true}, {"defs.bzl", "", true}, {"a.star", "", true},
	} {
		path := filepath.Join(t.TempDir(), tc.file)
		if err := os.WriteFile(path, []byte("VERSION = \"1\"\nVERSION = \"2\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		args := []string{"--disable=all", "--enable=redefined-variable", path}
		if tc.dialect != "" {
			args = append([]string{"--dialect=" + tc.dialect}, args...)
		}
		var out, stderr bytes.Buffer
		RunWithIO(t.Context(), args, nil, &out, &stderr)
		if got := strings.Contains(out.String(), "(redefined-variable)"); got != tc.want || stderr.Len() != 0 {
			t.Errorf("%s --dialect=%s: got %v, want %v: %s%s", tc.file, tc.dialect, got, tc.want, out.String(), stderr.String())
		}
	}
}

// Buck2 lets a file load two symbols under one name: the later one wins from there on.
// The Starlark spec and Bazel's .bzl files do not.
func TestTwoLoadsOfOneName(t *testing.T) {
	const two = "load(\":a.bzl\", \"X\")\nload(\":b.bzl\", \"X\")\n\nY = X\n"
	for _, tc := range []struct {
		file, dialect, src, want string
	}{
		{"a.bzl", "buck2", two, ""},
		{"BUCK", "", two, ""},
		{"a.bxl", "", two, ""},
		{"a.bzl", "", two, "2:17"},
		{"BUILD", "", two, "2:17"},
		{"a.star", "", two, "2:17"},
		{"a.bzl", "buck2", "load(\":a.bzl\", X = \"A\")\nload(\":a.bzl\", X = \"B\", Z = \"Z\")\n\nY = X\n", "2:25"}, // Z is unused
		{"a.bzl", "buck2", "load(\":a.bzl\", \"X\")\nload(\":b.bzl\", \"X\")\n", "1:17"},                             // X is unused
		{"a.bzl", "buck2", "load(\":a.bzl\", \"X\")\nload(\":a.bzl\", \"X\")\n\nY = X\n", "2:17"},                    // the same symbol again
	} {
		path := filepath.Join(t.TempDir(), tc.file)
		if err := os.WriteFile(path, []byte(tc.src), 0o644); err != nil {
			t.Fatal(err)
		}
		args := []string{"--disable=all", "--enable=load", path}
		if tc.dialect != "" {
			args = append([]string{"--dialect=" + tc.dialect}, args...)
		}
		var out, stderr bytes.Buffer
		RunWithIO(t.Context(), args, nil, &out, &stderr)
		var places []string
		for line := range strings.Lines(out.String()) {
			if rest, ok := strings.CutPrefix(line, path+":"); ok {
				place, _, _ := strings.Cut(rest, ": ")
				places = append(places, place)
			}
		}
		if got := strings.Join(places, " "); got != tc.want || stderr.Len() != 0 {
			t.Errorf("%s --dialect=%s: %q: got %q, want %q: %s%s", tc.file, tc.dialect, tc.src, got, tc.want, out.String(), stderr.String())
		}
	}
}

func assertStarlarkTestPasses(t *testing.T, path string, src []byte) {
	t.Helper()
	result, err := tester.New(tester.DefaultOptions()).RunFile(path, src)
	if err != nil || result == nil || len(result.Tests) != 1 || !result.Tests[0].Passed {
		t.Fatalf("test result=%+v error=%v", result, err)
	}
}

func TestIntegerDivisionFixPreservesGenericSemantics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m_test.star")
	src := []byte("def half():\n    return 1 / 2\n\ndef test_half():\n    assert.eq(half(), 0.5)\n")
	if err := os.WriteFile(path, src, 0644); err != nil {
		t.Fatal(err)
	}
	assertStarlarkTestPasses(t, path, src)
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--disable=all", "--enable=integer-division", "--fix", path}, nil, &out, &stderr); code != exitOK {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, src) || strings.Contains(out.String(), "integer-division") {
		t.Fatalf("source=%s stdout=%s stderr=%s", got, out.String(), stderr.String())
	}
	assertStarlarkTestPasses(t, path, got)
}

// A .bzl file is Bazel's, where 1 / 2 is 0.5 as well.
func TestIntegerDivisionIsNotFixedInBazelFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.bzl")
	const src = "\"\"\"D.\"\"\"\n\nRATIO = 1 / 2\n"
	if err := os.WriteFile(path, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--fix", path}, nil, &out, &stderr); code != exitWarning || !strings.Contains(out.String(), "(integer-division)") {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != src {
		t.Fatalf("source=%s err=%v", got, err)
	}
}

func TestDictSortIsOptInAndPreservesOrderByDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d_test.star")
	src := []byte("\"\"\"Stage order fixture.\"\"\"\n\nSTAGES = {\"build\": 1, \"test\": 2, \"deploy\": 3}\n\ndef test_order():\n    \"\"\"Keep stage order.\"\"\"\n    assert.eq(STAGES.keys(), [\"build\", \"test\", \"deploy\"])\n")
	if err := os.WriteFile(path, src, 0644); err != nil {
		t.Fatal(err)
	}
	assertStarlarkTestPasses(t, path, src)
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--fix", path}, nil, &out, &stderr); code != exitOK {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, src) {
		t.Fatalf("default fix changed dict order: %s", got)
	}
	assertStarlarkTestPasses(t, path, got)
	out.Reset()
	stderr.Reset()
	if code := RunWithIO(context.Background(), []string{"--disable=all", "--enable=unsorted-dict-items", "--fix", path}, nil, &out, &stderr); code != exitOK {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got, src) || !strings.Contains(string(got), "\"deploy\"") || strings.Index(string(got), "\"deploy\"") > strings.Index(string(got), "\"test\"") {
		t.Fatalf("explicit opt-in did not sort: %s stdout=%s stderr=%s", got, out.String(), stderr.String())
	}
}

func TestRuleFlagSelectionFollowsArgumentOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.bzl")
	if err := os.WriteFile(path, []byte("def f():\n    print(\"hello\")\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		flags []string
		want  bool
	}{
		{[]string{"--disable=all", "--enable=print"}, true},
		{[]string{"--enable=print", "--disable=all"}, false},
		{[]string{"--disable=all", "--enable=print", "--disable=print"}, false},
	} {
		var out, stderr bytes.Buffer
		args := append(append([]string{}, tc.flags...), path)
		code := RunWithIO(context.Background(), args, nil, &out, &stderr)
		wantCode := exitOK
		if tc.want {
			wantCode = exitWarning
		}
		if code != wantCode {
			t.Errorf("%v: exit=%d want %d stderr=%s", tc.flags, code, wantCode, stderr.String())
		}
		if got := strings.Contains(out.String(), "print"); got != tc.want {
			t.Errorf("%v: stdout=%q stderr=%q", tc.flags, out.String(), stderr.String())
		}
	}
}

func TestPortableUnusedVariableStillReports(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generic.star")
	if err := os.WriteFile(path, []byte("def f():\n    unused = 1\n    return 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--disable=all", "--enable=unused-variable", path}, nil, &out, &stderr); code != exitWarning {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
	if !strings.Contains(out.String(), "unused-variable") {
		t.Fatalf("missing portable warning: stdout=%s stderr=%s", out.String(), stderr.String())
	}
}

func TestEnableDisableFlagsPreserveOrderAndSkipOtherValues(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "--disable=unused-variable")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(dir, "a.star")
	if err := os.WriteFile(srcPath, []byte("def f():\n    unused = 1\n    return 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, stderr bytes.Buffer
	args := []string{"--disable=all", "--enable", "unused-variable", "--config", cfgPath, srcPath}
	if code := RunWithIO(context.Background(), args, nil, &out, &stderr); code != exitWarning {
		t.Fatalf("exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitWarning, out.String(), stderr.String())
	}
	if !strings.Contains(out.String(), "unused-variable") {
		t.Fatalf("expected unused-variable finding, got stdout:\n%s", out.String())
	}
}

func TestGenericUnusedLoadIsNotAutofixed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generic.star")
	src := []byte("load(\"side_effect.star\", \"unused\")\n")
	if err := os.WriteFile(path, src, 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--disable=all", "--enable=load", "--fix", path}, nil, &out, &stderr); code != exitWarning || !strings.Contains(out.String(), "load") {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, src) {
		t.Fatalf("generic load was removed: %s", got)
	}
}

// record and enum make types in Buck2, and its prelude names those in UpperCamelCase.
// Neither is in the Starlark spec, and Bazel has neither.
func TestNamesOfBuck2Types(t *testing.T) {
	const types = "Phase = enum(\"low\", \"high\")\n_Tide = record(height = int)\nBadName = 1\n"
	for _, tc := range []struct {
		file, dialect, src, want string
	}{
		{"a.bzl", "buck2", types, "3:1"},
		{"a.bxl", "", types, "3:1"},
		{"a.bzl", "", types, "1:1 2:1 3:1"},
		{"a.star", "", types, "1:1 2:1 3:1"},
		{"a.bzl", "buck2", "X = 1; Tide = (\n    record(a = int)\n)\n", ""},
		{"a.bzl", "buck2", "Tide: type = record(a = int)\n", ""},
		{"a.bzl", "buck2", "Bad_Name = record(a = int)\nbadName = enum(\"a\")\n", "1:1 2:1"},
		{"a.bzl", "buck2", "Tide, Moon = record(a = int), 1\n", "1:1 1:7"},
		{"a.bzl", "buck2", "Tide = record(a = int)(a = 1)\nMoon = x.record()\nSun = [record()]\n", "1:1 2:1 3:1"},
		{"a.bzl", "buck2", "load(\":b.bzl\", \"record\")\nTide = record(a = int)\nPhase = enum(\"a\")\n", "2:1"},
		{"a.bzl", "buck2", "Tide = record(a = int)\ndef f(records):\n    return [record for record in records]\n", ""},
		{"a.bzl", "buck2", "def f(record):\n    Tide = record(1)\n    return Tide\n", "2:5"},
		{"a.bzl", "buck2", "def enum(*args):\n    return args\nPhase = enum(\"a\")\n", "3:1"},
	} {
		path := filepath.Join(t.TempDir(), tc.file)
		if err := os.WriteFile(path, []byte(tc.src), 0o644); err != nil {
			t.Fatal(err)
		}
		args := []string{"--disable=all", "--enable=name-conventions", path}
		if tc.dialect != "" {
			args = append([]string{"--dialect=" + tc.dialect}, args...)
		}
		var out, stderr bytes.Buffer
		RunWithIO(t.Context(), args, nil, &out, &stderr)
		var places []string
		for line := range strings.Lines(out.String()) {
			if rest, ok := strings.CutPrefix(line, path+":"); ok {
				place, _, _ := strings.Cut(rest, ": ")
				places = append(places, place)
			}
		}
		if got := strings.Join(places, " "); got != tc.want || stderr.Len() != 0 {
			t.Errorf("%s --dialect=%s: %q: got %q, want %q: %s%s", tc.file, tc.dialect, tc.src, got, tc.want, out.String(), stderr.String())
		}
	}
}

func TestUnusedVariableComprehensionSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.bzl")
	if err := os.WriteFile(path, []byte("def f(items):\n    return [items for items in items]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--disable=all", "--enable=unused-variable", path}, nil, &out, &stderr); code != exitOK {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
}
