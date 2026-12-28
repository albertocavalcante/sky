package formatter_test

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// The list cannot be sorted as it is without joining an element or the bracket to the comment.
// The layout gives each its own line first. In a BUCK file the list is never sorted.
func TestCSTListWithLineComment(t *testing.T) {
	for _, tc := range []struct{ name, src, build, buck string }{
		{
			"bracket after comment",
			"x(srcs = [\n    \"b\",  # why\n    \"a\"])\n",
			"x(srcs = [\n    \"a\",\n    \"b\",  # why\n])\n",
			"x(srcs = [\n    \"b\",  # why\n    \"a\",\n])\n",
		},
		{
			"element after comment",
			"x(srcs = [\"b\", \"a\"  # why\n])\n",
			"x(srcs = [\n    \"a\",  # why\n    \"b\",\n])\n",
			"x(srcs = [\n    \"b\",\n    \"a\",  # why\n])\n",
		},
	} {
		for kind, want := range map[filekind.Kind]string{filekind.KindBUILD: tc.build, filekind.KindBUCK: tc.buck} {
			t.Run(tc.name+"/"+string(kind), func(t *testing.T) {
				out, err := checkIdempotent(t, formatter.CST, []byte(tc.src), kind)
				if err != nil || string(out) != want {
					t.Fatalf("got\n%s(%v)\nwant\n%s", out, err, want)
				}
			})
		}
	}
}

// The verification must accept every rewrite that the engine makes on purpose.
func TestCSTVerificationAcceptsRewrites(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{
			"sorted list with comments",
			"cc_library(\n    name = \"a\",\n    deps = [\n        \"//z:z\",  # z\n        \":b\",  # b\n    ],\n)\n",
			"\":b\",  # b\n        \"//z\",  # z\n",
		},
		{"attributes", "cc_library(\n    srcs = [\"a.c\"],\n    name = \"a\",\n)\n", "    name = \"a\",\n    srcs = [\"a.c\"],\n)"},
		{"loads", "load(\":b.bzl\", \"z\", y = \"a\")\nload(\":a.bzl\", \"x\")\n", "load(\":a.bzl\", \"x\")\nload(\":b.bzl\", \"z\", y = \"a\")\n"},
		{"quotes", "x = ['it\\'s', r'\\d', b'it\\'s', 'a\\\"\\8']\n", "x = [\n    \"it's\",\n    r\"\\d\",\n    b\"it's\",\n    'a\\\"\\8',\n]\n"},
		{"trailing comma", "x = [\n    1,\n    2\n]\n", "    2,\n]\n"},
		{"use_repo", "use_repo(ext, \"b\", \"a\")\n", "use_repo(ext, \"a\", \"b\")\n"},
		{"trailing space in comment", "x = 1  # why  \n", "x = 1  # why\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := formatter.CST.Format([]byte(tc.src), "MODULE.bazel", filekind.KindMODULE)
			if err != nil || !strings.Contains(string(out), tc.want) {
				t.Fatalf("got %q (%v), want it to contain %q", out, err, tc.want)
			}
		})
	}
}

func TestCSTKeepsCommentAfterPlus(t *testing.T) {
	for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindWORKSPACE, filekind.KindMODULE} {
		for _, rhs := range []string{"[\n        \"b\",\n    ]", "SRCS", `select({":a": ["c"]})`} {
			src := "x(\n    srcs = [\n        \"a\",\n    ] +\n    # why\n    " + rhs + ",\n)\n"
			out, err := checkIdempotent(t, formatter.CST, []byte(src), kind)
			if err != nil || string(out) != src {
				t.Errorf("%s: got %q (%v), want %q", kind, out, err, src)
			}
		}
	}
}

