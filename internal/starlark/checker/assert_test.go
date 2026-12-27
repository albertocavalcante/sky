package checker

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectnames"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestAssertReservedByDialect(t *testing.T) {
	// Every identifier position where assert must be rejected, plus load(..., ok = "assert")
	// where "assert" is a string literal and must NOT be flagged.
	src := strings.Join([]string{
		`load("//a:b.bzl", ok = "assert")`,
		`load("//a:c.bzl", assert = "x")`,
		`load("//a:d.bzl", "assert")`,
		`def assert(x):`,
		`    return x`,
		`def f(assert):`,
		`    return assert`,
		`def g(x):`,
		`    assert = 1`,
		`    x(assert = 2)`,
		`    return x.assert + assert + ok`,
	}, "\n") + "\n"

	// Expected lines with rejected-syntax diagnostics for assert as a name:
	// line 2: load(..., assert = "x")
	// line 3: load(..., "assert")
	// line 4: def assert(x)
	// line 6: def f(assert)
	// line 7: return assert
	// line 9: assert = 1
	// line 10: x(assert = 2)
	// line 11: x.assert and + assert (two hits)
	wantLines := []int{2, 3, 4, 6, 7, 9, 10, 11, 11}

	// Bazel and Buck2 reject every identifier use of assert.
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
	}{
		{"bazel", filekind.KindBzl},
		{"buck2", filekind.KindBzl},
	} {
		t.Run(tc.dialect, func(t *testing.T) {
			env, ok := (predeclared.Provider{}).Environment(tc.dialect, tc.kind)
			if !ok {
				t.Fatalf("missing environment for %s", tc.dialect)
			}
			opts := DefaultOptions().WithEnvironment(env)
			diags, err := New(opts).CheckFile("defs.bzl", []byte(src))
			if err != nil {
				t.Fatal(err)
			}
			var gotLines []int
			for _, d := range diags {
				if d.Code == "rejected-syntax" && strings.Contains(d.Message, `"assert"`) {
					gotLines = append(gotLines, int(d.Pos.Line))
				}
			}
			if len(gotLines) != len(wantLines) {
				t.Fatalf("%s: got assert rejected-syntax lines %v, want %v\nall diags: %+v", tc.dialect, gotLines, wantLines, diags)
			}
			for i := range wantLines {
				if gotLines[i] != wantLines[i] {
					t.Errorf("%s: hit %d on line %d, want %d", tc.dialect, i, gotLines[i], wantLines[i])
				}
			}
		})
	}

	// Plain Starlark and skytest allow assert as an identifier.
	for _, tc := range []struct {
		name string
		src  string
		opts Options
	}{
		{"starlark", "assert = 1\nx = assert\n", DefaultOptions()},
		{"skytest", "def test_ok():\n    assert.eq(1, 1)\n", Options{Predeclared: map[string]bool{"assert": true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diags, err := New(tc.opts).CheckFile("a.star", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range diags {
				if d.Code == "rejected-syntax" {
					t.Errorf("%s: unexpected rejected-syntax: %+v", tc.name, d)
				}
			}
		})
	}

	// Dialect files: java and rust reserve assert; go (including Tilt) does not.
	var files []*dialectfile.File
	for _, text := range []string{
		`dialect(name = "java_d", implementation = "java")`,
		`dialect(name = "rust_d", implementation = "rust")`,
		`dialect(name = "go_d", implementation = "go")`,
	} {
		f, err := dialectfile.Parse("d.pyi", []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	set, err := dialectfile.NewSet(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	prov := dialectnames.Provider{Set: set}
	for _, tc := range []struct {
		dialect    string
		wantReject bool
	}{
		{"java_d", true},
		{"rust_d", true},
		{"go_d", false},
	} {
		t.Run(tc.dialect, func(t *testing.T) {
			env, ok := prov.Environment(tc.dialect, filekind.KindStarlark)
			if !ok {
				t.Fatalf("missing dialect %s", tc.dialect)
			}
			if env.Syntax.ReservesAssert != tc.wantReject {
				t.Fatalf("%s ReservesAssert = %v, want %v", tc.dialect, env.Syntax.ReservesAssert, tc.wantReject)
			}
			diags, err := New(DefaultOptions().WithEnvironment(env)).CheckFile("a.star", []byte("assert = 1\n"))
			if err != nil {
				t.Fatal(err)
			}
			hasReject := false
			for _, d := range diags {
				if d.Code == "rejected-syntax" && strings.Contains(d.Message, `"assert"`) {
					hasReject = true
				}
			}
			if hasReject != tc.wantReject {
				t.Errorf("%s: hasReject=%v, want %v (diags=%+v)", tc.dialect, hasReject, tc.wantReject, diags)
			}
		})
	}
}
