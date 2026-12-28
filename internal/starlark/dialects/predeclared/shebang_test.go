package predeclared

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestShebangCommand(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		// Positive lucicfg variants.
		{"env lucicfg", "#!/usr/bin/env lucicfg\n", "lucicfg"},
		{"env lucicfg with args", "#!/usr/bin/env lucicfg generate\n", "lucicfg"},
		{"env -S lucicfg", "#!/usr/bin/env -S lucicfg\n", "lucicfg"},
		{"env -S lucicfg with args", "#!/usr/bin/env -S lucicfg generate -o out\n", "lucicfg"},
		{"env -S -- lucicfg", "#!/usr/bin/env -S -- lucicfg\n", "lucicfg"},
		{"env -S glued", "#!/usr/bin/env -Slucicfg\n", "lucicfg"},
		{"env -S quoted", "#!/usr/bin/env -S \"lucicfg generate\"\n", "lucicfg"},
		{"env --split-string=", "#!/usr/bin/env --split-string=lucicfg\n", "lucicfg"},
		{"env with env var", "#!/usr/bin/env FOO=1 lucicfg\n", "lucicfg"},
		{"env with -u var", "#!/usr/bin/env -u HOME lucicfg\n", "lucicfg"},
		{"env with -i and -S", "#!/usr/bin/env -i -S BAR=2 lucicfg\n", "lucicfg"},
		{"env with absolute path", "#!/usr/bin/env /opt/depot_tools/lucicfg\n", "lucicfg"},
		{"direct /usr/bin/lucicfg", "#!/usr/bin/lucicfg\n", "lucicfg"},
		{"direct /usr/local/bin/lucicfg", "#!/usr/local/bin/lucicfg generate\n", "lucicfg"},
		{"space after shebang", "#! /usr/bin/env lucicfg\n", "lucicfg"},
		{"CRLF line ending", "#!/usr/bin/env lucicfg\r\nluci.project()\r\n", "lucicfg"},
		{"UTF-8 BOM before shebang", "\xef\xbb\xbf#!/usr/bin/env lucicfg\n", "lucicfg"},
		{"no trailing newline", "#!/usr/bin/env lucicfg", "lucicfg"},

		// Other commands and negative cases.
		{"env python3", "#!/usr/bin/env python3\n", "python3"},
		{"env starlark", "#!/usr/bin/env starlark\n", "starlark"},
		{"prefix mismatch lucicfg2", "#!/usr/bin/env lucicfg2\n", "lucicfg2"},
		{"env -u eats lucicfg", "#!/usr/bin/env -u lucicfg\n", ""},
		{"env var named LUCICFG", "#!/usr/bin/env LUCICFG=1 python3\n", "python3"},
		{"comment not shebang", "# #!/usr/bin/env lucicfg\n", ""},
		{"shebang on line 2", "\n#!/usr/bin/env lucicfg\n", ""},
		{"plain source", "x = 1\n", ""},
		{"empty source", "", ""},
		{"bare shebang", "#!\n", ""},
		{"bare env", "#!/usr/bin/env\n", ""},
		{"env -S only", "#!/usr/bin/env -S\n", ""},
		{"env -- only", "#!/usr/bin/env --\n", ""},
		{"root slash only", "#!/\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shebangCommand([]byte(tt.src)); got != tt.want {
				t.Errorf("shebangCommand(%q) = %q, want %q", tt.src, got, tt.want)
			}
		})
	}
}

func TestShebang_Lucicfg(t *testing.T) {
	if !slices.IsSorted(LucicfgNames) {
		t.Error("LucicfgNames must be sorted")
	}
	for i := 1; i < len(LucicfgNames); i++ {
		if LucicfgNames[i-1] == LucicfgNames[i] {
			t.Errorf("duplicate name %q in LucicfgNames", LucicfgNames[i])
		}
	}

	env, host, ok := Shebang([]byte("#!/usr/bin/env lucicfg\n"))
	if !ok || host != "lucicfg" || env.Openness != builtins.Open {
		t.Fatalf("Shebang(lucicfg) = (%+v, %q, %v), want open lucicfg env", env, host, ok)
	}
	for _, want := range []string{"acl", "buildbucket", "cq", "exec", "io", "json", "luci", "lucicfg", "proto", "resultdb", "scheduler", "stacktrace", "struct", "swarming", "time", "to_json"} {
		if !slices.Contains(env.Names, want) {
			t.Errorf("LucicfgNames missing %q", want)
		}
	}

	// Returned slice must be a copy.
	env.Names[0] = "clobbered"
	again, _, _ := Shebang([]byte("#!/usr/bin/env lucicfg\n"))
	if again.Names[0] == "clobbered" {
		t.Error("Shebang shares its Names slice with callers")
	}

	// Unrecognized shebangs and plain files return false.
	for _, src := range []string{
		"x = 1\n",
		"#!/usr/bin/env python3\n",
		"#!/usr/bin/env starlark\n",
		"#!/usr/bin/env lucicfg-custom\n",
	} {
		if env, host, ok := Shebang([]byte(src)); ok || host != "" || len(env.Names) != 0 || env.Openness != builtins.Closed {
			t.Errorf("Shebang(%q) = (%+v, %q, %v), want zero/false", src, env, host, ok)
		}
	}
}

