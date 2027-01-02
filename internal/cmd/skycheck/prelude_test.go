package skycheck

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

// Bazel adds every global of //tools/build_rules:prelude_bazel to the BUILD files of
// its repository. See PackageFunction.java and BzlCompileFunction.java in Bazel 9.0.0.
func TestBazelPreludeNames(t *testing.T) {
	const (
		prelude = "tools/build_rules/prelude_bazel"
		defs    = "load(\"//d:d.bzl\", \"LOADED\", renamed = \"ORIGINAL\")\nFOO = 1\n_PRIVATE, [PAIR] = 2, [3]\n\ndef make_it(name):\n    inner = name\n"
		uses    = "print(FOO, LOADED, renamed, _PRIVATE, PAIR, ORIGINAL, inner, NOPE)\nmake_it(name = \"a\")\nlost(name = \"b\")\n"
	)
	all := []string{"FOO", "LOADED", "renamed", "_PRIVATE", "PAIR", "ORIGINAL", "inner", "NOPE", "make_it", "lost"}
	unknown := []string{"ORIGINAL", "inner", "NOPE", "lost"}
	for _, tt := range []struct {
		name  string
		files map[string]string
		check string
		want  []string
	}{
		{"BUILD.bazel", map[string]string{"tools/build_rules/BUILD": "", prelude: defs}, "a/BUILD.bazel", unknown},
		{"BUILD", map[string]string{"tools/build_rules/BUILD.bazel": "", prelude: defs}, "a/BUILD", unknown},
		{"no prelude", map[string]string{"tools/build_rules/BUILD": ""}, "a/BUILD", all},
		{"not a package", map[string]string{prelude: defs}, "a/BUILD", all},
		{"ignored package", map[string]string{"tools/build_rules/BUILD": "", prelude: defs, ".bazelignore": "tools\n"}, "a/BUILD", all},
		{"other repository", map[string]string{"tools/build_rules/BUILD": "", prelude: defs, "sub/MODULE.bazel": ""}, "sub/BUILD", all},
		{"file for another repository", map[string]string{"tools/build_rules/BUILD": "", prelude: defs}, "a/zlib.BUILD", all},
		{".bzl file", map[string]string{"tools/build_rules/BUILD": "", prelude: defs}, "a/a.bzl", all},
		// What an unreadable prelude defines is not known.
		{"syntax error", map[string]string{"tools/build_rules/BUILD": "", prelude: "FOO = (\n"}, "a/BUILD", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"MODULE.bazel": "", "d/BUILD": "", "d/d.bzl": "LOADED = 1\nORIGINAL = 2\n", tt.check: uses}
			for name, src := range tt.files {
				files[name] = src
			}
			writeTree(t, dir, files)
			var out, stderr bytes.Buffer
			RunWithIO(context.Background(), []string{"--json", filepath.Join(dir, tt.check)}, nil, &out, &stderr)
			var report jsonOutput
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatalf("%v\n%s%s", err, out.String(), stderr.String())
			}
			lines := bytes.Split([]byte(uses), []byte("\n"))
			var got []string
			for _, d := range report.Diagnostics {
				if d.Code == "undefined" || d.Code == "unknown-name" {
					got = append(got, string(lines[d.Line-1][d.Column-1:d.EndColumn-1]))
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("unbound names = %q, want %q", got, tt.want)
			}
		})
	}
}
