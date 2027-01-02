package skyfmt

import (
	"maps"
	"os"
	"strings"
	"testing"
)

// skyfmt takes from a dialect file only which files are not build files, and which files
// a directory has.
func TestDialectFile(t *testing.T) {
	const deploy = "dialect(name = \"deploy\", files = [\"*.deploy\"])\n"
	const table = "[dialect]\ndefinitions = [\"d.pyi\"]\n"
	rule := table + "[[dialect.rules]]\npaths = [\"BUILD\"]\nuse = \"deploy\"\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		args  string
		build bool   // the source is sorted as in a build file
		note  string // a part of stderr
		fails bool
	}{
		{"without a file", nil, "BUILD", true, "", false},
		{"rule", map[string]string{"sky.toml": rule}, "BUILD", false, "", false},
		{"no rule", map[string]string{"sky.toml": table}, "BUILD", true, "", false},
		{"name", map[string]string{"sky.toml": table}, "--dialect=deploy BUILD", false, "", false},
		{"path", nil, "--dialect=./d.pyi BUILD", false, "", false},
		{"stdin", map[string]string{"sky.toml": table}, "--dialect=deploy", false, "", false},
		{"type", map[string]string{"sky.toml": table}, "--type=build --dialect=deploy BUILD", false, "", false},
		{"directory", map[string]string{"sky.toml": table, "sub/a.deploy": buildSource}, "sub", false, "", false},
		{"directory and path", map[string]string{"sub/a.deploy": buildSource}, "--dialect=./d.pyi sub", false, "", false},
		{"directory without the dialect", map[string]string{"sub/a.deploy": buildSource}, "sub", false, "no files to format", true},
		{"unused class", map[string]string{"sky.toml": table, "d.pyi": deploy + "class C: ..."}, "BUILD", true, "", false},
		{"broken file", map[string]string{"sky.toml": table, "d.pyi": deploy + "x = 1"}, "BUILD", true, "d.pyi:2:1: expected x: type", false},
		{"broken file with a rule", map[string]string{"sky.toml": rule, "d.pyi": deploy + "x = 1"}, "BUILD", false, "d.pyi:2:1: expected x: type", false},
		{"broken file and name", map[string]string{"sky.toml": table, "d.pyi": deploy + "x = 1"}, "--dialect=deploy BUILD", false, "d.pyi:2:1: expected x: type", false},
		{"missing file", map[string]string{"sky.toml": strings.Replace(table, "d.pyi", "gone.pyi", 1)}, "BUILD", true, "gone.pyi: ", false},
		{"unknown name", map[string]string{"sky.toml": table}, "--dialect=deploi BUILD", false, `unknown dialect "deploi" (expected bazel, buck2, starlark, deploy)`, true},
		{"unknown name without a table", nil, "--dialect=deploy BUILD", false, `unknown dialect "deploy"`, true},
		{"broken file in the flag", map[string]string{"d.pyi": "x"}, "--dialect=./d.pyi BUILD", false, "d.pyi:1:1: ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"BUILD": buildSource, "d.pyi": deploy}
			maps.Copy(files, tc.files)
			enter(t, files)
			code, stdout, stderr := skyfmt(buildSource, strings.Fields(tc.args)...)
			want := buildSource
			if tc.build {
				want = buildBazel
			}
			if tc.fails {
				want = ""
			}
			if stdout != want || !strings.Contains(stderr, tc.note) || (tc.note == "") != (stderr == "") || code == exitError != (tc.fails && tc.name != "directory without the dialect") {
				t.Errorf("code %d, stderr %q, got\n%s", code, stderr, stdout)
			}
		})
	}
}