func TestCSTWorkspaceLoads(t *testing.T) {
	const first = "load(\"@a//:b.bzl\", \"x\")\n"
	const second = "load(\"@a//:b.bzl\", \"y\")\n"
	for _, tc := range []struct{ name, src, want string }{
		{"adjacent", first + second, "load(\"@a//:b.bzl\", \"x\", \"y\")\n"},
		{"reverse", second + first, "load(\"@a//:b.bzl\", \"x\", \"y\")\n"},
		{"overlap", "load(\"@a//:b.bzl\", x = \"z\")\n" + first, "load(\"@a//:b.bzl\", x = \"z\")\n" + first},
		{"disabled", "# buildifier: disable=same-origin-load\n" + first + second, "# buildifier: disable=same-origin-load\n" + first + second},
		{"aliases", second + "load(\"@a//:b.bzl\", a = \"z\")\n" + first,
			"load(\"@a//:b.bzl\", \"x\", \"y\", a = \"z\")\n"},
		{"execution boundary", first + "\nf()\n\n" + second, first + "\nf()\n\n" + second},
		{"comment", first + "load(\"@a//:b.bzl\", \"y\")  # why\n", first + "load(\"@a//:b.bzl\", \"y\")  # why\n"},
		{"different modules", first + "load(\"@b//:b.bzl\", \"y\")\n", first + "load(\"@b//:b.bzl\", \"y\")\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkIdempotent(t, formatter.CST, []byte(tc.src), filekind.KindWORKSPACE)
			if err != nil || string(out) != tc.want {
				t.Fatalf("got %q (%v), want %q", out, err, tc.want)
			}
		})
	}
}

func TestCSTBuildLabelAndSelect(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"label", `cc_library(deps = ["//pkg/zeta:zeta"])`},
		{"label and shorthand", `cc_library(deps = ["//pkg/zeta:zeta", "//pkg/zeta"])`},
		{"select", `cc_library(srcs = select({":l": ["b.cc", "a.cc"]}))`},
		{"sum", `f(srcs = ["z", "b", "b"] + select({":l": ["b", "a", "b"]}))`},
		{"nested", `f(x = g(deps = ["b", "a", "a"]))`},
		{"external label", `f(deps = ["@repo//pkg/zeta:zeta"])`},
		{"different target", `f(deps = ["//pkg/zeta:other"])`},
		{"denylisted argument", `package_group(includes = ["//pkg/zeta:zeta"])`},
		{"load", `load("//pkg/zeta:zeta", "zeta")`},
		{"non-label", `f(cmd = "//pkg/zeta:zeta")`},
		{"select key", `f(deps = select({"//pkg/zeta:zeta": ["//pkg/a:a"]}))`},
		{"flags", `f(copts = select({":l": ["b", "a", "b"]}))`},
		{"leave alone", "# buildifier: leave-alone\nf(deps = [\"//pkg/zeta:zeta\"])"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src + "\n")
			want, err := formatter.Buildtools.Format(src, "BUILD", filekind.KindBUILD)
			if err != nil {
				t.Fatal(err)
			}
			out, err := checkIdempotent(t, formatter.CST, src, filekind.KindBUILD)
			if err != nil || string(out) != string(want) {
				t.Fatalf("got\n%s(%v)\nwant\n%s", out, err, want)
			}
		})
	}
}

func TestCSTPreservesLabelFragments(t *testing.T) {
	for _, src := range []string{
		`f(deps = ["//pkg/zeta:zeta" + suffix])`,
		`f(deps = ["//pkg/zeta:zeta" + ""])`,
		`f(deps = ["//pkg/zeta" + ":zeta"])`,
		`f(deps = [r"//pkg/zeta:zeta"])`,
		`f(deps = [other("//pkg/zeta:zeta")])`,
	} {
		input := []byte(src + "\n")
		out, err := checkIdempotent(t, formatter.CST, input, filekind.KindBUILD)
		if err != nil || string(out) != string(input) {
			t.Errorf("got %q (%v), want %q", out, err, input)
		}
	}
}

func TestCSTLabelByKind(t *testing.T) {
	const src = "f(deps = [\"//pkg/zeta:zeta\"])\n"
	for _, kind := range allKinds {
		want := src
		switch kind {
		case filekind.KindBUILD, filekind.KindWORKSPACE, filekind.KindMODULE:
			want = "f(deps = [\"//pkg/zeta\"])\n"
		}
		out, err := checkIdempotent(t, formatter.CST, []byte(src), kind)
		if err != nil || string(out) != want {
			t.Errorf("%s: got %q (%v), want %q", kind, out, err, want)
		}
	}
}
