package skyfmt

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

const (
	// As a BUILD file of Bazel, the arguments are sorted and the label is
	// shortened. Buck2 keeps both.
	buildSource = "rule(\n    deps = [\"//a/b:b\"],\n    name = \"x\",\n)\n"
	buildBazel  = "rule(\n    name = \"x\",\n    deps = [\"//a/b\"],\n)\n"
	buck2Table  = "[dialect]\ndefault = \"buck2\"\n"
	endless     = "def configure():\n    for _ in range(1000000000):\n        pass\n"
)

// enter changes to a new directory with the files.
func enter(t *testing.T, files map[string]string) {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
}

func skyfmt(stdin string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = RunWithIO(context.Background(), args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestDialect(t *testing.T) {
	const rules = "[[dialect.rules]]\npaths = [\"lib\"]\nuse = \"buck2\"\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		args  string
		buck2 bool
		note  string // the start of stderr
	}{
		{"file name", nil, "BUILD", false, ""},
		{"flag", nil, "--dialect=buck2 BUILD", true, ""},
		{"table", map[string]string{"sky.toml": buck2Table}, "BUILD", true, ""},
		{"rule", map[string]string{"sky.toml": rules}, "lib/BUILD", true, ""},
		{"no rule", map[string]string{"sky.toml": rules}, "BUILD", false, ""},
		{"flag over table", map[string]string{"sky.toml": buck2Table}, "--dialect=bazel BUILD", false, ""},
		{"BUCK", nil, "BUCK", true, ""},
		{"name of one host", map[string]string{"sky.toml": buck2Table}, "BUILD.bazel", false, ""},
		{"flag on a name of one host", nil, "--dialect=buck2 BUILD.bazel", false, "skyfmt: note: --dialect=buck2 does not apply to BUILD.bazel"},
		{"type and flag", nil, "--type=build --dialect=buck2 notes.txt", true, ""},
		{"type alone", map[string]string{"sky.toml": buck2Table}, "--type=build notes.txt", false, ""},
		{"type alone on BUCK", nil, "--type=build BUCK", false, ""},
		{"type ignores a broken table", map[string]string{"sky.toml": "[zz]\n"}, "--type=build BUILD", false, ""},
		{"flag ignores a broken table", map[string]string{"sky.toml": "[zz]\n"}, "--dialect=buck2 BUILD", true, ""},
		{"config.sky does not run", map[string]string{"config.sky": endless}, "BUILD", false, ""},
		{"config.sky with a table", map[string]string{"config.sky": endless + "# dialect\n"}, "BUILD", false, "skyfmt: note: "},
		{"both files", map[string]string{"config.sky": endless, "sky.toml": buck2Table}, "BUILD", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			for _, name := range []string{"BUILD", "BUILD.bazel", "BUCK", "lib/BUILD", "notes.txt"} {
				files[name] = buildSource
			}
			for name, content := range tc.files {
				files[name] = content
			}
			enter(t, files)
			want := buildBazel
			if tc.buck2 {
				want = buildSource
			}
			code, stdout, stderr := skyfmt("", strings.Fields(tc.args)...)
			if code != exitOK || stdout != want || !strings.HasPrefix(stderr, tc.note) || (tc.note == "") != (stderr == "") {
				t.Errorf("code %d, stderr %q, got\n%swant\n%s", code, stderr, stdout, want)
			}
			// The engines differ on this source (#479), so the report shows what the
			// default one did.
			_, stdout, _ = skyfmt("", append([]string{"--engine=compare"}, strings.Fields(tc.args)...)...)
			if stdout == "" || strings.Contains(stdout, "-    deps = [\"//a/b\"],") == tc.buck2 {
				t.Errorf("compare: %s", stdout)
			}
		})
	}
}

// The native engine has a mode for the .bzl files of Buck2 too.
func TestDialectSelectsTheKind(t *testing.T) {
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
		path    string
		want    filekind.Kind
	}{
		{"buck2", "", "a.bzl", filekind.KindBzlBuck},
		{"buck2", "", "BUILD", filekind.KindBUCK},
		{"buck2", "", "a.scl", filekind.KindScl},
		{"buck2", "", stdinName, filekind.KindBzlBuck},
		{"buck2", filekind.KindBzl, stdinName, filekind.KindBzlBuck},
		{"buck2", filekind.KindMODULE, stdinName, filekind.KindMODULE},
		{"bazel", "", "a.bzl", filekind.KindBzl},
		{"bazel", "", stdinName, filekind.KindBzl},
		{"starlark", "", "a.bzl", filekind.KindStarlark},
		{"", "", stdinName, filekind.KindStarlark},
		{"", filekind.KindBzl, "BUCK", filekind.KindBzl},
	} {
		kindOf, err := fileKinds(tc.kind, tc.dialect, nil, os.Stderr)
		if err != nil {
			t.Fatal(err)
		}
		if got := kindOf(tc.path); got != tc.want {
			t.Errorf("--dialect=%s --type=%s %s: %q, want %q", tc.dialect, tc.kind, tc.path, got, tc.want)
		}
	}
}

// Input without a name follows the flag, but not the table: the table is about paths.
func TestDialectOfStdin(t *testing.T) {
	enter(t, map[string]string{"sky.toml": buck2Table})
	for args, want := range map[string]string{
		"--type=build":                 buildBazel,
		"--type=build --dialect=buck2": buildSource,
		"--type=build --dialect=bazel": buildBazel,
		"":                             buildSource,
		"--dialect=buck2":              buildSource,
	} {
		if code, stdout, stderr := skyfmt(buildSource, strings.Fields(args)...); code != exitOK || stdout != want || stderr != "" {
			t.Errorf("%q: code %d, stderr %q, got\n%s", args, code, stderr, stdout)
		}
	}
	// So a broken table does not matter.
	enter(t, map[string]string{"sky.toml": "[zz]\n"})
	if code, _, stderr := skyfmt(buildSource); code != exitOK || stderr != "" {
		t.Errorf("standard input reads the config: code %d, stderr %q", code, stderr)
	}
}

func TestDialectErrors(t *testing.T) {
	for _, tc := range []struct{ config, args, want string }{
		{"", "--dialect=buck BUILD", "expected bazel, buck2, starlark"},
		{"[zz]\n", "-w BUILD", `unknown key "zz"`},
		{"[dialect]\ndefault = \"x\"\n", "-w BUILD", `unknown dialect "x"`},
		{"[zz]\n", "--engine=compare BUILD", `unknown key "zz"`},
	} {
		enter(t, map[string]string{"sky.toml": tc.config, "BUILD": buildSource})
		code, stdout, stderr := skyfmt("", strings.Fields(tc.args)...)
		if code != exitError || stdout != "" || !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: code %d, %s%s, want %q", tc.args, code, stdout, stderr, tc.want)
		}
		if got, err := os.ReadFile("BUILD"); err != nil || string(got) != buildSource {
			t.Errorf("%s changed the file: %s, %v", tc.args, got, err)
		}
	}
}

// Without a flag and a table, a file is formatted as before: by its name alone.
func TestDialectDefaultIsTheName(t *testing.T) {
	enter(t, map[string]string{"sky.toml": "[test]\nverbose = true\n"})
	kindOf, err := fileKinds("", "", []string{"x"}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"BUILD", "BUILD.zlib", "BUCK", "TARGETS", "a.bzl", "a.scl", "a.bxl", "a.star", "MODULE.bazel", "WORKSPACE", "Tiltfile", "a.txt", "a.skyi", "x.plz", "config.sky"} {
		if got, want := kindOf(name), formatter.DetectKind(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
