package skycheck

import (
	"os"
	"slices"
	"testing"
)

const rejected = ":rejected-syntax"

// Each input is alone in its file. Bazel rejects the ones with findings when
// it loads the file, and accepts the others (#393).
func TestRun_BazelFileSyntax(t *testing.T) {
	const (
		def      = "def f():\n    pass\n"
		lambda   = "f = lambda: 1\n"
		star     = "print(*[1])\n"
		starStar = "print(**{\"sep\": \"a\"})\n"
		starVar  = "d = {}\nprint(**d)\n"
		load     = "load(\"//a:b.bzl\", _x = \"x\")\n"
		lateLoad = "x = 1\n" + load
		bytesLit = "x = b\"abc\"\n"
		ifStmt   = "if True:\n    print(1)\n"
		forStmt  = "for x in [1]:\n    print(x)\n"
		valid    = "x = [i for i in [1] if i]\nprint(x[0] if x else 2, sep = \"\")\n"
	)
	tests := []struct {
		file    string
		content string
		want    []string // line:code
	}{
		{"BUILD", ifStmt, []string{"1" + rejected}},
		{"BUILD", forStmt, []string{"1" + rejected}},
		{"BUILD", def, []string{"1" + rejected}},
		{"BUILD", lambda, []string{"1" + rejected}},
		// The rejected lambda is reported once, not again for its body.
		{"BUILD", "f = lambda: print(*[1])\n", []string{"1" + rejected}},
		{"BUILD", star, []string{"1" + rejected}},
		{"BUILD", starStar, []string{"1" + rejected}},
		{"BUILD", "print(\n    a = [\n        str(**{}),\n    ],\n)\n", []string{"3" + rejected}},
		{"BUILD", bytesLit, []string{"1" + rejected}},
		{"BUILD", lateLoad, nil},
		{"BUILD", valid, nil},
		// Only the outermost construct is reported, as in Bazel.
		{"BUILD", "def f(*args):\n    g = lambda: print(*args)\n    g()\n", []string{"1" + rejected}},

		{"BUILD", "def f():\n    " + load, []string{"1" + rejected}},

		{"WORKSPACE", ifStmt, []string{"1" + rejected}},
		{"WORKSPACE", def, []string{"1" + rejected}},
		{"WORKSPACE", starStar, []string{"1" + rejected}},
		{"WORKSPACE", "x = 1\nload(\"@ext//a:b.bzl\", _x = \"x\")\n", nil},
		{"WORKSPACE", bytesLit, []string{"1" + rejected}},

		{"MODULE.bazel", "if True:\n    " + load + "else:\n    load(\"//a:c.bzl\", _y = \"y\")\n", []string{"1" + rejected}},
		{"MODULE.bazel", "for x in [1]:\n    " + load, []string{"1" + rejected}},
		{"MODULE.bazel", def, []string{"1" + rejected}},
		{"MODULE.bazel", star, []string{"1" + rejected}},
		{"MODULE.bazel", starStar, nil},
		{"MODULE.bazel", starVar, []string{"2" + rejected}},
		{"MODULE.bazel", "print(**({\"sep\": \"a\"}))\n", nil},
		{"MODULE.bazel", bytesLit, []string{"1" + rejected}},
		{"MODULE.bazel", load, []string{"1" + rejected}},
		{"MODULE.bazel", "x = chr(65)\n", []string{"1:undefined"}},
		{"MODULE.bazel", valid, nil},
		{"deps.MODULE.bazel", load, []string{"1" + rejected}},
		{"REPO.bazel", def, []string{"1" + rejected}},
		{"REPO.bazel", starStar, []string{"1" + rejected}},
		{"REPO.bazel", load, []string{"1" + rejected}},
		{"REPO.bazel", ifStmt, []string{"1" + rejected}},
		{"REPO.bazel", bytesLit, []string{"1" + rejected}},
		{"VENDOR.bazel", def, []string{"1" + rejected}},
		{"VENDOR.bazel", load, []string{"1" + rejected}},
		{"VENDOR.bazel", forStmt, []string{"1" + rejected}},
		{"VENDOR.bazel", star, []string{"1" + rejected}},
		{"VENDOR.bazel", bytesLit, []string{"1" + rejected}},

		{"a.bzl", lateLoad, []string{"2" + rejected}},
		{"a.bzl", "\"\"\"Doc.\"\"\"\n\n\"more\"\n" + load, nil},
		{"a.bzl", "(\"doc\")\n" + load, nil},
		{"a.bzl", "x = 1\n\"text\"\n" + load, []string{"3" + rejected}},
		{"a.bzl", load + "def g():\n    return _x\n\nload(\"//:c.bzl\", \"c\")\nload(\"//:d.bzl\", \"d\")\n", []string{"5" + rejected, "6" + rejected}},
		{"a.bzl", def + "f2 = lambda *a, **k: f(*a, **k)\n", nil},
		{"a.bzl", bytesLit, []string{"1" + rejected}},
		{"a.bzl", "x = \"\\200\\377\"\n", nil},
		{"a.bzl", "x = \"\\400\"\n", []string{"1:parse-error"}},
		{"a.bzl", "x = \"\\x80\"\n", []string{"1:parse-error"}},
		{"a.bzl", "x = \"\\d\"\n", []string{"1:parse-error"}},
		{"BUILD", "x = \"\\200\\377\"\n", nil},
		{"MODULE.bazel", "x = \"\\200\\377\"\n", nil},
		{"WORKSPACE", "x = \"\\200\\377\"\n", nil},
		{"REPO.bazel", "x = \"\\200\\377\"\n", nil},
		{"VENDOR.bazel", "x = \"\\200\\377\"\n", nil},
		{"a.scl", lateLoad, []string{"2" + rejected}},
		{"a.scl", bytesLit, []string{"1" + rejected}},
		{"a.scl", "x = \"\\200\"\n", []string{"1:parse-error"}},
		// Buck2 .bzl files, which have all three, are checked as Bazel's,
		// so these are warnings like any other name the host may bind.
		{"a.bzl", "x = [bytes(\"a\"), chr(65), ord(\"a\")]\n", []string{"1:unknown-name", "1:unknown-name", "1:unknown-name"}},
		{"a.bzl", "def ord(c):\n    return c\n\nx = ord(\"a\")\n", nil},

		// Other files keep what go.starlark.net accepts.
		{"a.star", lateLoad + "y = [b\"abc\", bytes(\"a\"), chr(65), ord(\"a\")]\n", nil},
		{"a.star", "x = \"\\200\"\n", []string{"1:parse-error"}},
		{"a.bzl", ifStmt, []string{"1:resolve-error"}},
		{"a.star", forStmt, []string{"1:resolve-error"}},
		{"a.star", def + "f2 = lambda: 1\nprint(*[1], **{\"sep\": \"a\"})\n", nil},
		{"BUCK", "f = lambda: 1\nprint(*[1])\nx = b\"abc\"\ny = ord(\"a\")\n", nil},
		// Buck2 refuses def there too, and a bare * in a lambda.
		{"BUCK", def + "f2 = lambda *, a: a\n", []string{"1:rejected-syntax", "3:rejected-syntax"}},
	}
	for _, tt := range tests {
		t.Run(tt.file+" "+tt.content, func(t *testing.T) {
			code, found := runJSON(t, map[string]string{tt.file: tt.content})
			var got, want []string
			for _, f := range found {
				if f.code != "unused" { // loads in the fixtures bind unused names
					got = append(got, f.String())
				}
			}
			for _, w := range tt.want {
				want = append(want, tt.file+":"+w)
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("diagnostics = %v, want %v", got, want)
			}
			if len(want) == 0 && code == exitError {
				t.Errorf("exit code = %d, want no error", code)
			}
		})
	}
}

