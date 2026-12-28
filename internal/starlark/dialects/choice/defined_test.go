package choice

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeDialects writes dialect files and returns the path of a config beside them.
func writeDialects(t *testing.T, texts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range texts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "sky.toml")
}

const deploy = `dialect(name = "deploy", files = ["Deployfile", "*.deploy", "*.deploy.star", "x.axl", "*.sky", "MODULE.bazel", "BUCK", "PACKAGE", "a_test.star"])
service: int
`

func TestDefinedDialectClaimsFiles(t *testing.T) {
	config := writeDialects(t, map[string]string{"d.pyi": deploy, "t.pyi": `dialect(name = "tidy")`})
	defs := []string{"d.pyi", "t.pyi"}
	all := []string{"Deployfile", "a.deploy", "x.axl", "a.deploy.star", "x.sky", "b.star", "x.bzl", "MODULE.bazel", "BUCK", "a_test.star", "config.sky", "x.skyi", "x.plz", "PACKAGE"}
	for _, tt := range []struct {
		flag  string
		table table
		// want holds the dialect of each name of all.
		want string
	}{
		{"", table{Definitions: defs}, "deploy deploy deploy deploy deploy starlark bazel bazel deploy starlark starlark starlark starlark deploy"},
		// A name that only the dialect uses is not open to other choices.
		{"starlark", table{Definitions: defs}, "deploy deploy deploy starlark starlark starlark starlark bazel deploy starlark starlark starlark starlark deploy"},
		{"tidy", table{Definitions: defs}, "deploy deploy deploy tidy tidy tidy tidy bazel deploy starlark starlark starlark starlark deploy"},
		// The patterns decide, and other files are as without the flag.
		{"deploy", table{Definitions: defs}, "deploy deploy deploy deploy deploy starlark bazel bazel deploy starlark starlark starlark starlark deploy"},
		{"deploy", table{Definitions: defs, Default: "tidy"}, "deploy deploy deploy deploy deploy tidy tidy bazel deploy starlark starlark starlark starlark deploy"},
		{"deploy", table{Definitions: defs, Rules: rules("*.star *.bzl *.plz", "tidy")}, "deploy deploy deploy deploy deploy tidy tidy bazel deploy starlark starlark starlark tidy deploy"},
		{"", table{Definitions: defs, Default: "tidy"}, "deploy deploy deploy deploy deploy tidy tidy bazel deploy starlark starlark starlark starlark deploy"},
		{"", table{Definitions: defs, Rules: rules("*.star *.bzl *.plz", "tidy")}, "deploy deploy deploy tidy deploy tidy tidy bazel deploy starlark starlark starlark tidy deploy"},
		{filepath.Join(filepath.Dir(config), "t.pyi"), table{Definitions: defs[:1]}, "deploy deploy deploy tidy tidy tidy tidy bazel deploy starlark starlark starlark starlark deploy"},
	} {
		c := mustNew(t, tt.flag, tt.table, config)
		var got []string
		for _, name := range all {
			got = append(got, strings.Fields(classify(t, c, filepath.Join(filepath.Dir(config), name)))[0])
		}
		if want := strings.Fields(tt.want); !slices.Equal(got, want) {
			t.Errorf("%s %+v:\nfiles %q\ngot   %q\nwant  %q", tt.flag, tt.table, all, got, want)
		}
	}
}

// The file of the flag replaces the one of the project with the same name, and its
// patterns win.
func TestFlagFileWins(t *testing.T) {
	config := writeDialects(t, map[string]string{
		"d.pyi": deploy, "new.pyi": `dialect(name = "deploy", files = ["*.new"])`,
		"other.pyi": `dialect(name = "other", extends = "deploy", files = ["*.deploy"])`,
	})
	dir := filepath.Dir(config)
	c := mustNew(t, filepath.Join(dir, "new.pyi"), table{Definitions: []string{"d.pyi"}}, config)
	if got := classify(t, c, filepath.Join(dir, "a.new")); got != "deploy starlark" {
		t.Errorf("a.new: %s", got)
	}
	if names := c.Defined().Dialect("deploy").Names; len(names) != 0 {
		t.Errorf("names of the project's file: %v", names)
	}
	c = mustNew(t, filepath.Join(dir, "other.pyi"), table{Definitions: []string{"d.pyi"}}, config)
	if got := classify(t, c, filepath.Join(dir, "a.deploy")); got != "other starlark" {
		t.Errorf("a.deploy: %s", got)
	}
	if names := c.Defined().Dialect("other").Names; len(names) != 1 || names[0].Name != "service" {
		t.Errorf("inherited names: %v", names)
	}
	// Two dialects can match the same file. The one of the flag wins, then the first.
	config = writeDialects(t, map[string]string{"a.pyi": `dialect(name = "a", files = ["*.x"])`, "b.pyi": `dialect(name = "b", files = ["a.*"])`})
	defs := []string{"a.pyi", "b.pyi"}
	for flag, want := range map[string]string{"": "a starlark", "b": "b starlark"} {
		if got := classify(t, mustNew(t, flag, table{Definitions: defs}, config), "a.x"); got != want {
			t.Errorf("--dialect=%s: %s, want %s", flag, got, want)
		}
	}
}