// A dialect file can allow while, an extension of starlark-go that is not in the
// Starlark spec. Without it, both engines refuse the statement.
func TestDialectFileAllowsWhile(t *testing.T) {
	const src, clean = "x = 1   \n\nwhile x:\n    x = 0\n", "x = 1\n\nwhile x:\n    x = 0\n"
	const table = "[dialect]\ndefinitions = [\"d.pyi\"]\n"
	for _, tc := range []struct{ syntax, args, want string }{
		{"while", "a.deploy", clean},
		{"while", "-engine=cst a.deploy", clean},
		{"while", "--dialect=deploy", clean},
		{"while", "--dialect=./d.pyi -engine=cst a.star", clean},
		{"while", "--dialect=deploy --type=default a.star", clean},
		{"while", "a.star", ""},
		{"while", "", ""},
		{"while", "--type=default a.deploy", ""}, // the type wins over the name
		{"while", "--dialect=starlark a.star", ""},
		{"while", "--dialect=bazel -engine=cst a.bzl", ""},
		{"while", "--dialect=buck2 -engine=cst a.bzl", ""},
		{"while", "-engine=buildtools a.deploy", ""},
		{"set", "a.deploy", ""},
		{"set", "-engine=cst a.deploy", ""},
	} {
		enter(t, map[string]string{
			"sky.toml": table, "d.pyi": "dialect(name = \"deploy\", files = [\"*.deploy\"], syntax = [\"" + tc.syntax + "\"])\n",
			"a.deploy": src, "a.star": src, "a.bzl": src,
		})
		code, stdout, stderr := skyfmt(src, strings.Fields(tc.args)...)
		if stdout != tc.want || (code == exitOK) != (tc.want != "") {
			t.Errorf("%s, %q: code %d, stderr %q, got\n%s", tc.syntax, tc.args, code, stderr, stdout)
		}
	}
	// compare needs both engines, and buildtools has no while.
	if code, _, stderr := skyfmt("", "-engine=compare", "a.star"); code != exitOK {
		t.Errorf("refused by both: code %d, %s", code, stderr)
	}
	enter(t, map[string]string{"d.pyi": "dialect(name = \"deploy\", syntax = [\"while\"])\n", "a.star": src})
	if code, _, stderr := skyfmt("", "-engine=compare", "--dialect=./d.pyi", "a.star"); code != exitError || !strings.Contains(stderr, "buildtools failed") {
		t.Errorf("refused by one: code %d, %s", code, stderr)
	}
}

// A dialect file can name the formatter of the host to match.
func TestDialectFileFormatStyle(t *testing.T) {
	const comma, tight = "f(\n    a,\n    **b,\n)\n", "f(\n    a,\n    **b\n)\n"
	for _, tc := range []struct{ args, want string }{
		{"a.cfg", tight},
		{"-engine=cst a.cfg", tight},
		{"-engine=buildtools a.cfg", tight},
		{"--dialect=luci", tight}, // standard input
		{"--dialect=./d.pyi a.star", tight},
		{"--dialect=luci --type=default a.star", tight},
		{"a.star", comma},
		{"--dialect=starlark a.star", comma},
		{"a.bzl", comma},
	} {
		enter(t, map[string]string{
			"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
			"d.pyi":    "dialect(name = \"luci\", files = [\"*.cfg\"], format_style = \"lucicfg\")\n",
			"a.cfg":    comma, "a.star": comma, "a.bzl": comma,
		})
		if code, stdout, stderr := skyfmt(comma, strings.Fields(tc.args)...); code != exitOK || stdout != tc.want {
			t.Errorf("%q: code %d, stderr %q, got\n%s", tc.args, code, stderr, stdout)
		}
	}
	enter(t, map[string]string{"d.pyi": "dialect(name = \"old\", format_style = \"buildifier@10.2\")\n", "a.star": comma})
	if code, stdout, stderr := skyfmt("", "--dialect=./d.pyi", "a.star"); code != exitOK || stdout != tight {
		t.Errorf("buildifier@10.2: code %d, stderr %q, got\n%s", code, stderr, stdout)
	}
	enter(t, map[string]string{
		"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
		"d.pyi":    "dialect(name = \"luci\", files = [\"*.cfg\"], format_style = \"lucicfg\")\n",
		"a.cfg":    comma,
	})
	// Both engines have the style, so they agree.
	if code, _, stderr := skyfmt("", "-engine=compare", "a.cfg"); code != exitOK {
		t.Errorf("compare: code %d, %s", code, stderr)
	}
	if code, _, stderr := skyfmt("", "-w", "a.cfg"); code != exitOK {
		t.Errorf("-w: code %d, %s", code, stderr)
	}
	if code, _, stderr := skyfmt("", "-check", "a.cfg"); code != exitOK {
		t.Errorf("-check after -w: code %d, %s", code, stderr)
	}
}

// A mistake in the names of a dialect is only a note, so the style has to stay.
func TestDialectFileFormatStyleWithMistake(t *testing.T) {
	const tight = "f(\n    a,\n    **b\n)\n"
	enter(t, map[string]string{
		"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
		"d.pyi":    "dialect(name = \"luci\", files = [\"*.cfg\"], format_style = \"lucicfg\")\n\nx: Optional[str]\n",
		"a.cfg":    tight,
	})
	if code, stdout, stderr := skyfmt("", "a.cfg"); code != exitOK || stdout != tight || !strings.Contains(stderr, "Optional") {
		t.Errorf("code %d, stderr %q, got\n%s", code, stderr, stdout)
	}
}

// Sky refuses a dialect file with the name of a built-in dialect, so it has no effect.
func TestDialectFileFormatStyleOfBuiltIn(t *testing.T) {
	const comma = "f(\n    a,\n    **b,\n)\n"
	for name, file := range map[string]string{"bazel": "a.bzl", "buck2": "BUCK", "starlark": "a.star"} {
		enter(t, map[string]string{
			"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
			"d.pyi":    "dialect(name = \"" + name + "\", format_style = \"lucicfg\")\n",
			file:       comma,
		})
		if code, stdout, stderr := skyfmt("", file); code != exitOK || stdout != comma || !strings.Contains(stderr, name) {
			t.Errorf("%s: code %d, stderr %q, got\n%s", name, code, stderr, stdout)
		}
	}
}

