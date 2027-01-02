package checker

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// dedent strips common leading indentation from a multi-line raw string
// literal, removing one leading newline and whitespace on the closing line.
func dedent(s string) string {
	s = strings.TrimPrefix(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines[len(lines)-1] = ""
	}

	prefix := ""
	havePrefix := false
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		ws := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if !havePrefix {
			prefix = ws
			havePrefix = true
			continue
		}
		n := min(len(prefix), len(ws))
		i := 0
		for i < n && prefix[i] == ws[i] {
			i++
		}
		prefix = prefix[:i]
	}

	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			lines[i] = ""
			continue
		}
		lines[i] = strings.TrimPrefix(line, prefix)
	}

	return strings.Join(lines, "\n")
}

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

func contractDiags(t *testing.T, opts Options, filename, src string) []Diagnostic {
	t.Helper()

	diags, err := New(opts).CheckFile(filename, []byte(src))
	if err != nil {
		t.Fatalf("CheckFile(%s): %v", filename, err)
	}

	return diags
}

func contractCodes(t *testing.T, opts Options, filename, src string) []string {
	t.Helper()

	var got []string
	for _, d := range contractDiags(t, opts, filename, src) {
		got = append(got, d.Code)
	}

	return got
}

type contractCase struct {
	name string
	src  string
	want []string
}

