package loader

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/skyconfig"
)

func loadDialectSky(t *testing.T, body string) (*skyconfig.Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), skyconfig.ConfigSky)
	source := "def loop():\n    d = {}\n    d[\"rules\"] = [d, d]\n    return d\n\ndef configure():\n    return " + body + "\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadConfig(path)
}

func TestDialectConfigStarlark(t *testing.T) {
	cfg, err := loadDialectSky(t, `{"dialect": {"definitions": ["d.pyi"], "default": "buck2", "rules": [{"paths": ["third_party/**", "a.bzl"], "use": "bazel"}, struct(paths = ["lib"], use = "starlark")]}}`)
	want := skyconfig.DialectConfig{Definitions: []string{"d.pyi"}, Default: "buck2", Rules: []skyconfig.DialectRule{
		{Paths: []string{"third_party/**", "a.bzl"}, Use: "bazel"},
		{Paths: []string{"lib"}, Use: "starlark"},
	}}
	if err != nil || !reflect.DeepEqual(cfg.Dialect, want) {
		t.Errorf("config %+v, error %v, want %+v", cfg, err, want)
	}
}

func TestDialectConfigStarlarkRejects(t *testing.T) {
	for body, want := range map[string]string{
		`{"dialect": "buck2"}`:                               "dialect must be a dict, got string",
		`{"dialect": {"default": 1}}`:                        "default must be a string, got int",
		`{"dialect": {"definitions": "d.pyi"}}`:              "definitions must be a list, got string",
		`{"dialect": {"rules": {}}}`:                         "rules must be a list, got dict",
		`{"dialect": {"rules": ["bazel"]}}`:                  "rules[0] must be a dict, got string",
		`{"dialect": {"rules": [{"paths": "a"}]}}`:           "rules[0]: paths must be a list, got string",
		`{"dialect": {"rules": [{"paths": ["a", 1]}]}}`:      "rules[0]: paths[1] must be a string",
		`{"dialect": {"rules": [{}, {"use": 1}]}}`:           "rules[1]: use must be a string, got int",
		`{"dialect": {"rules": [{"use": "x"}, {"pat": 1}]}}`: `unknown key "dialect.rules.pat"`,
		`{"dialect": {"rules": [{"pat": 1}, {}]}}`:           `unknown key "dialect.rules.pat"`,
		`{"dialect": loop()}`:                                `unknown key "dialect.rules.rules"`,
		// Lists without tables keep their own message.
		`{"test": {"prelude": [{"a": 1}]}}`: "prelude[0] must be a string",
		`{"test": {"repos": [{"a": 1}]}}`:   "repos must be a dict, got list",
	} {
		if cfg, err := loadDialectSky(t, body); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: config %+v, error %v, want %q", body, cfg, err, want)
		}
	}
}
