package formatter_test

import (
	"errors"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

func TestEngines_RegistersBothEngines(t *testing.T) {
	engines := formatter.Engines()
	if _, ok := engines["buildtools"]; !ok {
		t.Errorf("Engines() missing buildtools")
	}
	if _, ok := engines["cst"]; !ok {
		t.Errorf("Engines() missing cst")
	}
}

func TestEnginesHandleUnicodeAfterBackslash(t *testing.T) {
	for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
		t.Run(engine.Name(), func(t *testing.T) {
			// Invalid escapes must return an error rather than panic.
			if _, err := engine.Format([]byte("x = \"\\雪\"\n"), "test.bzl", filekind.KindBzl); err == nil {
				t.Fatal("expected invalid escape to be rejected")
			}
			for _, src := range []string{
				"x = r\"\\雪\"\n", "x = r'\"\\雪'\n", "x = r'''\\雪'''\n",
				"x = \"\\\\雪\"\n", "x = \"雪\"\n", "x = 1  # \\雪\n",
			} {
				if _, err := engine.Format([]byte(src), "test.bzl", filekind.KindBzl); err != nil {
					t.Fatalf("valid source %q: %v", src, err)
				}
			}
			// Uppercase raw prefixes are accepted by the CST parser. Buildtools
			// may reject them, but neither engine may panic while handling them.
			for _, src := range []string{"x = R\"\\雪\"\n", "x = R'\"\\雪'\n"} {
				_, panicked, err := safeFormat(engine, []byte(src), "test.bzl", filekind.KindBzl)
				if panicked != nil || (engine == formatter.CST && err != nil) {
					t.Fatalf("raw source %q: panic %v, error %v", src, panicked, err)
				}
			}
		})
	}
}

func TestEnginesRejectInvalidUTF8(t *testing.T) {
	for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
		t.Run(engine.Name(), func(t *testing.T) {
			for _, src := range [][]byte{
				[]byte("a = 'single \"q\"'\nb = \"tab\\\xc4\xc6yt nl\\n bs\\\\ q\\\"\"\nc = '''triple\nline'''\nd = r'raw\\d'\ne = 'it\\'s'\n"),
				[]byte("x = 1 # \xff\n"),
			} {
				out, err := engine.Format(src, "test.bzl", filekind.KindBzl)
				if err == nil || !strings.Contains(err.Error(), "invalid UTF-8") || out != nil {
					t.Fatalf("invalid UTF-8: output %q, error %v", out, err)
				}
			}
			for _, src := range []string{"x = \"café 雪 😀\"\n", "x = \"\\xc4\\xc6\"\n"} {
				if _, err := engine.Format([]byte(src), "test.bzl", filekind.KindBzl); err != nil {
					t.Fatalf("valid source %q: %v", src, err)
				}
			}
		})
	}
}

func TestDefault_IsBuildtools(t *testing.T) {
	// Default must remain buildtools during the migration period. Flip
	// this assertion deliberately when you flip Default.
	if formatter.Default.Name() != "buildtools" {
		t.Errorf("Default.Name() = %q, want buildtools (migration not yet complete)", formatter.Default.Name())
	}
}

func TestBuildtoolsEngine_FormatsBUILDFile(t *testing.T) {
	src := []byte(`cc_library(name="foo",srcs=["a.c"])
`)
	out, err := formatter.Buildtools.Format(src, "BUILD", filekind.KindBUILD)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !strings.Contains(string(out), "name = \"foo\"") {
		t.Errorf("buildtools output missing canonical spacing:\n%s", out)
	}
}

// Buildtools has emitted a trailing comma outside tuple parentheses, making
// its own formatted output unparsable. A successful format must be safe to
// write, even when the upstream printer has this bug.
func TestBuildtoolsEngine_DoesNotReturnUnparseableOutput(t *testing.T) {
	inputs := []string{
		"x[1, # d\n2]\n",
		"0[\"\",#\n0]",
		"f(x[1, # d\n2])\n",
	}
	for _, kind := range propertyKinds {
		for _, input := range inputs {
			t.Run(string(kind.kind)+"/"+input, func(t *testing.T) {
				src := []byte(input)
				if _, err := oracleParse(src, kind.path, kind.kind); err != nil {
					t.Fatalf("invalid regression fixture: %v", err)
				}
				out, err := formatter.Buildtools.Format(src, kind.path, kind.kind)
				if err != nil {
					if !errors.Is(err, formatter.ErrInvalidFormattedOutput) {
						t.Fatalf("unexpected error: %v", err)
					}
					if out != nil {
						t.Fatalf("returned output alongside error: %q", out)
					}
					return
				}
				checkOutputParses(t, formatter.Buildtools, src, out, kind.kind)
			})
		}
	}
}