func runContractCases(t *testing.T, opts Options, filename string, cases []contractCase) {
	t.Helper()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := contractCodes(t, opts, filename, tc.src)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("diagnostic codes mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// --- Dialect gating: Bazel contracts must NOT fire on non-Bazel files ---

func TestBazelContracts_DialectGating(t *testing.T) {
	bzlBug := dedent(`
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
	`)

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

	// BUILD duplicate-label check must not run on Buck2 BUCK, plain Starlark, or Bazel .bzl.
	buildDup := `cc_library(name = "lib", deps = [":a", "a"])` + "\n"
	nonBuildEnvs := []struct {
		name    string
		dialect string
		kind    filekind.Kind
	}{
		{name: "buck2 BUCK", dialect: "buck2", kind: filekind.KindBUCK},
		{name: "plain starlark", dialect: "starlark", kind: filekind.KindStarlark},
		{name: "bazel bzl", dialect: "bazel", kind: filekind.KindBzl},
	}

	for _, tc := range nonBuildEnvs {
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

func TestBazelContracts_AttrInvalidCfg(t *testing.T) {
	const msgFmt = `attr.%s: cfg must be "target", "exec" or a transition, not %q`

	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "data",
			src:  `A = attr.label(cfg = "data")` + "\n",
			want: fmt.Sprintf(msgFmt, "label", "data"),
		},
		{
			name: "empty",
			src:  `A = attr.label(cfg = "")` + "\n",
			want: fmt.Sprintf(msgFmt, "label", ""),
		},
		{
			name: "list",
			src:  `A = attr.label_list(cfg = "data")` + "\n",
			want: fmt.Sprintf(msgFmt, "label_list", "data"),
		},
		{
			name: "label keys",
			src:  `A = attr.label_keyed_string_dict(cfg = "data")` + "\n",
			want: fmt.Sprintf(msgFmt, "label_keyed_string_dict", "data"),
		},
		{
			name: "label values",
			src:  `A = attr.string_keyed_label_dict(cfg = "data")` + "\n",
			want: fmt.Sprintf(msgFmt, "string_keyed_label_dict", "data"),
		},
		{
			name: "lists of labels",
			src:  `A = attr.label_list_dict(cfg = "data")` + "\n",
			want: fmt.Sprintf(msgFmt, "label_list_dict", "data"),
		},
		{
			name: "parentheses",
			src:  `A = (attr.label)(cfg = ("data"))` + "\n",
			want: fmt.Sprintf(msgFmt, "label", "data"),
		},
		{
			name: "executable",
			src:  `A = attr.label(executable = True, cfg = "data")` + "\n",
			want: fmt.Sprintf(msgFmt, "label", "data"),
		},
		{
			name: "with other arguments",
			src: dedent(`
				def f(**kwargs):
				    return attr.label(cfg = "data", **kwargs)
			`),
			want: fmt.Sprintf(msgFmt, "label", "data"),
		},
		{
			name: "target",
			src:  `A = attr.label(cfg = "target")` + "\n",
		},
		{
			name: "exec",
			src:  `A = attr.label(cfg = "exec")` + "\n",
		},
		{
			name: "old but accepted",
			src:  `A = attr.label(cfg = "host")` + "\n",
		},
		{
			name: "None",
			src:  `A = attr.label(cfg = None)` + "\n",
		},
		{
			name: "transition",
			src:  `A = attr.label(cfg = config.exec("group"))` + "\n",
		},
		{
			name: "unknown value",
			src: dedent(`
				def f(cfg):
				    return attr.label(cfg = cfg)
			`),
		},
		{
			name: "own attr",
			src: dedent(`
				attr = struct(label = dict)
				A = attr.label(cfg = "data")
			`),
		},
		{
			name: "parameter attr",
			src: dedent(`
				def f(attr):
				    return attr.label(cfg = "data")
			`),
		},
		{
			name: "function without cfg",
			src:  `A = attr.string(cfg = "data")` + "\n",
		},
		{
			name: "loaded attr",
			src: dedent(`
				load(":a.bzl", "attr")
				A = attr.label(cfg = "data")
			`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, dialect := range []string{"bazel", "buck2"} {
				opts := OptionsFor(predeclared.Provider{}, dialect, filekind.KindBzl)

				var got string
				for _, d := range contractDiags(t, opts, "defs.bzl", tc.src) {
					if d.Code == "attr-invalid-cfg" {
						got += d.Message
					}
				}

				want := tc.want
				if dialect != "bazel" {
					want = ""
				}
				if got != want {
					t.Errorf("%s: got %q, want %q", dialect, got, want)
				}
			}
		})
	}
}

// --- Rule 1 (B3): attr-executable-missing-cfg ---

func TestBazelContracts_B3_AttrExecutableMissingCfg(t *testing.T) {
	runContractCases(t, bazelBzlOptions(), "defs.bzl", []contractCase{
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
			src: dedent(`
				def _impl(ctx):
				    return []

				r = rule(
				    implementation = _impl,
				    attrs = {
				        "tool": attr.label(executable = True, allow_files = True),
				    },
				)
			`),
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
			src: dedent(`
				def make_attr(is_exec):
				    return attr.label(executable = is_exec)
			`),
			want: nil,
		},
		{
			name: "negative: kwargs may supply cfg",
			src: dedent(`
				def make_attr(**kwargs):
				    return attr.label(executable = True, **kwargs)
			`),
			want: nil,
		},
		{
			name: "negative: shadowed attr is not predeclared",
			src: dedent(`
				def f(attr):
				    return attr.label(executable = True)
			`),
			want: nil,
		},
	})
}

// --- Rule 2 (B11): duplicate-label-in-list ---

func TestBazelContracts_B11_DuplicateLabelInList(t *testing.T) {
	runContractCases(t, bazelBuildOptions(), "BUILD.bazel", []contractCase{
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
			src: dedent(`
				cc_library(
				    name = "lib",
				    textual_hdrs = ["t.h", "t.h"],
				    data = [":d", "d"],
				    exports = ["//e:e", "//e:e"],
				    implementation_deps = [":i", ":i"],
				)
			`),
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
			src: dedent(`
				COMMON = ":c"
				cc_library(name = "lib", deps = [COMMON, ":a", ":a"])
			`),
			want: nil,
		},
		{
			name: "negative: non-top-level call or assignment list skipped",
			src:  `DEPS = [":a", ":a"]` + "\n",
			want: nil,
		},
	})
}

// A macro can accept repeated labels, and a loaded name can be a macro.
func TestDuplicateLabelsOfLoadedName(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string // severity, or empty for no finding
		note string
	}{
		{
			name: "loaded symbol downgraded to warning",
			src: dedent(`
				load(":defs.bzl", "mac")
				mac(name = "m", srcs = ["a.txt", ":a.txt"])
			`),
			want: "warning",
			note: "if mac is a rule",
		},
		{
			name: "aliased loaded symbol downgraded to warning",
			src: dedent(`
				load(":defs.bzl", m = "mac")
				m(name = "m", srcs = ["a.txt", ":a.txt"])
			`),
			want: "warning",
			note: "if m is a rule",
		},
		{
			name: "dotted attribute on loaded symbol downgraded to warning",
			src: dedent(`
				load(":defs.bzl", "lib")
				lib.a.mac(name = "m", srcs = ["a.txt", ":a.txt"])
			`),
			want: "warning",
			note: "if lib.a.mac is a rule",
		},
		{
			name: "native rule stays error despite other load",
			src: dedent(`
				load(":defs.bzl", "mac")
				filegroup(name = "m", srcs = ["a.txt", ":a.txt"])
			`),
			want: "error",
			note: "",
		},
		{
			name: "exports_files ignored",
			src:  `exports_files(srcs = ["b.txt", "b.txt"])` + "\n",
			want: "",
			note: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []Diagnostic
			for _, d := range contractDiags(t, bazelBuildOptions(), "BUILD.bazel", tc.src) {
				if d.Code == "duplicate-label-in-list" {
					got = append(got, d)
				}
			}

			if tc.want == "" {
				if len(got) != 0 {
					t.Errorf("got %v, want nothing", got)
				}
				return
			}
			if len(got) != 1 || got[0].Severity.String() != tc.want || !strings.HasSuffix(got[0].Message, tc.note) {
				t.Errorf("got %v, want one %s ending with %q", got, tc.want, tc.note)
			}
		})
	}
}

