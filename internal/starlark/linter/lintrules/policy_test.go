package lintrules

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// lintPolicies returns "line rule" for each finding of the policies on src.
func lintPolicies(t *testing.T, path, src string, disable []string, policies ...linter.Policy) []string {
	t.Helper()
	registry := linter.NewRegistry()
	if err := registry.Register(Policies(policies, predeclared.Provider{})...); err != nil {
		t.Fatal(err)
	}
	if err := registry.Disable(disable...); err != nil {
		t.Fatal(err)
	}
	findings, err := linter.NewDriver(registry).RunContent(path, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, f := range findings {
		got = append(got, fmt.Sprintf("%d %s", f.Line, f.Rule))
	}
	slices.Sort(got)
	return got
}

func TestBannedCall(t *testing.T) {
	ban := linter.Policy{ID: "acme/no-genrule", Call: "genrule", Message: "Use acme_genrule."}
	native := linter.Policy{ID: "acme/no-native", Call: "native.*", Message: "No native rules."}
	shell := linter.Policy{ID: "acme/no-shell", Call: "ctx.actions.run_shell", Message: "m"}
	maven := linter.Policy{ID: "acme/no-maven", Call: "maven.install", Message: "m"}
	for _, tc := range []struct {
		name, path, src string
		want            []string
	}{
		{"builtin", "BUILD", "genrule(name = \"a\")\n", []string{"1 acme/no-genrule"}},
		{"loaded", "BUILD", "load(\"//tools:defs.bzl\", \"genrule\")\ngenrule(name = \"a\")\n", []string{"2 acme/no-genrule"}},
		{"loaded in a .bzl file", "a.bzl", "load(\"//tools:defs.bzl\", \"genrule\")\n\ndef f():\n    genrule(name = \"a\")\n", []string{"4 acme/no-genrule"}},
		{"loaded under the name", "BUILD", "load(\"//tools:defs.bzl\", genrule = \"acme_genrule\")\ngenrule(name = \"a\")\n", []string{"2 acme/no-genrule"}},
		// The pattern matches the written name.
		{"loaded under another name", "BUILD", "load(\"//tools:defs.bzl\", other = \"genrule\")\nother(name = \"a\")\n", []string{}},
		{"loaded struct that hides native", "a.bzl", "load(\"//:d.bzl\", \"native\")\nnative.genrule(name = \"a\")\n", []string{"2 acme/no-native"}},
		{"own global", "a.bzl", "genrule = rule(implementation = print)\ngenrule(name = \"a\")\n", []string{}},
		{"loaded, hidden by a parameter", "a.bzl", "load(\"//tools:defs.bzl\", \"genrule\")\n\ndef f(genrule):\n    genrule(name = \"a\")\n", []string{}},
		{"own def", "a.bzl", "def genrule(name):\n    pass\n\ndef f():\n    genrule(name = \"a\")\n", []string{}},
		{"parameter", "a.bzl", "def f(genrule):\n    genrule(name = \"a\")\n", []string{}},
		{"dotted", "a.bzl", "def f():\n    native.genrule(name = \"a\")\n", []string{"2 acme/no-native"}},
		{"local struct", "a.bzl", "def f(native):\n    native.genrule(name = \"a\")\n", []string{}},
		{"parenthesized", "BUILD", "(genrule)(name = \"a\")\n", []string{"1 acme/no-genrule"}},
		{"member of a parameter", "a.bzl", "def f(ctx):\n    ctx.actions.run_shell(command = \"x\")\n", []string{"2 acme/no-shell"}},
		{"member of a global", "MODULE.bazel", "maven = use_extension(\"@r//:e.bzl\", \"maven\")\nmaven.install()\n", []string{"2 acme/no-maven"}},
		{"member of a loaded struct, pattern without a dot", "a.bzl", "load(\"//:d.bzl\", \"defs\")\ndefs.genrule(name = \"a\")\n", []string{"2 acme/star"}},
		{"other name", "BUILD", "my_genrule(name = \"a\")\n", []string{}},
		{"suppressed", "BUILD", "genrule(name = \"a\")  # skylint: disable=acme/no-genrule\n", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lintPolicies(t, tc.path, tc.src, nil, ban, native, shell, maven, linter.Policy{ID: "acme/no-any", Call: "*.genrule2", Message: "m"}, linter.Policy{ID: "acme/star", Call: "defs*", Message: "m"}); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBannedCallAllowsLoaded(t *testing.T) {
	policies := []linter.Policy{
		{ID: "acme/no-genrule", Call: "genrule", AllowLoaded: true, Message: "m"},
		{ID: "acme/no-defs", Call: "defs.*", AllowLoaded: true, Message: "m"},
		{ID: "acme/no-envoy", Call: "envoy_*", AllowLoaded: true, Message: "m"},
	}
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"built-in", "genrule(name = \"a\")\n", []string{"1 acme/no-genrule"}},
		{"loaded", "load(\"//tools:defs.bzl\", \"genrule\")\ngenrule(name = \"a\")\n", []string{}},
		{"loaded, wildcard", "load(\"//tools:defs.bzl\", \"envoy_cc\")\nenvoy_cc(name = \"a\")\n", []string{}},
		{"loaded struct", "load(\"//tools:defs.bzl\", \"defs\")\ndefs.x(name = \"a\")\n", []string{}},
		{"unknown name", "envoy_cc(name = \"a\")\n", []string{"1 acme/no-envoy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lintPolicies(t, "BUILD", tc.src, nil, policies...); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBannedLoad(t *testing.T) {
	module := linter.Policy{ID: "acme/no-old", Load: "//old:defs.bzl", Message: "Use //new."}
	symbol := linter.Policy{ID: "acme/no-cc", Load: "@rules_cc//cc:defs.bzl", Symbols: []string{"cc_library"}, Message: "m"}
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"module", "load(\"//old:defs.bzl\", \"a\", \"b\")\n", []string{"1 acme/no-old"}},
		{"not at the top level", "if True:\n    load(\"//old:defs.bzl\", \"a\")\n", []string{"2 acme/no-old"}},
		{"other module", "load(\"//older:defs.bzl\", \"a\")\n", []string{}},
		{"symbol", "load(\"@rules_cc//cc:defs.bzl\", \"cc_library\")\n", []string{"1 acme/no-cc"}},
		{"renamed symbol", "load(\"@rules_cc//cc:defs.bzl\", lib = \"cc_library\")\n", []string{"1 acme/no-cc"}},
		{"other symbol", "load(\"@rules_cc//cc:defs.bzl\", \"cc_test\", cc_library = \"cc_binary\")\n", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lintPolicies(t, "BUILD", tc.src, nil, module, symbol); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRequiredArgument(t *testing.T) {
	size := linter.Policy{ID: "acme/test-size", Call: "*_test", Args: []string{"size"}}
	for _, tc := range []struct {
		name, path, src string
		want            []string
	}{
		{"missing", "BUILD", "go_test(name = \"a\")\n", []string{"1 acme/test-size"}},
		{"missing on a loaded rule", "BUILD", "load(\"//:d.bzl\", \"go_test\")\ngo_test(name = \"a\")\n", []string{"2 acme/test-size"}},
		{"set", "BUILD", "go_test(name = \"a\", size = \"small\")\n", []string{}},
		{"set to a variable", "BUILD", "S = \"small\"\ngo_test(name = \"a\", size = S)\n", []string{}},
		// Each of these may pass the argument, so there is nothing to report.
		{"keyword unpacking", "a.bzl", "def f(name, **kwargs):\n    native.cc_test(name = name, **kwargs)\n", []string{}},
		{"positional unpacking", "BUILD", "go_test(*ARGS)\n", []string{}},
		{"positional", "BUILD", "go_test(\"a\")\n", []string{}},
		{"own lambda", "a.bzl", "my_test = lambda name: name\nmy_test(name = \"a\")\n", []string{}},
		{"a lambda elsewhere hides nothing", "a.bzl", "load(\"//:d.bzl\", \"go_test\")\n\ndef f():\n    go_test = lambda name: name\n\ngo_test(name = \"y\")\n", []string{"6 acme/test-size"}},
		{"own def has its own signature", "a.bzl", "def my_test(name):\n    pass\n\nmy_test(name = \"a\")\n", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lintPolicies(t, tc.path, tc.src, nil, size); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPolicySelectionAndFinding(t *testing.T) {
	ban := linter.Policy{ID: "acme/no-genrule", Call: "genrule", Message: "Use acme_genrule.", Severity: linter.SeverityError, HasSeverity: true}
	for _, disable := range [][]string{{"acme/no-genrule"}, {"acme/*"}, {"policy"}, {"all"}, {"*"}} {
		if got := lintPolicies(t, "BUILD", "genrule(name = \"a\")\n", disable, ban); len(got) != 0 {
			t.Errorf("--disable=%s: got %q", strings.Join(disable, ","), got)
		}
	}
	if got := lintPolicies(t, "BUILD", "x = 1\n", []string{"policy"}); len(got) != 0 {
		t.Errorf("--disable=policy without policies: got %q", got)
	}
	registry := linter.NewRegistry()
	if err := registry.Register(Policies([]linter.Policy{ban}, predeclared.Provider{})...); err != nil {
		t.Fatal(err)
	}
	findings, err := linter.NewDriver(registry).RunContent("BUILD", []byte("x = 1\ngenrule(name = \"a\")\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 {
		t.Fatalf("findings: %v", findings)
	}
	f := findings[0]
	if f.Severity != linter.SeverityError || f.Message != "Use acme_genrule." || f.Line != 2 || f.Column != 1 || f.EndColumn != 8 {
		t.Errorf("got %+v", f)
	}
}