func TestCSTEngine_FormatsBUILDFile(t *testing.T) {
	src := []byte(`cc_library(name = "foo", srcs = ["a.c"])
`)
	out, err := formatter.CST.Format(src, "BUILD", filekind.KindBUILD)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("cst returned empty output for valid BUILD")
	}
}

func TestCSTEngine_FormatsStarlarkFile(t *testing.T) {
	src := []byte(`x = 1
`)
	out, err := formatter.CST.Format(src, "foo.star", filekind.KindStarlark)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if string(out) != "x = 1\n" {
		t.Errorf("cst neutral output changed simple file: %q", out)
	}
}

func TestCSTEngine_FormatsBUCKThroughBuildifier(t *testing.T) {
	// Buck2 files route through buck2-cst-go/format/buildifier — the
	// same 7 dialect-agnostic passes as the Bazel path, sourced from
	// starlark-refactor-go.
	//
	// Canonical short call must round-trip unchanged.
	src := []byte(`cxx_library(name = "foo")
`)
	out, err := formatter.CST.Format(src, "BUCK", filekind.KindBUCK)
	if err != nil {
		t.Fatalf("CST.Format(BUCK) err = %v", err)
	}
	if string(out) != string(src) {
		t.Errorf("buck2 buildifier mutated canonical BUCK file: got %q, want %q", out, src)
	}
}

func TestCSTEngine_FormatsBUCKAppliesDialectAgnosticPasses(t *testing.T) {
	// A BUCK file that has multiple buildifier-detectable issues
	// should be cleaned up: load symbols sorted, attribute kwargs
	// reordered (name first), trailing comma added on the multi-line
	// list. Proves the pipeline (not just Neutral) ran.
	src := []byte(`load("@prelude//:rules.bzl", "cxx_library", "cxx_binary")

cxx_binary(
    deps = [
        ":bar",
        ":foo"
    ],
    name = "main",
    srcs = ["main.cpp"],
)
`)
	want := []byte(`load("@prelude//:rules.bzl", "cxx_binary", "cxx_library")

cxx_binary(
    name = "main",
    srcs = ["main.cpp"],
    deps = [
        ":bar",
        ":foo",
    ],
)
`)
	out, err := formatter.CST.Format(src, "BUCK", filekind.KindBUCK)
	if err != nil {
		t.Fatalf("CST.Format(BUCK) err = %v", err)
	}
	if string(out) != string(want) {
		t.Errorf("buck2 buildifier didn't apply expected refactors.\n--- got:\n%s\n--- want:\n%s", out, want)
	}
}

func TestEngine_NamesAreDistinct(t *testing.T) {
	if formatter.Buildtools.Name() == formatter.CST.Name() {
		t.Errorf("engine Names collide: both report %q", formatter.Buildtools.Name())
	}
}

// TestCSTEngine_SortsLoadsAndAttrs is the headline "the new engine is
// doing real work" test. After porting buildifier's NamePriority table
// verbatim, CST now reorders rule kwargs per upstream's per-rule + global
// priorities. Expected ordering for cc_library kwargs:
//   - name (priority -99) first
//   - srcs (priority -90)
//   - deps (priority +4) last among the three
func TestCSTEngine_SortsLoadsAndAttrs(t *testing.T) {
	src := []byte(`load("@b", "y", "x")
load("@a", "n", "m")

cc_library(deps = [], name = "foo", srcs = ["a.c"])
`)
	out, err := formatter.CST.Format(src, "BUILD.bazel", filekind.KindBUILD)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	want := `load("@a", "m", "n")
load("@b", "x", "y")

cc_library(name = "foo", srcs = ["a.c"], deps = [])
`
	if string(out) != want {
		t.Errorf("CST output:\n%s\nwant:\n%s", out, want)
	}
}

func TestFormatWith_DelegatesToEngine(t *testing.T) {
	src := []byte("x = 1\n")
	out, err := formatter.FormatWith(formatter.CST, src, "x.star", filekind.KindStarlark)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if string(out) != "x = 1\n" {
		t.Errorf("FormatWith(CST, …) = %q", out)
	}
}