func TestShebangFor_Eligibility(t *testing.T) {
	src := []byte("#!/usr/bin/env lucicfg\n")
	tests := []struct {
		name  string
		path  string
		class classifier.Classification
		want  bool
	}{
		{
			name:  "default .star by name",
			path:  "infra/config/main.star",
			class: classifier.Classification{Dialect: "starlark", FileKind: filekind.KindStarlark, Reason: classifier.Reason{By: "name"}},
			want:  true,
		},
		{
			name:  "default .star without reason",
			path:  "main.star",
			class: classifier.Classification{Dialect: "starlark", FileKind: filekind.KindStarlark},
			want:  true,
		},
		{
			name:  "extensionless executable script",
			path:  "infra/config/main",
			class: classifier.Classification{Dialect: "starlark", FileKind: filekind.KindUnknown, Reason: classifier.Reason{By: "name"}},
			want:  true,
		},
		{
			name:  "explicit --dialect=starlark flag overrides shebang",
			path:  "main.star",
			class: classifier.Classification{Dialect: "starlark", FileKind: filekind.KindStarlark, Reason: classifier.Reason{By: "flag"}},
			want:  false,
		},
		{
			name:  "config rule overrides shebang",
			path:  "main.star",
			class: classifier.Classification{Dialect: "starlark", FileKind: filekind.KindStarlark, Reason: classifier.Reason{By: "rule"}},
			want:  false,
		},
		{
			name:  "config default overrides shebang",
			path:  "main.star",
			class: classifier.Classification{Dialect: "starlark", FileKind: filekind.KindStarlark, Reason: classifier.Reason{By: "default"}},
			want:  false,
		},
		{
			name:  "custom dialect file wins over shebang",
			path:  "main.star",
			class: classifier.Classification{Dialect: "custom", FileKind: filekind.KindStarlark, Reason: classifier.Reason{By: "definition"}},
			want:  false,
		},
		{
			name:  "bazel .bzl ignores shebang",
			path:  "defs.bzl",
			class: classifier.Classification{Dialect: "bazel", FileKind: filekind.KindBzl, Reason: classifier.Reason{By: "name"}},
			want:  false,
		},
		{
			name:  "please BUILD.plz ignores shebang",
			path:  "BUILD.plz",
			class: classifier.Classification{Dialect: "starlark", FileKind: filekind.KindBUILD, Reason: classifier.Reason{By: "name"}},
			want:  false,
		},
		{
			name:  "skytest file keeps skytest env",
			path:  "foo_test.star",
			class: classifier.Classification{Dialect: "starlark", FileKind: filekind.KindStarlark, Reason: classifier.Reason{By: "name"}},
			want:  false,
		},
		{
			name:  "sky config file keeps sky config env",
			path:  "sky.star",
			class: classifier.Classification{Dialect: "starlark", FileKind: filekind.KindStarlark, Reason: classifier.Reason{By: "name"}},
			want:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, got := ShebangFor(tt.path, tt.class, src)
			if got != tt.want {
				t.Errorf("ShebangFor(%q, %+v) ok = %v, want %v", tt.path, tt.class, got, tt.want)
			}
		})
	}
}

func TestShebang_CheckerIntegration(t *testing.T) {
	const lucicfgScript = `#!/usr/bin/env lucicfg

lucicfg.check_version("1.30.9")
lucicfg.config(lint_checks = ["default"])

luci.project(
    name = "demo",
    acls = [acl.entry(roles = acl.CQ_COMMITTER, groups = "all")],
)

luci.builder(
    name = "linux",
    execution_timeout = 30 * time.minute,
    swarming_tags = ["vpython:native-python-wrapper"],
    properties = {"cfg": json.encode(struct(a = 1))},
)

luci.cq_tryjob_verifier(
    builder = "linux",
    mode_allowlist = [cq.MODE_DRY_RUN],
)

_p = proto.new_descriptor_set
_s = swarming.dimension
_io = io.read_file
`
	env, host, ok := Shebang([]byte(lucicfgScript))
	if !ok || host != "lucicfg" {
		t.Fatalf("Shebang = (%q, %v), want lucicfg/true", host, ok)
	}
	c := checker.New(checker.OptionsFor(Provider{}, "starlark", filekind.KindStarlark).WithEnvironment(env))
	if diags := check(t, c, "infra/config/main.star", lucicfgScript); len(diags) != 0 {
		t.Errorf("expected 0 diagnostics for valid lucicfg script, got %v", diags)
	}

	// Real bugs are still caught: syntax errors, unused locals, top-level reassignment, and typos.
	typoDiags := check(t, c, "infra/config/main.star", "#!/usr/bin/env lucicfg\nlucicgf.config()\n")
	if len(typoDiags) != 1 || typoDiags[0].Code != "unknown-name" || typoDiags[0].Severity != checker.SeverityWarning {
		t.Errorf("typo in lucicfg: got %v, want 1 unknown-name warning", typoDiags)
	}

	unusedDiags := check(t, c, "infra/config/main.star", "#!/usr/bin/env lucicfg\ndef f():\n    is_static = True\n    return 1\n")
	if len(unusedDiags) != 1 || unusedDiags[0].Code != "unused" {
		t.Errorf("unused local in lucicfg: got %v, want 1 unused warning", unusedDiags)
	}

	syntaxDiags := check(t, c, "infra/config/main.star", "#!/usr/bin/env lucicfg\ndef f(:\n")
	if len(syntaxDiags) != 1 || syntaxDiags[0].Code != "parse-error" {
		t.Errorf("syntax error in lucicfg: got %v, want 1 parse-error", syntaxDiags)
	}

	reassignDiags := check(t, c, "infra/config/main.star", "#!/usr/bin/env lucicfg\nX = 1\nX = 2\n")
	if len(reassignDiags) != 1 || reassignDiags[0].Code != "resolve-error" {
		t.Errorf("global reassign in lucicfg: got %v, want 1 resolve-error", reassignDiags)
	}
}
