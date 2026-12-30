package checker

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func bazelBzlOptions() Options {
	opts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	opts.ReportUnused = false
	return opts
}

func bazelBuildOptions() Options {
	opts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBUILD)
	opts.ReportUnused = false
	return opts
}

func contractCodes(t *testing.T, opts Options, filename, src string) []string {
	t.Helper()
	diags, err := New(opts).CheckFile(filename, []byte(src))
	if err != nil {
		t.Fatalf("CheckFile(%s): %v", filename, err)
	}
	var got []string
	for _, d := range diags {
		got = append(got, d.Code)
	}
	return got
}

func contractDiags(t *testing.T, opts Options, filename, src string) []Diagnostic {
	t.Helper()
	diags, err := New(opts).CheckFile(filename, []byte(src))
	if err != nil {
		t.Fatalf("CheckFile(%s): %v", filename, err)
	}
	return diags
}

// --- Dialect gating: Bazel contracts must NOT fire on non-Bazel files ---

func TestBazelContracts_DialectGating(t *testing.T) {
	bzlBug := `
def _impl(a, b):
    return [a.attr.missing]

MyInfo = provider(fields = ["x"])

def _use():
    return MyInfo(y = 1)

my_rule = rule(
    implementation = _impl,
    attrs = {
        "tool": attr.label(executable = True),
    },
)
`
	nonBazelEnvs := []struct {
		name    string
		dialect string
		kind    filekind.Kind
		env     builtins.Environment
	}{
		{
			name:    "plain starlark",
			dialect: "starlark",
			kind:    filekind.KindStarlark,
			env:     builtins.Environment{Names: []string{"rule", "attr", "provider"}},
		},
		{
			name:    "buck2 bzl",
			dialect: "buck2",
			kind:    filekind.KindBzl,
		},
		{
			name:    "buck2 bzl_buck",
			dialect: "buck2",
			kind:    filekind.KindBzlBuck,
		},
		{
			name:    "tilt custom dialect",
			dialect: "tilt",
			kind:    filekind.KindStarlark,
			env:     builtins.Environment{Names: []string{"rule", "attr", "provider"}},
		},
		{
			name:    "copybara custom dialect",
			dialect: "copybara",
			kind:    filekind.KindStarlark,
			env:     builtins.Environment{Names: []string{"rule", "attr", "provider"}},
		},
	}

	contractRuleIDs := map[string]bool{
		"attr-executable-missing-cfg": true,
		"duplicate-label-in-list":     true,
		"rule-attr-accessor-mismatch": true,
		"rule-unknown-attr":           true,
		"run-executable-is-target":    true,
		"ctx-repo-ctx-confusion":      true,
		"provider-unknown-field":      true,
		"callback-signature-mismatch": true,
	}

	for _, tc := range nonBazelEnvs {
		t.Run(tc.name, func(t *testing.T) {
			opts := OptionsFor(predeclared.Provider{}, tc.dialect, tc.kind)
			if len(tc.env.Names) > 0 {
				opts = opts.WithEnvironment(tc.env)
			}
			opts.ReportUnused = false
			for _, d := range contractDiags(t, opts, "defs.bzl", bzlBug) {
				if contractRuleIDs[d.Code] {
					t.Errorf("unexpected Bazel contract diagnostic %q on %s: %s", d.Code, tc.name, d.Message)
				}
			}
		})
	}

	// BUILD duplicate-label check must not run on Buck2 BUCK or plain Starlark or Bazel .bzl.
	buildDup := `cc_library(name = "lib", deps = [":a", "a"])` + "\n"
	for _, tc := range []struct {
		name    string
		dialect string
		kind    filekind.Kind
	}{
		{"buck2 BUCK", "buck2", filekind.KindBUCK},
		{"plain starlark", "starlark", filekind.KindStarlark},
		{"bazel bzl", "bazel", filekind.KindBzl},
	} {
		t.Run("no B11 on "+tc.name, func(t *testing.T) {
			opts := OptionsFor(predeclared.Provider{}, tc.dialect, tc.kind)
			opts.ReportUnused = false
			for _, d := range contractDiags(t, opts, "BUILD", buildDup) {
				if d.Code == "duplicate-label-in-list" {
					t.Errorf("unexpected duplicate-label-in-list on %s: %s", tc.name, d.Message)
				}
			}
		})
	}
}

// --- Rule 1 (B3): attr-executable-missing-cfg ---