func TestRun_PredeclaredFlagRestoresCoreName(t *testing.T) {
	code, got := runJSON(t, map[string]string{"a.bzl": "x = chr(65)\n"}, "--predeclared=chr")
	if code != exitOK || len(got) != 0 {
		t.Errorf("exit code %d, diagnostics %v; want 0 and none", code, findingStrings(got))
	}
}

// Buck2 .bzl files may load late and Please BUILD files may define functions
// and loop, but skycheck checks both as Bazel's. The severity is the way out.
func TestRun_RejectedSyntaxSeverity(t *testing.T) {
	files := map[string]string{
		"defs.bzl": "x = 1\nload(\"//a:b.bzl\", \"y\")\nprint(y)\n",
		"BUILD":    "def f(x):\n    print(x)\n\nfor i in [1, 2]:\n    f(i)\n",
	}
	want := []string{"BUILD:1:rejected-syntax", "BUILD:4:rejected-syntax", "defs.bzl:2:rejected-syntax"}
	const inConfig = "[check.severity]\nrejected_syntax = 'warning'\n"
	for _, tt := range []struct {
		name, config string
		flags        []string
		wantCode     int
		wantLevel    string
	}{
		{"default", "", nil, exitError, "error"},
		{"flag", "", []string{"--severity=rejected-syntax=warning"}, exitWarning, "warning"},
		{"config", inConfig, nil, exitWarning, "warning"},
		{"flag over config", inConfig, []string{"--severity=rejected-syntax=error"}, exitError, "error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("SKY_CONFIG", "")
			if tt.config != "" {
				if err := os.WriteFile("sky.toml", []byte(tt.config), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			code, got := runJSON(t, files, tt.flags...)
			if code != tt.wantCode || !slices.Equal(findingStrings(got), want) {
				t.Errorf("exit code %d, diagnostics %v; want %d and %v", code, findingStrings(got), tt.wantCode, want)
			}
			for _, f := range got {
				if f.severity != tt.wantLevel {
					t.Errorf("%v: severity %q, want %q", f, f.severity, tt.wantLevel)
				}
			}
		})
	}
}