// --- Rule 3 (B1, B2, B6, B14): rule-attr-contract ---

func TestBazelContracts_B2_RuleAttrAccessorMismatch(t *testing.T) {
	runContractCases(t, bazelBzlOptions(), "defs.bzl", []contractCase{
		{
			name: "positive: ctx.file on attr.label without allow_single_file",
			src: dedent(`
				def _impl(ctx):
				    return [ctx.file.src]

				r = rule(implementation = _impl, attrs = {"src": attr.label()})
			`),
			want: []string{"rule-attr-accessor-mismatch"},
		},
		{
			name: "positive: ctx.file on attr.label with allow_files only",
			src: dedent(`
				def _impl(ctx):
				    return [ctx.file.src]

				r = rule(implementation = _impl, attrs = {"src": attr.label(allow_files = True)})
			`),
			want: []string{"rule-attr-accessor-mismatch"},
		},
		{
			name: "positive: ctx.file on attr.label_list and scalar attrs",
			src: dedent(`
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
			`),
			want: []string{
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
			},
		},
		{
			name: "positive: ctx.executable on attr.label without executable=True or non-label",
			src: dedent(`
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
			`),
			want: []string{
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
				"rule-attr-accessor-mismatch",
			},
		},
		{
			name: "positive: ctx.files on non-label attrs",
			src: dedent(`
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
			`),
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
			src: dedent(`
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
			`),
			want: nil,
		},
		{
			name: "negative: attr.label with kwargs has unknown flags so no FP",
			src: dedent(`
				def _make(**kw):
				    def _impl(ctx):
				        return [ctx.file.src, ctx.executable.src]
				    return rule(implementation = _impl, attrs = {"src": attr.label(**kw)})
			`),
			want: nil,
		},
		{
			name: "negative: hasattr suppresses accessor mismatch",
			src: dedent(`
				def _impl(ctx):
				    if hasattr(ctx.file, "src"):
				        return [ctx.file.src]
				    return []

				r = rule(implementation = _impl, attrs = {"src": attr.label()})
			`),
			want: nil,
		},
	})
}

