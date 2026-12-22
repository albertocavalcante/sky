package skyconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func loadDialectTOML(t *testing.T, content string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), ConfigTOML)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadStaticConfig(path)
}

func TestDialectConfigTOML(t *testing.T) {
	want := DialectConfig{Definitions: []string{"sky/d.pyi"}, Default: "buck2", Rules: []DialectRule{
		{Paths: []string{"third_party/bazel/**", "a.bzl"}, Use: "bazel"},
		{Paths: []string{"lib"}, Use: "starlark"},
	}}
	for name, content := range map[string]string{
		"tables": "[dialect]\ndefinitions = [\"sky/d.pyi\"]\ndefault = \"buck2\"\n[[dialect.rules]]\npaths = [\"third_party/bazel/**\", \"a.bzl\"]\nuse = \"bazel\"\n[[dialect.rules]]\npaths = [\"lib\"]\nuse = \"starlark\"\n",
		"inline": "[dialect]\ndefinitions = [\"sky/d.pyi\"]\ndefault = \"buck2\"\nrules = [{paths = [\"third_party/bazel/**\", \"a.bzl\"], use = \"bazel\"}, {paths = [\"lib\"], use = \"starlark\"}]\n",
	} {
		cfg, err := loadDialectTOML(t, content)
		if err != nil || !reflect.DeepEqual(cfg.Dialect, want) {
			t.Errorf("%s: %+v, error %v", name, cfg, err)
		}
	}
	cfg, err := loadDialectTOML(t, "[test]\nverbose = true\n")
	if err != nil || !reflect.DeepEqual(cfg.Dialect, DialectConfig{}) {
		t.Errorf("without the key: %+v, error %v", cfg, err)
	}
}

func TestDialectConfigTOMLRejects(t *testing.T) {
	for content, want := range map[string]string{
		"[dialects]\ndefault = \"buck2\"\n":                                            `unknown key "dialects" (did you mean "dialect"?)`,
		"[dialect]\ndefualt = \"buck2\"\n":                                             `unknown key "dialect.defualt" (did you mean "dialect.default"?)`,
		"[[dialect.rules]]\npath = [\"a\"]\nuse = \"bazel\"\n":                         `unknown key "dialect.rules.path" (did you mean "dialect.rules.paths"?)`,
		"[dialect]\nrules = [{paths = [\"a\"], use = \"bazel\"}, {dialect = \"b\"}]\n": `unknown key "dialect.rules.dialect"`,
		"[dialect]\nrules = \"bazel\"\n":                                               "dialect.rules",
		"[dialect]\ndefault = [\"bazel\"]\n":                                           "dialect.default",
		"[[dialect.rules]]\npaths = \"a\"\nuse = \"bazel\"\n":                          "dialect.rules",
		"dialect = \"buck2\"\n":                                                        "dialect",
		"[dialect.rules]\npaths = [\"a\"]\nuse = \"bazel\"\n":                          "dialect.rules",
	} {
		if cfg, err := loadDialectTOML(t, content); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: config %+v, error %v, want %q", content, cfg, err, want)
		}
	}
}

func TestMergeDialect(t *testing.T) {
	rule := func(use string) DialectRule { return DialectRule{Paths: []string{"a"}, Use: use} }
	base := &Config{Dialect: DialectConfig{Default: "buck2", Rules: []DialectRule{rule("buck2")}}}
	base.Merge(&Config{})
	if base.Dialect.Default != "buck2" || len(base.Dialect.Rules) != 1 {
		t.Errorf("an empty config changed the dialects: %+v", base.Dialect)
	}
	base.Dialect.Definitions = []string{"a.pyi"}
	base.Merge(&Config{Dialect: DialectConfig{Definitions: []string{"b.pyi"}, Default: "bazel", Rules: []DialectRule{rule("bazel")}}})
	if want := (DialectConfig{Definitions: []string{"b.pyi", "a.pyi"}, Default: "bazel", Rules: []DialectRule{rule("bazel"), rule("buck2")}}); !reflect.DeepEqual(base.Dialect, want) {
		t.Errorf("merged %+v, want %+v", base.Dialect, want)
	}
}