// A file that the user names gets the dialect of the flag, whatever its name is. This is
// the same for a path and for a name.
func TestNamedFiles(t *testing.T) {
	config := writeDialects(t, map[string]string{"d.pyi": strings.Replace(deploy, `"BUCK", `, "", 1), "BUILD": "", "BUCK": "", "a.txt": "", "b.star": "", "c.star": ""})
	dir := filepath.Dir(config)
	paths := []string{dir, filepath.Join(dir, "BUILD"), filepath.Join(dir, "sub", "..", "BUCK"), filepath.Join(dir, "*.txt"), filepath.Join(dir, "b.star"), filepath.Join(dir, "gone")}
	for _, flag := range []string{"deploy", filepath.Join(dir, "d.pyi")} {
		c := mustNew(t, flag, table{Definitions: []string{"d.pyi"}}, config)
		if note := c.NameFiles(paths); note != "" {
			t.Errorf("note %q", note)
		}
		for name, want := range map[string]string{"BUILD": "deploy", "BUCK": "deploy", "a.txt": "deploy", "b.star": "deploy", "c.star": "starlark", "sub/BUILD": "bazel"} {
			if got := strings.Fields(classify(t, c, filepath.Join(dir, name)))[0]; got != want {
				t.Errorf("--dialect=%s %s: %s, want %s", flag, name, got, want)
			}
		}
	}
	// A dialect of Sky leaves the files of other tools alone, and says so.
	c := mustNew(t, "bazel", table{}, "")
	if note := c.NameFiles(paths); !strings.Contains(note, "BUCK") {
		t.Errorf("note %q", note)
	}
}

func TestWarnings(t *testing.T) {
	config := writeDialects(t, map[string]string{"d.pyi": `dialect(name = "d", files = ["x.bxl", "*_test.star",
  "MODULE.bazel", "*.star", "BUILD", "?.skyi", "Tiltfile", "*.d", "config.sky", "BUCK", "PACKAGE"])
class Env: ...`})
	path := filepath.Join(filepath.Dir(config), "d.pyi")
	want := []string{
		path + ":3:7: class Env is a type that nothing uses",
		path + `:1:30: file pattern "x.bxl" has no effect: files with such a name always belong to buck2`,
		path + `:1:39: file pattern "*_test.star" has no effect: files with such a name always belong to Sky itself`,
		path + `:2:3: file pattern "MODULE.bazel" has no effect: files with such a name always belong to bazel`,
		path + `:2:38: file pattern "?.skyi" has no effect: files with such a name always belong to Sky itself`,
		path + `:2:67: file pattern "config.sky" has no effect: files with such a name always belong to Sky itself`,
	}
	for _, c := range []*Classifier{mustNew(t, "", table{Definitions: []string{"d.pyi"}}, config), mustNew(t, path, table{}, "")} {
		got := c.Warnings()
		if len(got) != len(want) {
			t.Fatalf("got %q", got)
		}
		for i := range want {
			if !strings.HasPrefix(got[i], want[i]) {
				t.Errorf("got  %s\nwant %s", got[i], want[i])
			}
		}
	}
	if got := mustNew(t, "", table{}, "").Warnings(); len(got) != 0 {
		t.Errorf("without a file: %q", got)
	}
}

