package checker

import (
	"strings"

	"go.starlark.net/syntax"
	"testing"
)

func checkSrc(t *testing.T, src string) []Diagnostic {
	t.Helper()
	diags, err := New(DefaultOptions()).CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}
	return diags
}

func TestChecker_ChrOrdSetDefined(t *testing.T) {
	for _, d := range checkSrc(t, "x = chr(65)\ny = ord(\"A\")\nz = set([1])\n") {
		if d.Code == "undefined" {
			t.Errorf("unexpected undefined: %v", d)
		}
	}
}

func TestChecker_ClosureCaptureNotUnused(t *testing.T) {
	src := "def f(p):\n    x = 1\n    def g():\n        return x\n    return g\n"
	for _, d := range checkSrc(t, src) {
		if d.Code == "unused" {
			t.Errorf("unexpected unused: %v", d)
		}
	}
}

// A plain reassignment writes the variable; it must not count as a read.
func TestChecker_ReassignedButNeverReadIsUnused(t *testing.T) {
	srcs := map[string]string{
		"simple":   "def f():\n    x = 1\n    x = 2\n",
		"tuple":    "def f():\n    x = 1\n    x, y = 2, 3\n    return y\n",
		"loop var": "def f(xs):\n    x = 1\n    for x in xs:\n        pass\n",
	}
	for name, src := range srcs {
		t.Run(name, func(t *testing.T) {
			var found bool
			for _, d := range checkSrc(t, src) {
				if d.Code == "unused" && d.Message == `local variable "x" is assigned but never used` {
					found = true
				}
			}
			if !found {
				t.Errorf("expected unused diagnostic for x in:\n%s", src)
			}
		})
	}
}

// Any read of the name still counts, including augmented assignment and
// subscript stores, which read the variable first.
func TestChecker_ReassignedAndReadNotUnused(t *testing.T) {
	srcs := []string{
		"def f():\n    x = 1\n    x = 2\n    return x\n",
		"def f():\n    x = 1\n    x += 1\n",
		"def f():\n    x = []\n    x[0] = 1\n",
		"def f():\n    x = 1\n    x = x + 1\n    return x\n",
	}
	for _, src := range srcs {
		for _, d := range checkSrc(t, src) {
			if d.Code == "unused" {
				t.Errorf("unexpected unused %v in:\n%s", d, src)
			}
		}
	}
}

func TestChecker_ParamsAndLoopVarsNotUnused(t *testing.T) {
	src := "def f(a, b=1, *args, **kw):\n    for i in range(3):\n        pass\n    return [1 for j in range(2)]\n"
	for _, d := range checkSrc(t, src) {
		if d.Code == "unused" {
			t.Errorf("unexpected unused: %v", d)
		}
	}
}

func TestIssue215OptionsAndUnused(t *testing.T) {
	opts := DefaultOptions()
	opts.Predeclared["host"] = true
	c := New(opts)
	delete(opts.Predeclared, "host")
	diags, err := c.CheckFile("x.star", []byte("host()\ndef f():\n    def inner(): pass\n    inner = 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		if d.Code == "undefined" {
			t.Errorf("options alias: %+v", d)
		}
		if d.Code == "unused" && d.End == d.Pos {
			t.Errorf("empty range: %+v", d)
		}
	}
	found := false
	for _, d := range diags {
		if d.Code == "unused" && strings.Contains(d.Message, "inner") {
			found = true
		}
	}
	if !found {
		t.Errorf("unused nested binding missed: %+v", diags)
	}
}

func TestIssue215FileOptionsAndLoadDiagnostics(t *testing.T) {
	opts := DefaultOptions()
	opts.FileOptions = &syntax.FileOptions{Set: true, TopLevelControl: true}
	c := New(opts)
	opts.FileOptions.TopLevelControl = false
	got, err := c.CheckFile("BUILD", []byte("load(\"//:defs.bzl\", \"unused\")\nfor x in [1]:\n    print(x)\n"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range got {
		if d.Severity == SeverityError {
			t.Errorf("unexpected error: %+v", d)
		}
		if d.Code == "unused" && strings.Contains(d.Message, "loaded symbol") {
			found = true
			if d.End == d.Pos {
				t.Error("missing end")
			}
		}
	}
	if !found {
		t.Errorf("missing unused load: %+v", got)
	}
}

func TestIssue215UndefinedDiagnosticEnd(t *testing.T) {
	got := checkSrc(t, "missing\n")
	if len(got) != 1 || got[0].Code != "undefined" || got[0].End.Col-got[0].Pos.Col != int32(len("missing")) {
		t.Fatalf("diagnostics = %+v", got)
	}
}

func TestCheckFileAcceptsLeadingBOM(t *testing.T) {
	for _, d := range checkSrc(t, "\ufeffx = 1\n") {
		if d.Code == "parse-error" {
			t.Fatalf("BOM produced parse error: %+v", d)
		}
	}
}

func TestBOMDiagnosticColumns(t *testing.T) {
	diags := checkSrc(t, "\ufeffmissing\nother_missing\n")
	if len(diags) != 2 {
		t.Fatalf("diagnostics=%+v", diags)
	}
	if diags[0].Pos.Col != 2 || diags[0].End.Col != 9 || diags[1].Pos.Col != 1 {
		t.Fatalf("diagnostics=%+v", diags)
	}
}