// The dialect file says that this BUILD file is not one of Bazel. Without it, skyfmt
// would sort the file, so it must not write.
func TestDialectFileUnreadStopsWriting(t *testing.T) {
	const table = "[dialect]\ndefinitions = [\"d.pyi\"]\n"
	const good = "dialect(name = \"deploy\", files = [\"BUILD\"])\n"
	for _, tc := range []struct {
		name, file, args string
		written          bool
	}{
		{"custom dialect", good + "x = 1", "-w --type=build --dialect=deploy BUILD", false},
		{"broken", good + "x = 1", "-w BUILD", false},
		{"missing", "", "-w BUILD", false},
		{"directory", good + "x = 1", "-w .", false},
		{"mistake in a name", good + "x: Optional[str]", "-w BUILD", true},
		{"type", good + "x = 1", "-w --type=default BUILD", true},
		{"dialect", good + "x = 1", "-w --dialect=starlark BUILD", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"sky.toml": table, "BUILD": buildSource + "x=1\n"}
			if tc.file != "" {
				files["d.pyi"] = tc.file
			}
			enter(t, files)
			code, _, stderr := skyfmt("", strings.Fields(tc.args)...)
			got, err := os.ReadFile("BUILD")
			if err != nil {
				t.Fatal(err)
			}
			if written := string(got) != files["BUILD"]; written != tc.written || (code == exitOK) != tc.written {
				t.Errorf("code %d, stderr %q, got\n%s", code, stderr, got)
			}
			if !tc.written && (strings.Count(stderr, "d.pyi") != 1 || !strings.Contains(stderr, "nothing written")) {
				t.Errorf("stderr %q", stderr)
			}
		})
	}
	// Without -w, the note is enough.
	enter(t, map[string]string{"sky.toml": table, "BUILD": buildBazel, "d.pyi": good + "x = 1"})
	for _, arg := range []string{"-check", "-d"} {
		if code, _, stderr := skyfmt("", arg, "BUILD"); code != exitOK || !strings.Contains(stderr, "note") {
			t.Errorf("%s: code %d, stderr %q", arg, code, stderr)
		}
	}
}

// Writing a directory leaves the dialect file alone, although it looks like Starlark.
func TestDialectFileIsNotFormatted(t *testing.T) {
	const text = "dialect(name='deploy', files=['*.deploy'])\n"
	enter(t, map[string]string{"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n", "d.pyi": text, "a.deploy": "x=1\n"})
	if code, _, stderr := skyfmt("", "-w", "."); code != exitOK {
		t.Fatalf("code %d, %s", code, stderr)
	}
	for name, want := range map[string]string{"d.pyi": text, "a.deploy": "x = 1\n"} {
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

// In a tool that only a dialect file describes, a load can run where it stands. So its
// files keep the order, also with a name that Bazel uses.
func TestDialectFileKeepsLoadsInPlace(t *testing.T) {
	const source = "x = 1\n\nload(\"b\", \"c\")\nload(\"a\", \"d\")\n"
	for files, moved := range map[string]bool{"*.bzl": false, "*.other": true} {
		enter(t, map[string]string{
			"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
			"d.pyi":    "dialect(name = \"deploy\", files = [\"" + files + "\"])\n", "a.bzl": source,
		})
		if code, stdout, stderr := skyfmt("", "a.bzl"); code != exitOK || (stdout != source) != moved {
			t.Errorf("%s: code %d, %s\n%s", files, code, stderr, stdout)
		}
	}
}

// A dialect file can take the names of Buck2's build files. They are then no build
// files, so a load stays where it is.
func TestDialectFileClaimsBuck2Names(t *testing.T) {
	const source, clean = "x=1\nload(\"b\", \"c\")\n", "x = 1\n\nload(\"b\", \"c\")\n"
	for _, args := range [][]string{{"."}, {"BUCK", "PACKAGE"}, {"--dialect=deploy", "."}, {"--dialect=deploy", "BUCK", "PACKAGE"}} {
		enter(t, map[string]string{
			"d.pyi": "dialect(name = \"deploy\", files = [\"BUCK\", \"PACKAGE\"])\n", ".buckconfig": "", "BUCK": source, "PACKAGE": source,
			"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
		})
		if code, _, stderr := skyfmt("", append([]string{"-w"}, args...)...); code != exitOK {
			t.Fatalf("%q: code %d, %s", args, code, stderr)
		}
		for _, name := range []string{"BUCK", "PACKAGE"} {
			if got, err := os.ReadFile(name); err != nil || string(got) != clean {
				t.Errorf("%q: %s: %q, %v", args, name, got, err)
			}
		}
	}
}
