package choice

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

type table = skyconfig.DialectConfig

func rules(pairs ...string) []skyconfig.DialectRule {
	var out []skyconfig.DialectRule
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, skyconfig.DialectRule{Paths: strings.Fields(pairs[i]), Use: pairs[i+1]})
	}
	return out
}

func classify(t *testing.T, c *Classifier, path string) string {
	t.Helper()
	class, err := c.Classify(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return class.Dialect + " " + class.FileKind.String()
}

func mustNew(t *testing.T, flag string, table table, config string) *Classifier {
	t.Helper()
	c, err := New(flag, table, config, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// sharedNames are files that a choice applies to, and hostNames files that tell
// their only host. The value is what the name alone says.
var (
	sharedNames = map[string]string{
		"defs.bzl": "bazel bzl", "BUCK.bzl": "bazel bzl", "BUILD": "bazel BUILD", "zlib.BUILD": "bazel BUILD", "BUILD.zlib": "bazel BUILD",
		"lib.star": "starlark starlark", "lib.starlark": "starlark starlark", "x.sky": "starlark starlark",
		"TARGETS": "starlark unknown", "BUCK.v2": "starlark unknown", "TARGETS.v2": "starlark unknown", "PACKAGE": "starlark unknown", "notes.txt": "starlark unknown",
	}
	hostNames = map[string]string{
		"BUILD.bazel": "bazel BUILD", "zlib.BUILD.bazel": "bazel BUILD", "MODULE.bazel": "bazel MODULE",
		"deps.MODULE.bazel": "bazel MODULE", "WORKSPACE": "bazel WORKSPACE", "WORKSPACE.bazel": "bazel WORKSPACE",
		"REPO.bazel": "bazel REPO", "VENDOR.bazel": "bazel VENDOR", "x.scl": "bazel scl",
		"BUCK": "buck2 BUCK", "q.bxl": "buck2 bzl_buck", "BUILD.plz": "starlark BUILD", "x.plz": "starlark BUILD",
		"Tiltfile": "starlark starlark", "copy.bara.sky": "starlark starlark", "x.axl": "starlark starlark",
		"x.skyi": "starlark skyi", "config.sky": "starlark starlark", "sky.star": "starlark starlark",
		"a_test.star": "starlark starlark", "test_a.star": "starlark starlark", "conftest.star": "starlark starlark",
	}
)

func TestNamesWithoutAChoice(t *testing.T) {
	c := mustNew(t, "", table{}, "")
	def := classifier.NewDefaultClassifier()
	for _, names := range []map[string]string{sharedNames, hostNames} {
		for name, want := range names {
			got, err := c.Classify(name)
			if old, oldErr := def.Classify(name); err != nil || oldErr != nil || got.Dialect != old.Dialect || got.FileKind != old.FileKind || got.ConfigPath != "" || got.Reason.By != "name" || got.Unsure {
				t.Errorf("%s: %+v (%v), by name alone %+v (%v)", name, got, err, old, oldErr)
			}
			if s := classify(t, c, name); s != want {
				t.Errorf("%s: %s, want %s", name, s, want)
			}
		}
	}
}

// Every way to choose has the same effect on a name.
func TestChoiceByName(t *testing.T) {
	config := filepath.Join(t.TempDir(), "sky.toml")
	for _, dialect := range Names() {
		for way, c := range map[string]*Classifier{
			"flag":    mustNew(t, dialect, table{}, ""),
			"rule":    mustNew(t, "", table{Rules: rules("**", dialect)}, config),
			"default": mustNew(t, "", table{Default: dialect}, config),
		} {
			for name := range sharedNames {
				want := map[string]string{bazel: "bazel bzl", buck2: "buck2 bzl", starlark: "starlark starlark"}[dialect]
				if dialect == buck2 && (name == "PACKAGE" || name == "TARGETS" || name == "TARGETS.v2" || name == "BUCK.v2") {
					want = "buck2 BUCK"
				}
				if strings.Contains(name, "BUILD") {
					want = map[string]string{bazel: "bazel BUILD", buck2: "buck2 BUCK", starlark: "starlark starlark"}[dialect]
				}
				if got := classify(t, c, filepath.Join(filepath.Dir(config), name)); got != want {
					t.Errorf("%s %s on %s: %s, want %s", way, dialect, name, got, want)
				}
			}
			for name, want := range hostNames {
				if got := classify(t, c, filepath.Join(filepath.Dir(config), name)); got != want {
					t.Errorf("%s %s on %s: %s, want %s", way, dialect, name, got, want)
				}
			}
		}
	}
}

// Kinds that a future version adds need a decision here.
func TestEveryKindIsDecided(t *testing.T) {
	seen := []filekind.Kind{filekind.KindBzlmod, filekind.KindBuckconfig} // never produced from a name
	for _, names := range []map[string]string{sharedNames, hostNames} {
		for name := range names {
			class, _ := classifier.NewDefaultClassifier().Classify(name)
			seen = append(seen, class.FileKind)
		}
	}
	for _, kind := range filekind.AllKinds() {
		if !slices.Contains(seen, kind) {
			t.Errorf("no test name has kind %s", kind)
		}
	}
}

// The flag wins over the rules, the first matching rule over the later ones, any
// rule over the default, and the default over the name.
func TestPrecedence(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "sky.toml")
	r := rand.New(rand.NewPCG(3, 4))
	pick := func() string { return Names()[r.IntN(3)] }
	for range 5_000 {
		var cfg table
		want := bazel // what the name says
		if r.IntN(2) == 0 {
			cfg.Default = pick()
			want = cfg.Default
		}
		found := false
		for range r.IntN(5) {
			paths, use := "b other/**", pick()
			if r.IntN(2) == 0 {
				paths = []string{"a", "x a/**", "**/f.bzl"}[r.IntN(3)]
				if !found {
					want, found = use, true
				}
			}
			cfg.Rules = append(cfg.Rules, rules(paths, use)...)
		}
		flag := ""
		if r.IntN(3) == 0 {
			flag = pick()
			want = flag
		}
		class, err := mustNew(t, flag, cfg, config).Classify(filepath.Join(dir, "a", "f.bzl"))
		if err != nil || class.Dialect != want {
			t.Fatalf("flag %q, table %+v: %+v (%v), want %s", flag, cfg, class, err, want)
		}
		fromConfig := flag == "" && (found || cfg.Default != "")
		if (class.ConfigPath == config) != fromConfig || class.ConfigPath != "" && !fromConfig {
			t.Fatalf("flag %q, table %+v: decided by %q", flag, cfg, class.ConfigPath)
		}
	}
}

// Rules are relative to the config file, wherever the command runs. The default
// applies to every file.
func TestRulesAreRelativeToTheConfigFile(t *testing.T) {
	base := t.TempDir()
	for _, dir := range []string{"proj/lib", "other/lib", "projx"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := table{Rules: rules("lib", buck2), Default: starlark}
	const hit, miss = "buck2 bzl", "starlark starlark"
	for _, config := range []string{filepath.Join(base, "proj", "sky.toml"), filepath.Join("..", "sky.toml")} {
		t.Chdir(filepath.Join(base, "proj", "lib"))
		c := mustNew(t, "", cfg, config)
		for path, want := range map[string]string{
			"a.bzl":                     hit,
			"./sub/a.bzl":               hit,
			"../lib/a.bzl":              hit,
			"../a.bzl":                  miss,
			"../../other/lib/a.bzl":     miss,
			"../../projx/a.bzl":         miss,
			base + "/proj/lib/a.bzl":    hit,
			base + "/proj/a/../lib/a.b": hit,
			base + "/other/lib/a.bzl":   miss,
		} {
			if got := classify(t, c, filepath.FromSlash(path)); got != want {
				t.Errorf("config %s, file %s: %s, want %s", config, path, got, want)
			}
		}
	}
}

// A project reached through a symlink is the same project.
func TestRulesThroughSymlink(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "real", "lib"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "real"), link); err != nil {
		t.Skip(err)
	}
	for _, dirs := range [][2]string{{"real", "link"}, {"link", "real"}, {"link", "link"}} {
		c := mustNew(t, "", table{Rules: rules("lib", buck2)}, filepath.Join(base, dirs[0], "sky.toml"))
		if got := classify(t, c, filepath.Join(base, dirs[1], "lib", "a.bzl")); got != "buck2 bzl" {
			t.Errorf("config in %s, file in %s: %s", dirs[0], dirs[1], got)
		}
	}
}

func TestNewRejects(t *testing.T) {
	const valid = `(expected bazel, buck2, starlark)`
	for _, tc := range []struct {
		flag  string
		table table
		want  string
	}{
		{"buck", table{}, `unknown dialect "buck" ` + valid},
		{"Bazel", table{}, `unknown dialect "Bazel" ` + valid},
		{"", table{Default: "tilt"}, `config p/sky.toml: dialect.default: unknown dialect "tilt" ` + valid},
		{"bazel", table{Default: "tilt"}, `dialect.default: unknown dialect "tilt"`},
		{"", table{Rules: rules("a", "bazel", "b", "pants")}, `dialect.rules[1].use: unknown dialect "pants" ` + valid},
		{"", table{Rules: rules("a", "")}, `dialect.rules[0].use: unknown dialect "" ` + valid},
		{"", table{Rules: rules("", "bazel")}, "dialect.rules[0].paths: at least one pattern"},
		{"", table{Rules: rules("lib/*.bzl BUCK", "bazel")}, `dialect.rules[0].paths: pattern "BUCK": a file named BUCK is always buck2`},
		{"", table{Rules: rules("**/MODULE.bazel", "buck2")}, "a file named MODULE.bazel is always bazel"},
		{"", table{Rules: rules("a/config.sky", "buck2")}, "a file named config.sky is always starlark"},
		{"", table{Rules: rules("a ../b", "bazel")}, `dialect.rules[0].paths: pattern "../b"`},
	} {
		c, err := New(tc.flag, tc.table, "p/sky.toml", nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("flag %q, table %+v: %v, error %v, want %q", tc.flag, tc.table, c, err, tc.want)
		}
	}
}

// A rule that may name a directory, matches other files too, or agrees with the
// name is not an error.
func TestRulesBesideFilesOfOneHost(t *testing.T) {
	for _, r := range [][2]string{{"BUCK/", "bazel"}, {"**/*.bazel", "buck2"}, {"*_test.star", "buck2"}, {"?.bxl", "bazel"}, {"[ab].bxl", "bazel"}, {"BUCK", "buck2"}, {"MODULE.bazel/a.bzl", "buck2"}, {"BUILD TARGETS defs.bzl third_party", "buck2"}} {
		if _, err := New("", table{Rules: rules(r[0], r[1])}, "sky.toml", nil); err != nil {
			t.Errorf("%s as %s: %v", r[0], r[1], err)
		}
	}
}

// Every pattern of a rule counts.
func TestRuleWithSeveralPaths(t *testing.T) {
	dir := t.TempDir()
	c := mustNew(t, "", table{Rules: rules("a b/** c.bzl", buck2)}, filepath.Join(dir, "sky.toml"))
	for path, want := range map[string]string{"a/x.bzl": "buck2 bzl", "b/x.bzl": "buck2 bzl", "c.bzl": "buck2 bzl", "d.bzl": "bazel bzl"} {
		if got := classify(t, c, filepath.Join(dir, path)); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
}

func TestSupportsDialect(t *testing.T) {
	c := mustNew(t, "", table{}, "")
	if !c.SupportsDialect("buck2") || c.SupportsDialect("tilt") {
		t.Error("SupportsDialect does not agree with Names")
	}
}
