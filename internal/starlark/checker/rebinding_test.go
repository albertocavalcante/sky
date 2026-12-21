package checker

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// kindDiagnostics checks src with the options the Bazel dialect gives a file
// of the given kind, with unused-binding reports on.
func kindDiagnostics(t *testing.T, kind filekind.Kind, src string) []Diagnostic {
	t.Helper()
	env, ok := predeclared.Provider{}.Environment("bazel", kind)
	if !ok {
		t.Fatalf("no bazel environment for kind %v", kind)
	}
	opts := DefaultOptions().WithEnvironment(env)
	opts.ReportUnused = true
	diags, err := New(opts).CheckFile("test", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile: %v", err)
	}
	return diags
}

func TestDuplicateNameInOneLoad(t *testing.T) {
	tests := []struct {
		name string
		kind filekind.Kind
		src  string
		want int   // expected errors
		col  int32 // column of the second name, for BUILD and WORKSPACE
	}{
		{"BUILD same name twice", filekind.KindBUILD, "load(\":a.bzl\", \"f\", \"f\")\nf()\n", 1, 22},
		{"BUILD alias collides", filekind.KindBUILD, "load(\":a.bzl\", \"f\", f = \"g\")\nf()\n", 1, 21},
		{"WORKSPACE same name twice", filekind.KindWORKSPACE, "load(\":a.bzl\", \"f\", \"f\")\nf()\n", 1, 22},
		{"WORKSPACE alias collides", filekind.KindWORKSPACE, "load(\":a.bzl\", \"f\", f = \"g\")\nf()\n", 1, 21},
		{"bzl is reported once, by the resolver", filekind.KindBzl, "load(\":a.bzl\", \"f\", \"f\")\nf()\n", 1, 22},
		{"BUILD empty names are left to the resolver", filekind.KindBUILD, "load(\":a.bzl\", \"\", \"\")\n", 2, 0},
		{"BUILD distinct names", filekind.KindBUILD, "load(\":a.bzl\", \"f\", \"g\")\nf()\ng()\n", 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var errs []Diagnostic
			for _, d := range kindDiagnostics(t, tc.kind, tc.src) {
				if d.Severity == SeverityError {
					errs = append(errs, d)
				}
			}
			if len(errs) != tc.want {
				t.Fatalf("errors = %+v, want %d", errs, tc.want)
			}
			if tc.want == 1 && !strings.Contains(errs[0].Message, "cannot reassign top-level f") {
				t.Errorf("message = %q", errs[0].Message)
			}
			if tc.want == 1 && tc.kind != filekind.KindBzl && (errs[0].Pos.Line != 1 || errs[0].Pos.Col != tc.col) {
				t.Errorf("position = %d:%d, want 1:%d", errs[0].Pos.Line, errs[0].Pos.Col, tc.col)
			}
		})
	}
}

// Each case must report exactly one unused load at 1:17, through the real
// BUILD and WORKSPACE options. They pin the loads and stores guards in
// findUnusedBindings and LoadBindsGlobally in both environments.
func TestUnusedLoadWithRebinding(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{"second load of the same name is the only read target", "load(\":a.bzl\", \"f\")\nload(\":b.bzl\", \"f\")\n"},
		{"assignment after a load is not a read", "load(\":b.bzl\", \"x\")\nx = 1\n"},
	}
	for _, tc := range tests {
		for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindWORKSPACE} {
			t.Run(kind.String()+" "+tc.name, func(t *testing.T) {
				var unused []Diagnostic
				for _, d := range kindDiagnostics(t, kind, tc.src) {
					if d.Code == "unused" {
						unused = append(unused, d)
					}
				}
				if len(unused) != 1 || unused[0].Pos.Line != 1 || unused[0].Pos.Col != 17 {
					t.Fatalf("unused = %+v, want one at 1:17", unused)
				}
			})
		}
	}
}

// Bazel evaluates print(x) before x = 2 and fails at runtime, so the
// checker reports x as undefined even though BUILD files allow rebinding.
func TestUseBeforeRebindingIsUndefined(t *testing.T) {
	for _, d := range kindDiagnostics(t, filekind.KindBUILD, "print(x)\nx = 2\n") {
		if d.Code == "undefined" && d.Severity == SeverityError && d.Pos.Line == 1 && d.Message == "undefined: x" {
			return
		}
	}
	t.Fatal("no undefined: x error at line 1")
}