func TestBazelContracts_B1_RuleUnknownAttr(t *testing.T) {
	runContractCases(t, bazelBzlOptions(), "defs.bzl", []contractCase{
		{
			name: "positive: unknown attr on ctx.attr, ctx.file, ctx.files, ctx.executable",
			src: dedent(`
				def _impl(ctx):
				    return [ctx.attr.nope, ctx.file.nope, ctx.files.nope, ctx.executable.nope]

				r = rule(implementation = _impl, attrs = {"ok": attr.string()})
			`),
			want: []string{
				"rule-unknown-attr",
				"rule-unknown-attr",
				"rule-unknown-attr",
				"rule-unknown-attr",
			},
		},
		{
			name: "positive: unknown attr with merged dict literals via | and dict()",
			src: dedent(`
				BASE = {"a": attr.string()}

				def _impl(ctx):
				    return [ctx.attr.a, ctx.attr.b, ctx.attr.c, ctx.attr.missing]

				r = rule(
				    implementation = _impl,
				    attrs = dict(BASE | {"b": attr.int()}, c = attr.bool()),
				)
			`),
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "positive: unknown attr on repository_rule",
			src: dedent(`
				def _impl(rctx):
				    _ = rctx.attr.name
				    _ = rctx.attr.repo_mapping
				    _ = rctx.attr.known
				    _ = rctx.attr.missing

				repo = repository_rule(implementation = _impl, attrs = {"known": attr.string()})
			`),
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "positive: unknown output when outputs is a closed dict literal",
			src: dedent(`
				def _impl(ctx):
				    return [ctx.outputs.out, ctx.outputs.missing]

				r = rule(implementation = _impl, outputs = {"out": "%{name}.out"})
			`),
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "negative: all Bazel implicit attrs allowed on rule",
			src: dedent(`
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
			`),
			want: nil,
		},
		{
			name: "negative: test implicits and ctx.outputs.executable allowed when test=True",
			src: dedent(`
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
			`),
			want: nil,
		},
		{
			name: "negative: build_setting_default allowed when build_setting is set",
			src: dedent(`
				def _impl(ctx):
				    return [ctx.attr.build_setting_default]

				r = rule(implementation = _impl, build_setting = config.string())
			`),
			want: nil,
		},
		{
			name: "negative: ctx.outputs NOT flagged when outputs kwarg is omitted or callback",
			src: dedent(`
				def _outputs(name):
				    return {"dyn": name + ".out"}

				def _impl(ctx):
				    return [ctx.outputs.dyn, ctx.outputs.anything]

				r1 = rule(implementation = _impl, outputs = _outputs)

				def _impl2(ctx):
				    return [ctx.outputs.executable]

				r2 = rule(implementation = _impl2, executable = True)
			`),
			want: nil,
		},
		{
			name: "negative: public exported impl skipped",
			src: dedent(`
				def my_impl(ctx):
				    return [ctx.attr.other]

				r = rule(implementation = my_impl, attrs = {})
			`),
			want: nil,
		},
		{
			name: "negative: rule with parent, initializer, or kwargs skipped",
			src: dedent(`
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
			`),
			want: nil,
		},
		{
			name: "negative: multiple local rules sharing _impl union their schemas",
			src: dedent(`
				def _impl(ctx):
				    return [ctx.attr.a, ctx.attr.b]

				r1 = rule(implementation = _impl, attrs = {"a": attr.string()})
				r2 = rule(implementation = _impl, attrs = {"b": attr.int()})
			`),
			want: nil,
		},
		{
			name: "negative: multiple rules sharing _impl skipped if any is non-literal",
			src: dedent(`
				def _impl(ctx):
				    return [ctx.attr.dynamic]

				def make_extra(extra_attrs):
				    return rule(implementation = _impl, attrs = extra_attrs)

				r1 = rule(implementation = _impl, attrs = {"a": attr.string()})
			`),
			want: nil,
		},
		{
			name: "negative: hasattr suppresses unknown attr",
			src: dedent(`
				def _impl(ctx):
				    if hasattr(ctx.attr, "maybe"):
				        return [ctx.attr.maybe]
				    return []

				r = rule(implementation = _impl, attrs = {})
			`),
			want: nil,
		},
		{
			name: "negative: mutated module attrs dict is not treated as closed",
			src: dedent(`
				ATTRS = {"a": attr.string()}
				ATTRS["b"] = attr.int()

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "negative: attrs dict changed by a loaded helper",
			src: dedent(`
				load(":helpers.bzl", "helpers")

				ATTRS = {"a": attr.string()}
				helpers.add(ATTRS)

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "negative: attrs dict changed by a helper",
			src: dedent(`
				ATTRS = {"a": attr.string()}

				def _add(attrs):
				    attrs["b"] = attr.int()

				_add(ATTRS)

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "negative: attrs dict changed by a helper with a keyword",
			src: dedent(`
				ATTRS = {"a": attr.string()}

				def _add(attrs):
				    attrs["b"] = attr.int()

				_add(attrs = ATTRS)

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "negative: attrs dict changed through a second name",
			src: dedent(`
				ATTRS = {"a": attr.string()}
				OTHER = ATTRS
				OTHER["b"] = attr.int()

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "negative: attrs dict changed in a loop",
			src: dedent(`
				ATTRS = {"a": attr.string()}

				def _add():
				    for attrs in [ATTRS]:
				        attrs["b"] = attr.int()

				_add()

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "negative: attrs dict changed as a default value",
			src: dedent(`
				ATTRS = {"a": attr.string()}

				def _add(attrs = ATTRS):
				    attrs["b"] = attr.int()

				_add()

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "negative: attrs dict changed after a return",
			src: dedent(`
				ATTRS = {"a": attr.string()}

				def _get():
				    return ATTRS

				_get()["b"] = attr.int()

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "negative: attrs dict changed as a starred argument",
			src: dedent(`
				ATTRS = {"a": attr.string()}

				def _add(attrs):
				    attrs["b"] = attr.int()

				_add(*[ATTRS])

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "negative: attrs dict changed by a loaded function named update",
			src: dedent(`
				load(":helpers.bzl", "helpers")

				ATTRS = {"a": attr.string()}
				helpers.update(ATTRS)

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: nil,
		},
		{
			name: "positive: loops and strings only read the attrs dict",
			src: dedent(`
				ATTRS = {"a": attr.string()}
				NAMES = [n for n in ATTRS]
				TEXT = ", ".join(ATTRS) + "{}".format(ATTRS)

				def _names():
				    for name in ATTRS:
				        print(name)

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "positive: a named attribute in a named dict keeps its type",
			src: dedent(`
				SRC = attr.label()
				OTHER = SRC
				ATTRS = {"src": SRC, "other": OTHER}

				def _impl(ctx):
				    return [ctx.file.src, ctx.file.other]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: []string{"rule-attr-accessor-mismatch", "rule-attr-accessor-mismatch"},
		},
		{
			name: "positive: calls that only read or copy the attrs dict",
			src: dedent(`
				ATTRS = {"a": attr.string()}
				COPY = dict(ATTRS)
				MORE = {}
				MORE.update(ATTRS)
				print(ATTRS)
				r2 = rule(implementation = lambda ctx: [], attrs = ATTRS)

				def _impl(ctx):
				    return [ctx.attr.b]

				r = rule(implementation = _impl, attrs = ATTRS)
			`),
			want: []string{"rule-unknown-attr"},
		},
		{
			name: "negative: _impl also passed to aspect escapes and is skipped",
			src: dedent(`
				def _impl(ctx):
				    return [ctx.attr.aspect_only]

				r = rule(implementation = _impl, attrs = {})
				a = aspect(implementation = _impl, attrs = {"aspect_only": attr.string()})
			`),
			// B8 still flags aspect(implementation = _impl) because _impl takes 1 arg instead of 2,
			// while B1 skips _impl because it escaped outside rule().
			want: []string{"callback-signature-mismatch"},
		},
		{
			name: "negative: shadowed rule is not predeclared",
			src: dedent(`
				def rule(implementation, attrs = None):
				    return (implementation, attrs)

				def _impl(ctx):
				    return [ctx.attr.anything]

				r = rule(implementation = _impl, attrs = {})
			`),
			want: nil,
		},
	})
}

func TestBazelContracts_B6_RunExecutableIsTarget(t *testing.T) {
	runContractCases(t, bazelBzlOptions(), "defs.bzl", []contractCase{
		{
			name: "positive: executable = ctx.attr.<label_attr>",
			src: dedent(`
				def _impl(ctx):
				    out = ctx.actions.declare_file("out")
				    ctx.actions.run(executable = ctx.attr.tool, outputs = [out])
				    return [DefaultInfo(files = depset([out]))]

				r = rule(
				    implementation = _impl,
				    attrs = {"tool": attr.label(executable = True, cfg = "exec")},
				)
			`),
			want: []string{"run-executable-is-target"},
		},
		{
			name: "negative: executable = ctx.attr.<string_attr> is valid in Bazel",
			src: dedent(`
				def _impl(ctx):
				    out = ctx.actions.declare_file("out")
				    ctx.actions.run(executable = ctx.attr.tool_path, outputs = [out])
				    return [DefaultInfo(files = depset([out]))]

				r = rule(
				    implementation = _impl,
				    attrs = {"tool_path": attr.string()},
				)
			`),
			want: nil,
		},
		{
			name: "negative: executable = ctx.executable.<label_attr> is valid",
			src: dedent(`
				def _impl(ctx):
				    out = ctx.actions.declare_file("out")
				    ctx.actions.run(executable = ctx.executable.tool, outputs = [out])
				    return [DefaultInfo(files = depset([out]))]

				r = rule(
				    implementation = _impl,
				    attrs = {"tool": attr.label(executable = True, cfg = "exec")},
				)
			`),
			want: nil,
		},
		{
			name: "negative: shared _impl where one rule uses attr.string and one uses attr.label",
			src: dedent(`
				def _impl(ctx):
				    out = ctx.actions.declare_file("out")
				    ctx.actions.run(executable = ctx.attr.tool, outputs = [out])
				    return [DefaultInfo(files = depset([out]))]

				r1 = rule(implementation = _impl, attrs = {"tool": attr.label(executable = True, cfg = "exec")})
				r2 = rule(implementation = _impl, attrs = {"tool": attr.string()})
			`),
			want: nil,
		},
	})
}

func TestBazelContracts_B14_CtxRepoCtxConfusion(t *testing.T) {
	runContractCases(t, bazelBzlOptions(), "defs.bzl", []contractCase{
		{
			name: "positive: repository_rule using ctx.actions and ctx.outputs",
			src: dedent(`
				def _repo_impl(ctx):
				    ctx.actions.write(ctx.outputs.out, "hi")

				repo = repository_rule(implementation = _repo_impl)
			`),
			want: []string{"ctx-repo-ctx-confusion", "ctx-repo-ctx-confusion"},
		},
		{
			name: "positive: build rule using repository_ctx methods",
			src: dedent(`
				def _rule_impl(ctx):
				    ctx.download(url = "https://example.com", output = "a")
				    ctx.download_and_extract(url = "https://example.com")
				    ctx.execute(["echo", "hi"])
				    _ = ctx.which("sh")
				    return []

				r = rule(implementation = _rule_impl)
			`),
			want: []string{
				"ctx-repo-ctx-confusion",
				"ctx-repo-ctx-confusion",
				"ctx-repo-ctx-confusion",
				"ctx-repo-ctx-confusion",
			},
		},
		{
			name: "negative: valid repository_ctx and valid rule ctx",
			src: dedent(`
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
			`),
			want: nil,
		},
		{
			name: "negative: hasattr(ctx, ...) suppresses confusion",
			src: dedent(`
				def _repo_impl(ctx):
				    if hasattr(ctx, "actions"):
				        ctx.actions.write("a", "b")

				repo = repository_rule(implementation = _repo_impl)
			`),
			want: nil,
		},
	})
}

// --- Rule 4 (B7): provider-unknown-field ---

func TestBazelContracts_B7_ProviderUnknownField(t *testing.T) {
	runContractCases(t, bazelBzlOptions(), "defs.bzl", []contractCase{
		{
			name: "positive: unknown kwarg on list-fields provider",
			src: dedent(`
				MyInfo = provider(fields = ["a", "b"])

				def make():
				    return MyInfo(a = 1, c = 2)
			`),
			want: []string{"provider-unknown-field"},
		},
		{
			name: "positive: unknown kwarg on dict-fields provider",
			src: dedent(`
				MyInfo = provider(fields = {"a": "doc a", "b": "doc b"})

				def make():
				    return MyInfo(typo = 1)
			`),
			want: []string{"provider-unknown-field"},
		},
		{
			name: "positive: unknown field on v = MyInfo(...) and v = target[MyInfo]",
			src: dedent(`
				MyInfo = provider(fields = ["a", "b"])

				def use(target):
				    v1 = MyInfo(a = 1)
				    v2 = target[MyInfo]
				    return (v1.a, v1.missing1, v2.b, v2.missing2)
			`),
			want: []string{"provider-unknown-field", "provider-unknown-field"},
		},
		{
			name: "positive: _, _raw = provider(fields=..., init=...) checks _raw only",
			src: dedent(`
				def _init(x):
				    return {"a": x}

				MyInfo, _raw = provider(fields = ["a"], init = _init)

				def use():
				    _ = MyInfo(custom_arg = 1)
				    v = _raw(bad_kw = 2)
				    return v.bad_field
			`),
			want: []string{"provider-unknown-field", "provider-unknown-field"},
		},
		{
			name: "negative: open provider without fields accepts anything",
			src: dedent(`
				OpenInfo = provider(doc = "open")

				def use(target):
				    v = OpenInfo(anything = 1)
				    v2 = target[OpenInfo]
				    return (v.whatever, v2.elsewhere)
			`),
			want: nil,
		},
		{
			name: "positive: a tuple with a second name cannot change",
			src: dedent(`
				FIELDS = ("a",)
				SAME = FIELDS
				MyInfo = provider(fields = SAME)

				def make():
				    return MyInfo(b = 1)
			`),
			want: []string{"provider-unknown-field"},
		},
		{
			name: "negative: fields list that grows through a second name",
			src: dedent(`
				FIELDS = ["a"]
				MORE = FIELDS
				MORE.append("b")
				MyInfo = provider(fields = FIELDS)

				def make():
				    return MyInfo(b = 1)
			`),
			want: nil,
		},
		{
			name: "negative: constructor with **kwargs skipped",
			src: dedent(`
				MyInfo = provider(fields = ["a"])

				def make(**kw):
				    return MyInfo(unknown = 1, **kw)
			`),
			want: nil,
		},
		{
			name: "negative: reassigned variable skipped",
			src: dedent(`
				MyInfo = provider(fields = ["a"])

				def use(flag, other):
				    v = MyInfo(a = 1)
				    if flag:
				        v = other
				    return v.extra
			`),
			want: nil,
		},
		{
			name: "negative: hasattr(v, field) suppresses unknown field",
			src: dedent(`
				MyInfo = provider(fields = ["a"])

				def use(target):
				    v = target[MyInfo]
				    if hasattr(v, "legacy"):
				        return v.legacy
				    return v.a
			`),
			want: nil,
		},
		{
			name: "negative: dict lookup using provider as key is not target[MyInfo]",
			src: dedent(`
				MyInfo = provider(fields = ["a"])

				def use():
				    table = {MyInfo: struct(extra = 1)}
				    v = table[MyInfo]
				    return v.extra
			`),
			want: nil,
		},
		{
			name: "negative: the result of a call can be a dict",
			src: dedent(`
				MyInfo = provider(fields = ["a"])

				def _by_provider(targets):
				    return {MyInfo: [t for t in targets if MyInfo in t]}

				def use(targets):
				    direct = _by_provider(targets)[MyInfo]
				    direct.append(1)
				    groups = _by_provider(targets)
				    stored = groups[MyInfo]
				    stored.append(1)
			`),
			want: nil,
		},
		{
			name: "negative: other dicts",
			src: dedent(`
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
			`),
			want: nil,
		},
		{
			name: "positive: targets from attributes, loops and other variables",
			src: dedent(`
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
			`),
			want: []string{
				"provider-unknown-field",
				"provider-unknown-field",
				"provider-unknown-field",
				"provider-unknown-field",
			},
		},
	})
}

// --- Rule 5 (B8): callback-signature-mismatch ---

func TestBazelContracts_B8_CallbackSignatureMismatch(t *testing.T) {
	runContractCases(t, bazelBzlOptions(), "defs.bzl", []contractCase{
		{
			name: "positive: rule impl taking 0 args or 2 required args",
			src: dedent(`
				def _zero():
				    return []

				def _two(target, ctx):
				    return []

				r1 = rule(implementation = _zero)
				r2 = rule(implementation = _two)
			`),
			want: []string{"callback-signature-mismatch", "callback-signature-mismatch"},
		},
		{
			name: "positive: repository_rule and module_extension impl taking 2 args",
			src: dedent(`
				def _repo(a, b):
				    pass

				def _ext():
				    pass

				repo = repository_rule(implementation = _repo)
				ext = module_extension(implementation = _ext)
			`),
			want: []string{"callback-signature-mismatch", "callback-signature-mismatch"},
		},
		{
			name: "positive: aspect impl taking 1 arg or 3 args",
			src: dedent(`
				def _one(ctx):
				    return []

				def _three(target, ctx, extra):
				    return []

				a1 = aspect(implementation = _one)
				a2 = aspect(implementation = _three)
			`),
			want: []string{"callback-signature-mismatch", "callback-signature-mismatch"},
		},
		{
			name: "positive: positional implementation argument",
			src: dedent(`
				def _bad():
				    return []

				r = rule(_bad)
			`),
			want: []string{"callback-signature-mismatch"},
		},
		{
			name: "positive: required keyword-only parameter",
			src: dedent(`
				def _kwonly(ctx, *, flag):
				    return [ctx, flag]

				r = rule(implementation = _kwonly)
			`),
			want: []string{"callback-signature-mismatch"},
		},
		{
			name: "negative: valid signatures including defaults, *args, **kwargs, optional kw-only",
			src: dedent(`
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
			`),
			want: nil,
		},
		{
			name: "negative: shadowed rule/aspect is not predeclared",
			src: dedent(`
				def aspect(implementation):
				    return implementation

				def _one(ctx):
				    return [ctx]

				a = aspect(implementation = _one)
			`),
			want: nil,
		},
	})
}

func TestBazelContracts_MessagesAreActionable(t *testing.T) {
	src := dedent(`
		def _impl(ctx):
		    out = ctx.actions.declare_file("out")
		    ctx.actions.run(executable = ctx.attr.tool, outputs = [out])
		    return [ctx.file.tool, ctx.attr.unknown_one]

		r = rule(
		    implementation = _impl,
		    attrs = {"tool": attr.label(executable = True)},
		)
	`)

	diags := contractDiags(t, bazelBzlOptions(), "defs.bzl", src)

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

	if diff := cmp.Diff(wantCodes, gotCodes); diff != "" {
		t.Errorf("codes mismatch (-want +got):\n%s\ndiags: %+v", diff, diags)
	}
}

func TestBazelContracts_IteratorAliases(t *testing.T) {
	loopCases := []struct {
		name string
		loop string
	}{
		{
			name: "items",
			loop: `for _, d in {"a": A}.items():`,
		},
		{
			name: "values",
			loop: `for d in {"a": A}.values():`,
		},
		{
			name: "enumerate",
			loop: `for _, d in enumerate([A]):`,
		},
		{
			name: "stored iterator",
			loop: "pairs = enumerate([A])\n    for _, d in pairs:",
		},
		{
			name: "nested",
			loop: `for _, d in enumerate(reversed([A])):`,
		},
		{
			name: "reversed",
			loop: `for d in reversed([A]):`,
		},
		{
			name: "zip",
			loop: `for d, _ in zip([A], [1]):`,
		},
		{
			name: "list",
			loop: `for d in list([A]):`,
		},
		{
			name: "tuple",
			loop: `for d in tuple([A]):`,
		},
		{
			name: "sorted",
			loop: `for d in sorted([A]):`,
		},
		{
			name: "lambda",
			loop: `for d in [(lambda: A)()]:`,
		},
		{
			name: "named lambda",
			loop: "get = lambda: A\n    for d in [get()]:",
		},
		{
			name: "min",
			loop: `for d in [min([A])]:`,
		},
		{
			name: "max",
			loop: `for d in [max([A])]:`,
		},
	}

	for _, tc := range loopCases {
		t.Run(tc.name, func(t *testing.T) {
			src := fmt.Sprintf(dedent(`
				A = {"x": attr.string()}
				def _add():
				    %s
				        d["extra"] = attr.string()
				_add()
				def _impl(ctx):
				    print(ctx.attr.extra)
				    return []
				r = rule(implementation = _impl, attrs = A)
			`), tc.loop)

			if got := contractCodes(t, bazelBzlOptions(), "defs.bzl", src); slices.Contains(got, "rule-unknown-attr") {
				t.Errorf("unexpected unknown attribute: %v", got)
			}
		})
	}

	t.Run("provider fields mutated via enumerate", func(t *testing.T) {
		src := dedent(`
			FIELDS = {"x": "x"}
			def _add():
			    for _, d in enumerate([FIELDS]):
			        d["extra"] = "extra"
			_add()
			P = provider(fields = FIELDS)
			p = P(extra = 1)
		`)

		if got := contractCodes(t, bazelBzlOptions(), "defs.bzl", src); slices.Contains(got, "provider-unknown-field") {
			t.Errorf("unexpected provider field: %v", got)
		}
	})

	// A function's defaults run at definition time even if the body never runs.
	t.Run("default argument mutates attrs dict", func(t *testing.T) {
		src := dedent(`
			A = {"x": attr.string()}
			def _unused(value = A.update({"extra": attr.string()})):
			    pass
			def _impl(ctx):
			    print(ctx.attr.extra)
			    return []
			r = rule(implementation = _impl, attrs = A)
		`)

		if got := contractCodes(t, bazelBzlOptions(), "defs.bzl", src); slices.Contains(got, "rule-unknown-attr") {
			t.Errorf("ignored mutation in a default argument: %v", got)
		}
	})

	typoCases := []struct {
		name string
		src  string
	}{
		{
			name: "uncalled mutating helper still reports typo",
			src: dedent(`
				A = {"x": attr.string()}
				def _add():
				    for _, d in {"a": A}.items():
				        d["extra"] = attr.string()
				def _impl(ctx):
				    return ctx.attr.typo
				r = rule(implementation = _impl, attrs = A)
			`),
		},
		{
			name: "min over dict keys still reports typo",
			src: dedent(`
				A = {"x": attr.string()}
				first_key = min(A)
				def _impl(ctx):
				    return ctx.attr.typo
				r = rule(implementation = _impl, attrs = A)
			`),
		},
		{
			name: "plain closed dict reports typo",
			src: dedent(`
				A = {"x": attr.string()}
				def _impl(ctx):
				    return ctx.attr.typo
				r = rule(implementation = _impl, attrs = A)
			`),
		},
		{
			name: "read-only len helper still reports typo",
			src: dedent(`
				A = {"x": attr.string()}
				def _read():
				    print(len([A]))
				def _impl(ctx):
				    return ctx.attr.typo
				r = rule(implementation = _impl, attrs = A)
			`),
		},
		{
			name: "shadowed enumerate parameter still reports typo",
			src: dedent(`
				A = {"x": attr.string()}
				def _read(enumerate):
				    for x in enumerate([1]):
				        print(x)
				def _impl(ctx):
				    return ctx.attr.typo
				r = rule(implementation = _impl, attrs = A)
			`),
		},
	}

	for _, tc := range typoCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := contractCodes(t, bazelBzlOptions(), "defs.bzl", tc.src); !slices.Contains(got, "rule-unknown-attr") {
				t.Errorf("missing real typo: %v", got)
			}
		})
	}
}