func TestRepoVendorKeepGenericFormatting(t *testing.T) {
	src := []byte("repo(  name = \"x\"  )\n")
	for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
		for _, kind := range []filekind.Kind{filekind.KindREPO, filekind.KindVENDOR} {
			want, err := engine.Format(src, "REPO.bazel", filekind.KindStarlark)
			if err != nil {
				t.Fatal(err)
			}
			got, err := engine.Format(src, "REPO.bazel", kind)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Errorf("%s %s = %q, want %q", engine.Name(), kind, got, want)
			}
		}
	}
}

func TestCSTRejectsSyntaxErrors(t *testing.T) {
	for _, kind := range []filekind.Kind{filekind.KindStarlark, filekind.KindBUILD, filekind.KindBUCK, filekind.KindMODULE, filekind.KindBzl} {
		out, err := formatter.CST.Format([]byte("x = [1, 2\n"), "broken", kind)
		if err == nil || out != nil || !strings.Contains(err.Error(), "syntax error") {
			t.Errorf("%s: got %q, %v", kind, out, err)
		}
	}
}

func TestCSTFinalNewline(t *testing.T) {
	for _, kind := range []filekind.Kind{filekind.KindStarlark, filekind.KindBUILD, filekind.KindBUCK, filekind.KindMODULE, filekind.KindBzl} {
		for _, src := range []string{"x = 1", "x = 1\n", "x = 1\n\n"} {
			out, err := formatter.CST.Format([]byte(src), "file", kind)
			if err != nil || string(out) != "x = 1\n" {
				t.Errorf("%s: %q -> %q, %v", kind, src, out, err)
			}
		}
	}
	out, err := formatter.CST.Format(nil, "empty.star", filekind.KindStarlark)
	if err != nil || len(out) != 0 {
		t.Errorf("empty -> %q, %v", out, err)
	}
}

func TestBuildtoolsTabIndentationError(t *testing.T) {
	for _, source := range []string{"def f(a):\n\treturn a\n", "def f(a):\n    if a:\n\treturn a\n"} {
		out, err := formatter.Buildtools.Format([]byte(source), "test.star", filekind.KindStarlark)
		if err == nil || out != nil || !strings.Contains(err.Error(), "tab indentation") {
			t.Errorf("%q: %q, %v", source, out, err)
		}
	}
}

func TestCSTWhitespaceOnlyIsCanonical(t *testing.T) {
	for _, kind := range propertyKinds {
		for _, input := range []string{" ", "\t\r\n ", "\n\n", ""} {
			out, err := formatter.CST.Format([]byte(input), kind.path, kind.kind)
			if err != nil || len(out) != 0 {
				t.Errorf("%s %q: got %q, %v", kind.kind, input, out, err)
			}
		}
	}
}

func TestCSTRejectsInvalidUTF8Identifier(t *testing.T) {
	if out, err := formatter.CST.Format([]byte{0xea}, "BUILD", filekind.KindBUILD); err == nil || out != nil {
		t.Fatalf("got %q, %v; want an error without output", out, err)
	}
}

func TestCSTCanonicalizesTrailingWhitespaceWithoutNewline(t *testing.T) {
	for _, kind := range propertyKinds {
		for _, input := range []string{"0 ", "x = 1\t", "# comment  "} {
			out, err := formatter.CST.Format([]byte(input), kind.path, kind.kind)
			if err != nil || strings.HasSuffix(string(out), " \n") || strings.HasSuffix(string(out), "\t\n") {
				t.Fatalf("%s %q: got %q, %v", kind.kind, input, out, err)
			}
			again, err := formatter.CST.Format(out, kind.path, kind.kind)
			if err != nil || string(again) != string(out) {
				t.Errorf("%s %q: second format = %q, %v; first %q", kind.kind, input, again, err, out)
			}
		}
	}
}

func TestCSTUnicodeIdentifiers(t *testing.T) {
	if out, err := formatter.CST.Format([]byte("ާ0"), "BUILD", filekind.KindBUILD); err == nil || out != nil {
		t.Fatalf("combining mark identifier: got %q, %v", out, err)
	}
	if out, err := formatter.CST.Format([]byte("α = 1\n"), "BUILD", filekind.KindBUILD); err != nil || string(out) != "α = 1\n" {
		t.Fatalf("Unicode letter identifier: got %q, %v", out, err)
	}
}