// A tool that only needs kinds works with bad dialect files, and still uses the good ones.
func TestNewForKinds(t *testing.T) {
	config := writeDialects(t, map[string]string{"d.pyi": deploy, "bad.pyi": "\nx", "lost.pyi": `dialect(name = "lost", extends = "gone", files = ["*.lost"])`})
	for _, tt := range []struct {
		defs, note string
		lost       bool // lost.pyi can be read
	}{
		{"d.pyi", "", false},
		{"bad.pyi d.pyi", "bad.pyi:2:1: a dialect file starts with", false},
		{"d.pyi lost.pyi", `lost.pyi:1:1: extends "gone"`, true},
		{"d.pyi lost.pyi missing.pyi", `missing.pyi: `, true},
	} {
		dialects := table{Definitions: strings.Fields(tt.defs), Rules: rules("sub", "deploy")}
		c, note, err := NewForKinds("", dialects, config, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tt.note == "" != (note == "") || !strings.Contains(note, tt.note) {
			t.Errorf("%s: note %q", tt.defs, note)
		}
		dir := filepath.Dir(config)
		for name, want := range map[string]string{"a.deploy": "deploy starlark", "sub/BUILD": "deploy starlark", "BUILD": "bazel BUILD"} {
			if got := classify(t, c, filepath.Join(dir, name)); got != want {
				t.Errorf("%s: %s is %s, want %s", tt.defs, name, got, want)
			}
		}
		if got := c.Defined().ForFile("a.lost") == "lost"; got != tt.lost {
			t.Errorf("%s: a.lost is claimed: %v", tt.defs, got)
		}
		if _, err := New("", dialects, config, nil); (err == nil) != (tt.note == "") {
			t.Errorf("%s: New: %v", tt.defs, err)
		}
	}
	// The name in a bad file is not known, so any name can be right. Without a bad file a
	// wrong name is a mistake, and so is a bad file that the user just named.
	if _, _, err := NewForKinds("typo", table{Definitions: []string{"bad.pyi"}}, config, nil); err != nil {
		t.Error(err)
	}
	if _, _, err := NewForKinds("typo", table{Definitions: []string{"d.pyi"}}, config, nil); err == nil {
		t.Error("typo is accepted")
	}
	if _, _, err := NewForKinds(filepath.Join(filepath.Dir(config), "bad.pyi"), table{}, config, nil); err == nil {
		t.Error("a bad file in the flag is accepted")
	}
}

func TestDefinedDialectErrors(t *testing.T) {
	config := writeDialects(t, map[string]string{"d.pyi": deploy, "bad.pyi": "\nx", "sky.pyi": `dialect(name = "bazel")`})
	for _, tt := range []struct {
		flag  string
		table table
		want  string
	}{
		{"tidy", table{Definitions: []string{"d.pyi"}}, `unknown dialect "tidy" (expected bazel, buck2, starlark, deploy)`},
		{"", table{Default: "deploy"}, `dialect.default: unknown dialect "deploy" (expected bazel, buck2, starlark)`},
		{"", table{Definitions: []string{"bad.pyi"}}, "bad.pyi:2:1: a dialect file starts with"},
		{"", table{Definitions: []string{"../d.pyi"}}, "dialect.definitions: "},
		{"", table{Definitions: []string{"sky.pyi"}}, `the name "bazel" belongs to a dialect that is part of Sky`},
		{"./missing.pyi", table{}, "--dialect: dialect file ./missing.pyi: "},
		// A rule that could never apply is a mistake.
		{"", table{Definitions: []string{"d.pyi"}, Rules: rules("Deployfile", "bazel")}, "Deployfile"},
		{"", table{Definitions: []string{"d.pyi"}, Rules: rules("MODULE.bazel", "deploy")}, "MODULE.bazel"},
	} {
		if _, err := New(tt.flag, tt.table, config, nil); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q %+v:\ngot  %v\nwant %s", tt.flag, tt.table, err, tt.want)
		}
	}
}