func TestBazelContracts_B3_AttrExecutableMissingCfg(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "positive: executable True without cfg",
			src:  `ATTR = attr.label(executable = True)` + "\n",
			want: []string{"attr-executable-missing-cfg"},
		},
		{
			name: "positive: executable True with cfg None",
			src:  `ATTR = attr.label(executable = True, cfg = None)` + "\n",
			want: []string{"attr-executable-missing-cfg"},
		},
		{
			name: "positive: inside rule attrs dict",
			src: `
def _impl(ctx):
    return []

r = rule(
    implementation = _impl,
    attrs = {
        "tool": attr.label(executable = True, allow_files = True),
    },
)
`,
			want: []string{"attr-executable-missing-cfg"},
		},
		{
			name: "negative: executable True with cfg exec",
			src:  `ATTR = attr.label(executable = True, cfg = "exec")` + "\n",
			want: nil,
		},
		{
			name: "negative: executable True with cfg target",
			src:  `ATTR = attr.label(executable = True, cfg = "target")` + "\n",
			want: nil,
		},
		{
			name: "negative: executable False without cfg",
			src:  `ATTR = attr.label(executable = False)` + "\n",
			want: nil,
		},
		{
			name: "negative: executable variable without cfg",
			src: `
def make_attr(is_exec):
    return attr.label(executable = is_exec)
`,
			want: nil,
		},
		{
			name: "negative: kwargs may supply cfg",
			src: `
def make_attr(**kwargs):
    return attr.label(executable = True, **kwargs)
`,
			want: nil,
		},
		{
			name: "negative: shadowed attr is not predeclared",
			src: `
def f(attr):
    return attr.label(executable = True)
`,
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := contractCodes(t, bazelBzlOptions(), "defs.bzl", tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

// --- Rule 2 (B11): duplicate-label-in-list ---

func TestBazelContracts_B11_DuplicateLabelInList(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "positive: exact duplicate in deps",
			src:  `cc_library(name = "lib", deps = ["//a:b", "//a:b"])` + "\n",
			want: []string{"duplicate-label-in-list"},
		},
		{
			name: "positive: package-local colon normalization in srcs",
			src:  `filegroup(name = "fg", srcs = [":foo.txt", "foo.txt"])` + "\n",
			want: []string{"duplicate-label-in-list"},
		},
		{
			name: "positive: package-local bare then colon",
			src:  `cc_library(name = "lib", hdrs = ["a.h", ":a.h"])` + "\n",
			want: []string{"duplicate-label-in-list"},
		},
		{
			name: "positive: multiple known label_list attrs",
			src: `
cc_library(
    name = "lib",
    textual_hdrs = ["t.h", "t.h"],
    data = [":d", "d"],
    exports = ["//e:e", "//e:e"],
    implementation_deps = [":i", ":i"],
)
`,
			want: []string{
				"duplicate-label-in-list",
				"duplicate-label-in-list",
				"duplicate-label-in-list",
				"duplicate-label-in-list",
			},
		},
		{
			name: "positive: external repo exact duplicate",
			src:  `cc_library(name = "lib", deps = ["@foo//bar:baz", "@foo//bar:baz"])` + "\n",
			want: []string{"duplicate-label-in-list"},
		},
		{
			name: "negative: distinct labels",
			src:  `cc_library(name = "lib", srcs = ["a.cc", "b.cc"], deps = ["//a:x", "//b:x"])` + "\n",
			want: nil,
		},
		{
			name: "negative: non-local labels are not normalized to local",
			src:  `cc_library(name = "lib", deps = ["//pkg:foo", "foo", ":bar", "//:bar", "//pkg:pkg", "//pkg"])` + "\n",
			want: nil,
		},
		{
			name: "negative: non-label attribute like copts or tags",
			src:  `cc_library(name = "lib", copts = ["-O2", "-O2"], tags = ["manual", "manual"])` + "\n",
			want: nil,
		},
		{
			name: "negative: list with select skipped",
			src:  `cc_library(name = "lib", deps = select({"//conditions:default": [":a", ":a"]}))` + "\n",
			want: nil,
		},
		{
			name: "negative: list concatenation with + skipped",
			src:  `cc_library(name = "lib", deps = [":a"] + [":a"])` + "\n",
			want: nil,
		},
		{
			name: "negative: list comprehension skipped",
			src:  `cc_library(name = "lib", srcs = [x for x in ["a", "a"]])` + "\n",
			want: nil,
		},
		{
			name: "negative: list containing variable skipped",
			src: `
COMMON = ":c"
cc_library(name = "lib", deps = [COMMON, ":a", ":a"])
`,
			want: nil,
		},
		{
			name: "negative: non-top-level call or assignment list skipped",
			src:  `DEPS = [":a", ":a"]` + "\n",
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := contractCodes(t, bazelBuildOptions(), "BUILD.bazel", tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

// A macro can accept repeated labels, and a loaded name can be a macro.
func TestDuplicateLabelsOfLoadedName(t *testing.T) {
	const srcs = `(name = "m", srcs = ["a.txt", ":a.txt"])` + "\n"
	for _, tc := range []struct {
		src  string
		want string // the severity, or empty for no finding
		note string
	}{
		{"load(\":defs.bzl\", \"mac\")\nmac" + srcs, "warning", "if mac is a rule"},
		{"load(\":defs.bzl\", m = \"mac\")\nm" + srcs, "warning", "if m is a rule"},
		{"load(\":defs.bzl\", \"lib\")\nlib.a.mac" + srcs, "warning", "if lib.a.mac is a rule"},
		{"load(\":defs.bzl\", \"mac\")\nfilegroup" + srcs, "error", ""},
		{"exports_files(srcs = [\"b.txt\", \"b.txt\"])\n", "", ""},
	} {
		var got []Diagnostic
		for _, d := range contractDiags(t, bazelBuildOptions(), "BUILD.bazel", tc.src) {
			if d.Code == "duplicate-label-in-list" {
				got = append(got, d)
			}
		}
		if tc.want == "" {
			if len(got) != 0 {
				t.Errorf("%s: got %v, want nothing", tc.src, got)
			}
		} else if len(got) != 1 || got[0].Severity.String() != tc.want || !strings.HasSuffix(got[0].Message, tc.note) {
			t.Errorf("%s: got %v, want one %s with %q", tc.src, got, tc.want, tc.note)
		}
	}
}

// --- Rule 3 (B1, B2, B6, B14): rule-attr-contract ---

func TestBazelContracts_B2_RuleAttrAccessorMismatch(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "positive: ctx.file on attr.label without allow_single_file",
			src: `
def _impl(ctx):
    return [ctx.file.src]

r = rule(implementation = _impl, attrs = {"src": attr.label()})
`,
			want: []string{"rule-attr-accessor-mismatch"},
		},
		{
			name: "positive: ctx.file on attr.label with allow_files only",
			src: `
def _impl(ctx):
    return [ctx.file.src]

r = rule(implementation = _impl, attrs = {"src": attr.label(allow_files = True)})
`,
			want: []string{"rule-attr-accessor-mismatch"},
		},
		{
			name: "positive: ctx.file on attr.label_list and scalar attrs",
			src: `
def _impl(ctx):
    return [ctx.file.srcs, ctx.file.s, ctx.file.b, ctx.file.i]

r = rule(
    implementation = _impl,
    attrs = {
        "srcs": attr.label_list(allow_files = True),
        "s": attr.string(),
        "b": attr.bool(),
        "i": attr.int(),
    },
)
`,
			want: []string{
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
			},
		},
		{
			name: "positive: ctx.executable on attr.label without executable=True or non-label",
			src: `
def _impl(ctx):
    return [ctx.executable.tool, ctx.executable.flag, ctx.executable.deps]

r = rule(
    implementation = _impl,
    attrs = {
        "tool": attr.label(cfg = "exec"),
        "flag": attr.string(),
        "deps": attr.label_list(),
    },
)
`,
			want: []string{
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
			},
		},
		{
			name: "positive: ctx.files on non-label attrs",
			src: `
def _impl(ctx):
    return [
        ctx.files.s,
        ctx.files.i,
        ctx.files.b,
        ctx.files.sl,
        ctx.files.il,
        ctx.files.sd,
        ctx.files.sld,
    ]

r = rule(
    implementation = _impl,
    attrs = {
        "s": attr.string(),
        "i": attr.int(),
        "b": attr.bool(),
        "sl": attr.string_list(),
        "il": attr.int_list(),
        "sd": attr.string_dict(),
        "sld": attr.string_list_dict(),
    },
)
`,
			want: []string{
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
			},
		},
		{
			name: "negative: valid accessors including allow_single_file False and label_keyed_string_dict",
			src: `
def _impl(ctx):
    return [
        ctx.file.single_true,
        ctx.file.single_list,
        ctx.file.single_false,
        ctx.executable.tool,
        ctx.files.plain_label,
        ctx.files.deps,
        ctx.files.lksd,
        ctx.files.toolchains,
    ]

r = rule(
    implementation = _impl,
    attrs = {
        "single_true": attr.label(allow_single_file = True),
        "single_list": attr.label(allow_single_file = [".txt"]),
        "single_false": attr.label(allow_single_file = False),
        "tool": attr.label(executable = True, cfg = "exec"),
        "plain_label": attr.label(),
        "deps": attr.label_list(),
        "lksd": attr.label_keyed_string_dict(),
    },
)
`,
			want: nil,
		},
		{
			name: "negative: attr.label with kwargs has unknown flags so no FP",
			src: `
def _make(**kw):
    def _impl(ctx):
        return [ctx.file.src, ctx.executable.src]
    return rule(implementation = _impl, attrs = {"src": attr.label(**kw)})
`,
			want: nil,
		},
		{
			name: "negative: hasattr suppresses accessor mismatch",
			src: `
def _impl(ctx):
    if hasattr(ctx.file, "src"):
        return [ctx.file.src]
    return []

r = rule(implementation = _impl, attrs = {"src": attr.label()})
`,
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := contractCodes(t, bazelBzlOptions(), "defs.bzl", tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBazelContracts_B1_RuleUnknownAttr(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "positive: unknown attr on ctx.attr, ctx.file, ctx.files, ctx.executable",
			src: `
def _impl(ctx):
    return [ctx.attr.nope, ctx.file.nope, ctx.files.nope, ctx.executable.nope]

r = rule(implementation = _impl, attrs = {"ok": attr.string()})
`,
			want: []string{
				"rule-unknown-attr",
				"rule-unknown-attr",
				"rule-unknown-attr",
				"rule-unknown-attr",
			},
		},
		{
			name: "positive: unknown attr with merged dict literals via | and dict()",
			src: `
BASE = {"a": attr.string()}

def _impl(ctx):
    return [ctx.attr.a, ctx.attr.b, ctx.attr.c, ctx.attr.missing]

r = rule(
    implementation = _impl,
    attrs = dict(BASE | {"b": attr.int()}, c = attr.bool()),
)
`,
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "positive: unknown attr on repository_rule",
			src: `
def _impl(rctx):
    _ = rctx.attr.name
    _ = rctx.attr.repo_mapping
    _ = rctx.attr.known
    _ = rctx.attr.missing

repo = repository_rule(implementation = _impl, attrs = {"known": attr.string()})
`,
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "positive: unknown output when outputs is a closed dict literal",
			src: `
def _impl(ctx):
    return [ctx.outputs.out, ctx.outputs.missing]

r = rule(implementation = _impl, outputs = {"out": "%{name}.out"})
`,
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "negative: all Bazel implicit attrs allowed on rule",
			src: `
def _impl(ctx):
    return [
        ctx.attr.name,
        ctx.attr.tags,
        ctx.attr.visibility,
        ctx.attr.testonly,
        ctx.attr.features,
        ctx.attr.deprecation,
        ctx.attr.compatible_with,
        ctx.attr.target_compatible_with,
        ctx.attr.exec_compatible_with,
        ctx.attr.restricted_to,
        ctx.attr.toolchains,
        ctx.attr.exec_properties,
        ctx.attr.aspect_hints,
        ctx.attr.package_metadata,
        ctx.attr.applicable_licenses,
    ]

r = rule(implementation = _impl, attrs = {})
`,
			want: nil,
		},
		{
			name: "negative: test implicits and ctx.outputs.executable allowed when test=True",
			src: `
def _impl(ctx):
    return [
        ctx.attr.args,
        ctx.attr.env,
        ctx.attr.env_inherit,
        ctx.attr.size,
        ctx.attr.timeout,
        ctx.attr.flaky,
        ctx.attr.local,
        ctx.attr.shard_count,
        ctx.outputs.executable,
    ]

r = rule(implementation = _impl, test = True, outputs = {"log": "%{name}.log"})
`,
			want: nil,
		},
		{
			name: "negative: build_setting_default allowed when build_setting is set",
			src: `
def _impl(ctx):
    return [ctx.attr.build_setting_default]

r = rule(implementation = _impl, build_setting = config.string())
`,
			want: nil,
		},
		{
			name: "negative: ctx.outputs NOT flagged when outputs kwarg is omitted or callback",
			src: `
def _outputs(name):
    return {"dyn": name + ".out"}

def _impl(ctx):
    return [ctx.outputs.dyn, ctx.outputs.anything]

r1 = rule(implementation = _impl, outputs = _outputs)

def _impl2(ctx):
    return [ctx.outputs.executable]

r2 = rule(implementation = _impl2, executable = True)
`,
			want: nil,
		},
		{
			name: "negative: public exported impl skipped",
			src: `
def my_impl(ctx):
    return [ctx.attr.other]

r = rule(implementation = my_impl, attrs = {})
`,
			want: nil,
		},
		{
			name: "negative: rule with parent, initializer, or kwargs skipped",
			src: `
load(":base.bzl", "BaseRule")

def _impl_parent(ctx):
    return [ctx.attr.inherited]

r1 = rule(implementation = _impl_parent, parent = BaseRule, attrs = {})

def _impl_init(ctx):
    return [ctx.attr.from_init]

def _init(**kw):
    return kw

r2 = rule(implementation = _impl_init, initializer = _init, attrs = {})

def _impl_kw(ctx):
    return [ctx.attr.extra]

def make_rule(**kw):
    return rule(implementation = _impl_kw, attrs = {}, **kw)
`,
			want: nil,
		},
		{
			name: "negative: multiple local rules sharing _impl union their schemas",
			src: `
def _impl(ctx):
    return [ctx.attr.a, ctx.attr.b]

r1 = rule(implementation = _impl, attrs = {"a": attr.string()})
r2 = rule(implementation = _impl, attrs = {"b": attr.int()})
`,
			want: nil,
		},
		{
			name: "negative: multiple rules sharing _impl skipped if any is non-literal",
			src: `
def _impl(ctx):
    return [ctx.attr.dynamic]

def make_extra(extra_attrs):
    return rule(implementation = _impl, attrs = extra_attrs)

r1 = rule(implementation = _impl, attrs = {"a": attr.string()})
`,
			want: nil,
		},
		{
			name: "negative: hasattr suppresses unknown attr",
			src: `
def _impl(ctx):
    if hasattr(ctx.attr, "maybe"):
        return [ctx.attr.maybe]
    return []

r = rule(implementation = _impl, attrs = {})
`,
			want: nil,
		},
		{
			name: "negative: mutated module attrs dict is not treated as closed",
			src: `
ATTRS = {"a": attr.string()}
ATTRS["b"] = attr.int()

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "negative: attrs dict changed by a loaded helper",
			src: `
load(":helpers.bzl", "helpers")

ATTRS = {"a": attr.string()}
helpers.add(ATTRS)

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "negative: attrs dict changed by a helper",
			src: `
ATTRS = {"a": attr.string()}

def _add(attrs):
    attrs["b"] = attr.int()

_add(ATTRS)

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "negative: attrs dict changed by a helper with a keyword",
			src: `
ATTRS = {"a": attr.string()}

def _add(attrs):
    attrs["b"] = attr.int()

_add(attrs = ATTRS)

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "negative: attrs dict changed through a second name",
			src: `
ATTRS = {"a": attr.string()}
OTHER = ATTRS
OTHER["b"] = attr.int()

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "negative: attrs dict changed in a loop",
			src: `
ATTRS = {"a": attr.string()}

def _add():
    for attrs in [ATTRS]:
        attrs["b"] = attr.int()

_add()

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "negative: attrs dict changed as a default value",
			src: `
ATTRS = {"a": attr.string()}

def _add(attrs = ATTRS):
    attrs["b"] = attr.int()

_add()

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "negative: attrs dict changed after a return",
			src: `
ATTRS = {"a": attr.string()}

def _get():
    return ATTRS

_get()["b"] = attr.int()

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "negative: attrs dict changed as a starred argument",
			src: `
ATTRS = {"a": attr.string()}

def _add(attrs):
    attrs["b"] = attr.int()

_add(*[ATTRS])

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "negative: attrs dict changed by a loaded function named update",
			src: `
load(":helpers.bzl", "helpers")

ATTRS = {"a": attr.string()}
helpers.update(ATTRS)

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: nil,
		},
		{
			name: "positive: loops and strings only read the attrs dict",
			src: `
ATTRS = {"a": attr.string()}
NAMES = [n for n in ATTRS]
TEXT = ", ".join(ATTRS) + "{}".format(ATTRS)

def _names():
    for name in ATTRS:
        print(name)

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "positive: a named attribute in a named dict keeps its type",
			src: `
SRC = attr.label()
OTHER = SRC
ATTRS = {"src": SRC, "other": OTHER}

def _impl(ctx):
    return [ctx.file.src, ctx.file.other]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: []string{"rule-attr-accessor-mismatch", "rule-attr-accessor-mismatch"},
		},
		{
			name: "positive: calls that only read or copy the attrs dict",
			src: `
ATTRS = {"a": attr.string()}
COPY = dict(ATTRS)
MORE = {}
MORE.update(ATTRS)
print(ATTRS)
r2 = rule(implementation = lambda ctx: [], attrs = ATTRS)

def _impl(ctx):
    return [ctx.attr.b]

r = rule(implementation = _impl, attrs = ATTRS)
`,
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "negative: _impl also passed to aspect escapes and is skipped",
			src: `
def _impl(ctx):
    return [ctx.attr.aspect_only]

r = rule(implementation = _impl, attrs = {})
a = aspect(implementation = _impl, attrs = {"aspect_only": attr.string()})
`,
			// B8 still flags aspect(implementation = _impl) because _impl takes 1 arg instead of 2,
			// while B1 skips _impl because it escaped outside rule().
			want: []string{"callback-signature-mismatch"},
		},
		{
			name: "negative: shadowed rule is not predeclared",
			src: `
def rule(implementation, attrs = None):
    return (implementation, attrs)

def _impl(ctx):
    return [ctx.attr.anything]

r = rule(implementation = _impl, attrs = {})
`,
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := contractCodes(t, bazelBzlOptions(), "defs.bzl", tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBazelContracts_B6_RunExecutableIsTarget(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "positive: executable = ctx.attr.<label_attr>",
			src: `
def _impl(ctx):
    out = ctx.actions.declare_file("out")
    ctx.actions.run(executable = ctx.attr.tool, outputs = [out])
    return [DefaultInfo(files = depset([out]))]

r = rule(
    implementation = _impl,
    attrs = {"tool": attr.label(executable = True, cfg = "exec")},
)
`,
			want: []string{"run-executable-is-target"},
		},
		{
			name: "negative: executable = ctx.attr.<string_attr> is valid in Bazel",
			src: `
def _impl(ctx):
    out = ctx.actions.declare_file("out")
    ctx.actions.run(executable = ctx.attr.tool_path, outputs = [out])
    return [DefaultInfo(files = depset([out]))]

r = rule(
    implementation = _impl,
    attrs = {"tool_path": attr.string()},
)
`,
			want: nil,
		},
		{
			name: "negative: executable = ctx.executable.<label_attr> is valid",
			src: `
def _impl(ctx):
    out = ctx.actions.declare_file("out")
    ctx.actions.run(executable = ctx.executable.tool, outputs = [out])
    return [DefaultInfo(files = depset([out]))]

r = rule(
    implementation = _impl,
    attrs = {"tool": attr.label(executable = True, cfg = "exec")},
)
`,
			want: nil,
		},
		{
			name: "negative: shared _impl where one rule uses attr.string and one uses attr.label",
			src: `
def _impl(ctx):
    out = ctx.actions.declare_file("out")
    ctx.actions.run(executable = ctx.attr.tool, outputs = [out])
    return [DefaultInfo(files = depset([out]))]

r1 = rule(implementation = _impl, attrs = {"tool": attr.label(executable = True, cfg = "exec")})
r2 = rule(implementation = _impl, attrs = {"tool": attr.string()})
`,
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := contractCodes(t, bazelBzlOptions(), "defs.bzl", tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBazelContracts_B14_CtxRepoCtxConfusion(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "positive: repository_rule using ctx.actions and ctx.outputs",
			src: `
def _repo_impl(ctx):
    ctx.actions.write(ctx.outputs.out, "hi")

repo = repository_rule(implementation = _repo_impl)
`,
			want: []string{"ctx-repo-ctx-confusion", "ctx-repo-ctx-confusion"},
		},
		{
			name: "positive: build rule using repository_ctx methods",
			src: `
def _rule_impl(ctx):
    ctx.download(url = "https://example.com", output = "a")
    ctx.download_and_extract(url = "https://example.com")
    ctx.execute(["echo", "hi"])
    _ = ctx.which("sh")
    return []

r = rule(implementation = _rule_impl)
`,
			want: []string{
				"ctx-repo-ctx-confusion",
				"ctx-repo-ctx-confusion",
				"ctx-repo-ctx-confusion",
				"ctx-repo-ctx-confusion",
			},
		},
		{
			name: "negative: valid repository_ctx and valid rule ctx",
			src: `
def _repo_impl(rctx):
    rctx.file("BUILD.bazel", "")
    rctx.download(url = "https://example.com", output = "a")
    rctx.execute(["true"])
    _ = rctx.which("sh")

repo = repository_rule(implementation = _repo_impl)

def _rule_impl(ctx):
    out = ctx.actions.declare_file("out")
    ctx.actions.write(out, "hi")
    return [DefaultInfo(files = depset([out]))]

r = rule(implementation = _rule_impl)
`,
			want: nil,
		},
		{
			name: "negative: hasattr(ctx, ...) suppresses confusion",
			src: `
def _repo_impl(ctx):
    if hasattr(ctx, "actions"):
        ctx.actions.write("a", "b")

repo = repository_rule(implementation = _repo_impl)
`,
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := contractCodes(t, bazelBzlOptions(), "defs.bzl", tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

// --- Rule 4 (B7): provider-unknown-field ---

func TestBazelContracts_B7_ProviderUnknownField(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "positive: unknown kwarg on list-fields provider",
			src: `
MyInfo = provider(fields = ["a", "b"])

def make():
    return MyInfo(a = 1, c = 2)
`,
			want: []string{"provider-unknown-field"},
		},
		{
			name: "positive: unknown kwarg on dict-fields provider",
			src: `
MyInfo = provider(fields = {"a": "doc a", "b": "doc b"})

def make():
    return MyInfo(typo = 1)
`,
			want: []string{"provider-unknown-field"},
		},
		{
			name: "positive: unknown field on v = MyInfo(...) and v = target[MyInfo]",
			src: `
MyInfo = provider(fields = ["a", "b"])

def use(target):
    v1 = MyInfo(a = 1)
    v2 = target[MyInfo]
    return (v1.a, v1.missing1, v2.b, v2.missing2)
`,
			want: []string{"provider-unknown-field", "provider-unknown-field"},
		},
		{
			name: "positive: _, _raw = provider(fields=..., init=...) checks _raw only",
			src: `
def _init(x):
    return {"a": x}

MyInfo, _raw = provider(fields = ["a"], init = _init)

def use():
    _ = MyInfo(custom_arg = 1)
    v = _raw(bad_kw = 2)
    return v.bad_field
`,
			want: []string{"provider-unknown-field", "provider-unknown-field"},
		},
		{
			name: "negative: open provider without fields accepts anything",
			src: `
OpenInfo = provider(doc = "open")

def use(target):
    v = OpenInfo(anything = 1)
    v2 = target[OpenInfo]
    return (v.whatever, v2.elsewhere)
`,
			want: nil,
		},
		{
			name: "positive: a tuple with a second name cannot change",
			src: `
FIELDS = ("a",)
SAME = FIELDS
MyInfo = provider(fields = SAME)

def make():
    return MyInfo(b = 1)
`,
			want: []string{"provider-unknown-field"},
		},
		{
			name: "negative: fields list that grows through a second name",
			src: `
FIELDS = ["a"]
MORE = FIELDS
MORE.append("b")
MyInfo = provider(fields = FIELDS)

def make():
    return MyInfo(b = 1)
`,
			want: nil,
		},
		{
			name: "negative: constructor with **kwargs skipped",
			src: `
MyInfo = provider(fields = ["a"])

def make(**kw):
    return MyInfo(unknown = 1, **kw)
`,
			want: nil,
		},
		{
			name: "negative: reassigned variable skipped",
			src: `
MyInfo = provider(fields = ["a"])

def use(flag, other):
    v = MyInfo(a = 1)
    if flag:
        v = other
    return v.extra
`,
			want: nil,
		},
		{
			name: "negative: hasattr(v, field) suppresses unknown field",
			src: `
MyInfo = provider(fields = ["a"])

def use(target):
    v = target[MyInfo]
    if hasattr(v, "legacy"):
        return v.legacy
    return v.a
`,
			want: nil,
		},
		{
			name: "negative: dict lookup using provider as key is not target[MyInfo]",
			src: `
MyInfo = provider(fields = ["a"])

def use():
    table = {MyInfo: struct(extra = 1)}
    v = table[MyInfo]
    return v.extra
`,
			want: nil,
		},
		{
			name: "negative: the result of a call can be a dict",
			src: `
MyInfo = provider(fields = ["a"])

def _by_provider(targets):
    return {MyInfo: [t for t in targets if MyInfo in t]}

def use(targets):
    direct = _by_provider(targets)[MyInfo]
    direct.append(1)
    groups = _by_provider(targets)
    stored = groups[MyInfo]
    stored.append(1)
`,
			want: nil,
		},
		{
			name: "negative: other dicts",
			src: `
load(":kinds.bzl", "LOADED")

MyInfo = provider(fields = ["a"])

KINDS = {MyInfo: struct(extra = 1)}

def use(targets, flag):
    v1 = KINDS[MyInfo]
    v2 = LOADED[MyInfo]
    comprehension = {p: struct(extra = 1) for p in [MyInfo]}
    v3 = comprehension[MyInfo]
    either = {MyInfo: struct(extra = 1)} if flag else None
    v4 = either[MyInfo]
    joined = {} | {MyInfo: struct(extra = 1)}
    v5 = joined[MyInfo]
    return (v1.extra, v2.extra, v3.extra, v4.extra, v5.extra)
`,
			want: nil,
		},
		{
			name: "positive: targets from attributes, loops and other variables",
			src: `
MyInfo = provider(fields = ["a"])

def _impl(ctx):
    dep = ctx.attr.dep
    v1 = dep[MyInfo]
    v2 = ctx.attr.deps[0][MyInfo]
    for target in ctx.attr.deps:
        v3 = target[MyInfo]
        print(v3.missing)
    v4 = getattr(ctx.attr, "dep")[MyInfo]
    return (v1.missing, v2.missing, v4.missing)
`,
			want: []string{"provider-unknown-field", "provider-unknown-field", "provider-unknown-field", "provider-unknown-field"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := contractCodes(t, bazelBzlOptions(), "defs.bzl", tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

// --- Rule 5 (B8): callback-signature-mismatch ---

func TestBazelContracts_B8_CallbackSignatureMismatch(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "positive: rule impl taking 0 args or 2 required args",
			src: `
def _zero():
    return []

def _two(target, ctx):
    return []

r1 = rule(implementation = _zero)
r2 = rule(implementation = _two)
`,
			want: []string{"callback-signature-mismatch", "callback-signature-mismatch"},
		},
		{
			name: "positive: repository_rule and module_extension impl taking 2 args",
			src: `
def _repo(a, b):
    pass

def _ext():
    pass

repo = repository_rule(implementation = _repo)
ext = module_extension(implementation = _ext)
`,
			want: []string{"callback-signature-mismatch", "callback-signature-mismatch"},
		},
		{
			name: "positive: aspect impl taking 1 arg or 3 args",
			src: `
def _one(ctx):
    return []

def _three(target, ctx, extra):
    return []

a1 = aspect(implementation = _one)
a2 = aspect(implementation = _three)
`,
			want: []string{"callback-signature-mismatch", "callback-signature-mismatch"},
		},
		{
			name: "positive: positional implementation argument",
			src: `
def _bad():
    return []

r = rule(_bad)
`,
			want: []string{"callback-signature-mismatch"},
		},
		{
			name: "positive: required keyword-only parameter",
			src: `
def _kwonly(ctx, *, flag):
    return [ctx, flag]

r = rule(implementation = _kwonly)
`,
			want: []string{"callback-signature-mismatch"},
		},
		{
			name: "negative: valid signatures including defaults, *args, **kwargs, optional kw-only",
			src: `
def _rule_ok(ctx):
    return []

def _rule_default(ctx, extra = 1):
    return []

def _rule_varargs(*args):
    return []

def _rule_kwargs(ctx, **kwargs):
    return []

def _rule_opt_kwonly(ctx, *, flag = True):
    return []

def _aspect_ok(target, ctx):
    return []

def _aspect_default(target, ctx, extra = None):
    return []

def _aspect_varargs(target, *args):
    return []

r1 = rule(implementation = _rule_ok)
r2 = rule(implementation = _rule_default)
r3 = rule(implementation = _rule_varargs)
r4 = rule(implementation = _rule_kwargs)
r5 = rule(implementation = _rule_opt_kwonly)
repo = repository_rule(implementation = _rule_ok)
ext = module_extension(implementation = _rule_ok)
a1 = aspect(implementation = _aspect_ok)
a2 = aspect(implementation = _aspect_default)
a3 = aspect(implementation = _aspect_varargs)
`,
			want: nil,
		},
		{
			name: "negative: shadowed rule/aspect is not predeclared",
			src: `
def aspect(implementation):
    return implementation

def _one(ctx):
    return [ctx]

a = aspect(implementation = _one)
`,
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := contractCodes(t, bazelBzlOptions(), "defs.bzl", tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBazelContracts_MessagesAreActionable(t *testing.T) {
	diags := contractDiags(t, bazelBzlOptions(), "defs.bzl", `
def _impl(ctx):
    out = ctx.actions.declare_file("out")
    ctx.actions.run(executable = ctx.attr.tool, outputs = [out])
    return [ctx.file.tool, ctx.attr.unknown_one]

r = rule(
    implementation = _impl,
    attrs = {"tool": attr.label(executable = True)},
)
`)
	wantCodes := []string{
		"run-executable-is-target",
		"rule-attr-accessor-mismatch",
		"rule-unknown-attr",
		"attr-executable-missing-cfg",
	}
	var gotCodes []string
	for _, d := range diags {
		gotCodes = append(gotCodes, d.Code)
		if d.Severity != SeverityError {
			t.Errorf("diagnostic %q has severity %v, want error", d.Code, d.Severity)
		}
		if strings.TrimSpace(d.Message) == "" {
			t.Errorf("diagnostic %q has empty message", d.Code)
		}
	}
	if !slices.Equal(gotCodes, wantCodes) {
		t.Errorf("codes = %v, want %v (diags: %+v)", gotCodes, wantCodes, diags)
	}
}

func generateRealisticBazelBzl(sections int) []byte {
	var b strings.Builder
	b.WriteString(`"""Realistic large Bazel .bzl module for checker benchmarking."""

load("@rules_cc//cc:defs.bzl", "CcInfo", "cc_common")
load("//tools:helpers.bzl", "format_flags", "normalize_path")

_BASE_ATTRS = {
    "srcs": attr.label_list(allow_files = True),
    "deps": attr.label_list(),
    "data": attr.label_list(allow_files = True),
    "defines": attr.string_list(),
    "copts": attr.string_list(),
    "tool": attr.label(executable = True, cfg = "exec"),
    "config": attr.label(allow_single_file = True),
}

_MUTABLE_CACHE = {}
_MUTABLE_CACHE["init"] = True
_MUTABLE_LIST = []
_MUTABLE_LIST.append("seed")

_COMMON_FIELDS = ["files", "flags", "transitive_deps", "label"]
`)
	for i := range sections {
		fmt.Fprintf(&b, `
_SECTION_%d_ATTRS = _BASE_ATTRS | {
    "extra_%d": attr.string(default = "v%d"),
    "out_%d": attr.output(),
}

Section%dInfo = provider(
    doc = "Provider for section %d",
    fields = _COMMON_FIELDS,
)

def _helper_%d(ctx, inputs, extra = "", flags = None):
    seen = {}
    items = [normalize_path(f.path) for f in inputs if f.extension != "tmp"]
    pairs = {k: v for k, v in [("a", extra), ("b", ctx.label.name)] if v}
    if flags:
        for flag in flags:
            seen[flag] = True
    formatted = format_flags(items, seen.keys(), pairs)
    return formatted

def _rule_impl_%d(ctx):
    out = ctx.outputs.out_%d
    cfg_file = ctx.file.config
    tool = ctx.executable.tool
    flags = _helper_%d(ctx, ctx.files.srcs, extra = ctx.attr.extra_%d, flags = ctx.attr.copts)
    dep_infos = [dep[Section%dInfo] for dep in ctx.attr.deps if Section%dInfo in dep]
    first_flags = []
    for info in dep_infos:
        first_flags.extend(info.flags)
    if hasattr(ctx.attr, "optional_flag"):
        first_flags.append(ctx.attr.optional_flag)
    ctx.actions.run(
        outputs = [out],
        inputs = depset(ctx.files.srcs + ([cfg_file] if cfg_file else [])),
        executable = tool,
        arguments = flags + first_flags + [cc_common.merge_cc_infos.__name__ if hasattr(cc_common, "merge_cc_infos") else ""],
        mnemonic = "Section%dBuild",
    )
    info = Section%dInfo(
        files = depset([out]),
        flags = flags,
        transitive_deps = depset(ctx.files.data),
        label = ctx.label,
    )
    _ = (info.files, info.flags, info.transitive_deps, info.label, CcInfo, _MUTABLE_CACHE, _MUTABLE_LIST)
    return [DefaultInfo(files = info.files), info]

section_%d_rule = rule(
    implementation = _rule_impl_%d,
    attrs = _SECTION_%d_ATTRS,
)

def _aspect_impl_%d(target, ctx):
    _ = (target, ctx)
    return []

section_%d_aspect = aspect(
    implementation = _aspect_impl_%d,
    attr_aspects = ["deps"],
)
`, i, i, i, i, i, i, i, i, i, i, i, i, i, i, i, i, i, i, i, i, i)
	}
	return []byte(b.String())
}

func BenchmarkCheckerBazelBzl(b *testing.B) {
	opts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	c := New(opts)
	for _, sections := range []int{10, 40} {
		input := generateRealisticBazelBzl(sections)
		b.Run(fmt.Sprintf("sections_%d", sections), func(b *testing.B) {
			// Verify valid input before measuring.
			diags, err := c.CheckFile("rules.bzl", input)
			if err != nil {
				b.Fatal(err)
			}
			for _, d := range diags {
				if d.Severity == SeverityError {
					b.Fatalf("unexpected error diagnostic in benchmark fixture: %+v", d)
				}
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(input)))
			b.ResetTimer()
			for b.Loop() {
				diags, err = c.CheckFile("rules.bzl", input)
				if err != nil {
					b.Fatal(err)
				}
			}
			for _, d := range diags {
				if d.Severity == SeverityError {
					b.Fatalf("unexpected error diagnostic: %+v", d)
				}
			}
		})
	}
}

func TestFileIndexConsistency_AssertFailsAndCombinedChecks(t *testing.T) {
	src := `load("//tools:helpers.bzl", "used_fn", "unused_fn")

_ATTRS = {
    "tool": attr.label(executable = True, cfg = "exec"),
    "srcs": attr.label_list(),
}

MyInfo = provider(fields = ["ok"])

def _helper(a):
    return a

def _impl(ctx):
    dead_local = 1
    info = MyInfo(ok = used_fn(ctx.executable.tool))
    _ = info.missing_field
    _ = ctx.attr.no_such_attr
    _ = _helper(1, 2)
    _ = "%s %s" % (1,)
    _ = {"k": 1, "k": 2}
    assert.fails(lambda: _helper(1, 2), "too many")
    assert.fails(lambda: {"dup": 1, "dup": 2}, "duplicate")
    assert.fails(lambda: "%s %s" % (1,), "format")
    return [info]

my_rule = rule(
    implementation = _impl,
    attrs = _ATTRS,
)
`
	opts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	opts.Predeclared["assert"] = true
	opts.Syntax.ReservesAssert = false
	diags, err := New(opts).CheckFile("combined.bzl", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile: %v", err)
	}
	wantCodes := []string{
		"unused",                 // unused_fn
		"unused",                 // dead_local
		"provider-unknown-field", // info.missing_field
		"rule-unknown-attr",      // ctx.attr.no_such_attr
		"call-arguments",         // _helper(1, 2) outside assert.fails only
		"format-percent-mismatch",
		"duplicate-dict-key",
	}
	var gotCodes []string
	for _, d := range diags {
		gotCodes = append(gotCodes, d.Code)
	}
	if !slices.Equal(gotCodes, wantCodes) {
		t.Errorf("codes = %v, want %v\ndiags: %+v", gotCodes, wantCodes, diags)
	}
}