func TestBuckLabelsRetainTargetNames(t *testing.T) {
	src := []byte(`cxx_library(
    name = "x",
    deps = ["//lib/foo:foo", "@cell//lib/foo:foo", "cell//lib/foo:foo"],
)
`)
	for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
		t.Run(engine.Name(), func(t *testing.T) {
			out, err := engine.Format(src, "BUCK", filekind.KindBUCK)
			if err != nil {
				t.Fatal(err)
			}
			for _, label := range []string{`"//lib/foo:foo"`, `"@cell//lib/foo:foo"`, `"cell//lib/foo:foo"`} {
				if !strings.Contains(string(out), label) {
					t.Errorf("Buck target %s missing from %s", label, out)
				}
			}
			if engine.Name() == "buildtools" {
				// Generic rewrites preserve explicit ordering instead of
				// assuming Bazel's target attribute sorting semantics.
				if strings.Index(string(out), `"//lib/foo:foo"`) > strings.Index(string(out), `"@cell//lib/foo:foo"`) {
					t.Errorf("Buck dependency order changed: %s", out)
				}
			}
		})
	}
	out, err := formatter.Buildtools.Format(src, "BUILD", filekind.KindBUILD)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"//lib/foo"`) || strings.Contains(string(out), `"//lib/foo:foo"`) {
		t.Fatalf("Bazel label normalization was lost: %s", out)
	}
}

func TestFormatterPreservesNotComparisonMeaning(t *testing.T) {
	for _, tc := range []struct {
		expr string
		b    starlark.Value
	}{
		{"not not a in b", starlark.NewList([]starlark.Value{starlark.MakeInt(2)})},
		{"not not a not in b", starlark.NewList([]starlark.Value{starlark.MakeInt(1)})},
		{"not not a == b", starlark.MakeInt(2)},
		{"not not a < b", starlark.MakeInt(2)},
		{"not a in b", starlark.NewList([]starlark.Value{starlark.MakeInt(2)})},
		{"not (a == b)", starlark.MakeInt(2)},
	} {
		for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
			t.Run(tc.expr+"/"+engine.Name(), func(t *testing.T) {
				src := []byte("result = " + tc.expr + "\n")
				eval := func(code []byte) (starlark.Value, error) {
					globals, err := starlark.ExecFileOptions(&syntax.FileOptions{}, &starlark.Thread{}, "test.star", code, starlark.StringDict{"a": starlark.MakeInt(1), "b": tc.b})
					return globals["result"], err
				}
				want, err := eval(src)
				if err != nil {
					t.Fatalf("input evaluation: %v", err)
				}
				out, err := engine.Format(src, "test.star", filekind.KindStarlark)
				if err != nil {
					// A formatter unable to preserve the binding must refuse
					// to return a writable result.
					if !errors.Is(err, formatter.ErrInvalidFormattedOutput) || !strings.Contains(err.Error(), "not/comparison binding") || out != nil || !strings.HasPrefix(tc.expr, "not not") {
						t.Fatalf("unexpected formatting refusal: %q (%v)", out, err)
					}
					return
				}
				got, err := eval(out)
				if err != nil {
					t.Fatalf("output evaluation: %v; source=%s", err, out)
				}
				equal, err := starlark.Equal(want, got)
				if err != nil || !equal {
					t.Fatalf("formatted %q into %q: %v became %v (%v)", src, out, want, got, err)
				}
			})
		}
	}
}

func TestBuildtoolsRefusesUnverifiableComparisonInDialectFile(t *testing.T) {
	src := []byte("x = {1, 2}\ndef f(a, b):\n    return not not a in b\n")
	out, err := formatter.Buildtools.Format(src, "test.bzl", filekind.KindBzl)
	if out != nil || !errors.Is(err, formatter.ErrInvalidFormattedOutput) || !strings.Contains(err.Error(), "cannot verify not/comparison binding") {
		t.Fatalf("expected explicit refusal, got %q (%v)", out, err)
	}
	// The keyword must be an actual token. A string or comment containing
	// "not" cannot trigger the guard on a dialect-specific file.
	src = []byte("x={1,2} # not a comparison\ny = \"not\"\n")
	if _, err := formatter.Buildtools.Format(src, "test.bzl", filekind.KindBzl); err != nil {
		t.Fatalf("comment/string false positive: %v", err)
	}
}

func TestBuildtoolsReportsUnsupportedGenericLiterals(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"x = b\"PK\"\n", "bytes literal"},
		{"x = 5.e10\n", "floating-point exponent"},
	} {
		_, err := formatter.Buildtools.Format([]byte(tc.src), "x.star", filekind.KindStarlark)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%q: %v", tc.src, err)
		}
		_, bazelErr := formatter.Buildtools.Format([]byte(tc.src), "x.bzl", filekind.KindBzl)
		if bazelErr == nil || strings.Contains(bazelErr.Error(), "unsupported generic Starlark") {
			t.Fatalf("Bazel changed: %v", bazelErr)
		}
	}
}
