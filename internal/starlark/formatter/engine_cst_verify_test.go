package formatter_test

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// The verification must accept every rewrite that the engine makes on purpose.
func TestCSTVerificationAcceptsRewrites(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{
			"sorted list with comments",
			"cc_library(\n    name = \"a\",\n    deps = [\n        \"//z:z\",  # z\n        \":b\",  # b\n    ],\n)\n",
			"\":b\",  # b\n        \"//z:z\",  # z\n",
		},
		{"attributes", "cc_library(\n    srcs = [\"a.c\"],\n    name = \"a\",\n)\n", "    name = \"a\",\n    srcs = [\"a.c\"],\n)"},
		{"loads", "load(\":b.bzl\", \"z\", y = \"a\")\nload(\":a.bzl\", \"x\")\n", "load(\":a.bzl\", \"x\")\nload(\":b.bzl\", y = \"a\", \"z\")\n"},
		{"quotes", "x = ['it\\'s', r'\\d', b'it\\'s', 'a\\\"\\8']\n", "x = [\"it's\", r\"\\d\", b\"it's\", \"a\\\"\\8\"]\n"},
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