func TestIsSource(t *testing.T) {
	config := writeDialects(t, map[string]string{"d.pyi": deploy})
	c := mustNew(t, "", table{Definitions: []string{"d.pyi"}}, config)
	for name, want := range map[string]bool{
		"a.deploy":             true,
		"Deployfile":           true,
		"a.bzl":                true,
		"value.tmpl.bzl":       false,
		"empty.template.bzl":   false,
		"defs.bzl.tpl":         false,
		"config.tmpl.star":     false,
		"config.template.star": false,
		"BUILD.tmpl":           false,
		"BUILD.template":       false,
		"BUILD.tpl":            false,
		"a.py":                 false,
		"d.pyi":                false,
		"p/PACKAGE":            true,
		"p/BUCK_TREE":          false,
	} {
		if got := c.IsSource(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if plain := mustNew(t, "", table{}, ""); plain.IsSource("a.deploy") {
		t.Error("a.deploy is a source without a dialect file")
	}
}

func TestNeedsTable(t *testing.T) {
	for flag, want := range map[string]bool{"bazel": false, "starlark": false, "deploy": true, "./deploy": true} {
		if got := NeedsTable(flag); got != want {
			t.Errorf("%s: %v", flag, got)
		}
	}
}

// The order in which a flag, a rule, a definition, the default and a marker file decide.
// All tools use this one, and configuration.mdx documents it. Each case takes the first
// answer of the one before away.
func TestOrder(t *testing.T) {
	config := writeDialects(t, map[string]string{
		"d.pyi":    `dialect(name = "deploy", files = ["Deployfile", "*.bzl", "BUILD", "MODULE.bazel", "BUCK", "PACKAGE"])`,
		"only.pyi": `dialect(name = "deploy", files = ["Deployfile"])`,
		"f.pyi":    `dialect(name = "flag", files = ["*.bzl", "BUILD"])`,
		"g.pyi":    `dialect(name = "flag", files = ["*.other"])`,
		"all.pyi":  `dialect(name = "flag")`,
	})
	base := filepath.Dir(config)
	tree(t, base, "buck/.buckconfig", "both/.buckconfig", "both/MODULE.bazel")
	rule := rules("**", bazel)
	defs := []string{"d.pyi"}
	for _, tt := range []struct {
		flag  string // a file, or the name of a dialect
		table table
		path  string
		want  string
	}{
		// The name wins over all of them, also one that only a definition lists.
		{"f.pyi", table{Definitions: defs, Rules: rule}, "buck/MODULE.bazel", "bazel name"},
		{"all.pyi", table{Definitions: defs, Rules: rule}, "buck/Deployfile", "deploy definition d.pyi"},
		{buck2, table{Definitions: defs, Rules: rule}, "both/Deployfile", "deploy definition d.pyi"},
		{"", table{Definitions: defs, Rules: rule, Default: buck2}, "both/Deployfile", "deploy definition d.pyi"},
		// A definition can take the names of Buck2's build files, also below .buckconfig.
		{"", table{Definitions: defs, Rules: rule, Default: bazel}, "buck/BUCK", "deploy definition d.pyi"},
		{buck2, table{Definitions: defs}, "buck/BUCK", "deploy definition d.pyi"},
		{"", table{Definitions: defs, Rules: rule, Default: bazel}, "buck/PACKAGE", "deploy definition d.pyi"},
		{buck2, table{Definitions: defs}, "buck/PACKAGE", "deploy definition d.pyi"},
		{"all.pyi", table{}, "buck/BUCK", "buck2 name"},
		{"", table{Definitions: []string{"only.pyi"}}, "buck/PACKAGE", "buck2 marker buck/.buckconfig"},
		{"f.pyi", table{Definitions: defs, Rules: rule, Default: buck2}, "buck/a.bzl", "flag flag"},
		{"all.pyi", table{Definitions: defs, Rules: rule, Default: buck2}, "both/a.bzl", "flag flag"},
		{starlark, table{Definitions: defs, Rules: rule, Default: buck2}, "both/a.bzl", "starlark flag"},
		// The file of this flag has patterns, and they do not match.
		{"g.pyi", table{Definitions: defs, Rules: rule, Default: buck2}, "buck/a.bzl", "bazel rule sky.toml dialect.rules[0]"},
		{"", table{Definitions: defs, Rules: rule, Default: buck2}, "both/a.bzl", "bazel rule sky.toml dialect.rules[0]"},
		{"g.pyi", table{Definitions: defs, Default: buck2}, "both/a.bzl", "deploy definition d.pyi"},
		{"", table{Definitions: defs, Default: bazel}, "buck/a.bzl", "deploy definition d.pyi"},
		{"", table{Definitions: defs}, "buck/BUILD", "deploy definition d.pyi"},
		// A definition is certain, also where project files of two tools disagree.
		{"", table{Definitions: defs}, "both/a.bzl", "deploy definition d.pyi"},
		{"", table{Definitions: []string{"only.pyi"}, Default: bazel}, "buck/a.bzl", "bazel default sky.toml"},
		{"", table{Definitions: []string{"only.pyi"}}, "buck/a.bzl", "buck2 marker buck/.buckconfig"},
		{"g.pyi", table{}, "buck/BUILD", "buck2 marker buck/.buckconfig"},
		{"g.pyi", table{}, "both/a.bzl", "bazel name both/.buckconfig both/MODULE.bazel unsure"},
		{"", table{Definitions: []string{"only.pyi"}}, "a.bzl", "bazel name"},
	} {
		flag := tt.flag
		if strings.HasSuffix(flag, ".pyi") {
			flag = filepath.Join(base, flag)
		}
		if got := explain(t, withMarkers(t, flag, tt.table, config), base, tt.path); got != tt.want {
			t.Errorf("--dialect=%s %+v: %s: %s, want %s", tt.flag, tt.table, tt.path, got, tt.want)
		}
		kinds, note, err := NewForKinds(flag, tt.table, config, NewMarkers())
		if err != nil || note != "" {
			t.Fatal(note, err)
		}
		if got := explain(t, kinds, base, tt.path); got != tt.want {
			t.Errorf("NewForKinds --dialect=%s %+v: %s: %s, want %s", tt.flag, tt.table, tt.path, got, tt.want)
		}
	}
	// What the flag decides stays certain if the table cannot be used.
	unsure := withMarkers(t, filepath.Join(base, "f.pyi"), table{Definitions: defs}, config).Unsure()
	for path, want := range map[string]string{"both/a.bzl": "flag flag", "Deployfile": "deploy definition d.pyi", "a.star": "starlark name unsure"} {
		if got := explain(t, unsure, base, path); got != want {
			t.Errorf("unsure %s: %s, want %s", path, got, want)
		}
	}
}
