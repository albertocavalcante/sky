package buildtools

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bazelbuild/buildtools/build"
	"github.com/bazelbuild/buildtools/warn"
)

// triggerSources reach code that the tests of buildtools do not: names in type
// annotations, escaped text and other spellings.
var triggerSources = []string{
	"def f(x: CcInfo) -> list[JavaInfo]:\n    y: ProtoInfo = x\n    return y\n",
	"a: int = 1\na = 2\n",
	"def f(I: int):\n    return I\n",
	"def f():\n    \"\"\"S\\153ylark.\"\"\"\n",
	"x = \"\\x40@repo//:a\"\n",
	"x = \"a/ext\\145rnal/b\"\n",
	"# \u017fKYLAR\u212a\nx = 1\n",
	"load(\"//a/int\\145rnal:b.bzl\", \"b\")\nb()\n",
	"load(\"//a:b.bzl\", \"macro\", \"old\")\nmacro(1)\nold(name = \"x\")\n",
	"load(\"//a:b.bzl\", m = \"macro\")\nn = m\n[n(i) for i in [1]]\n",
	"m = rule()\nm(1)\n",
	"def m(name):\n    native.cc_library(name = name)\n\nm(\"x\")\n",
	"def f():\n    x = 1 if a else fail()\n    fail()\n    return x\n",
	"native.git_repository(name = \"x\")\nnative.http_archive(name = \"x\")\n",
	"x = attr.string(cfg = \"data\")\ny = attr.string(cfg = \"host\")\n",
	"def f(ctx):\n    ctx.actions.args().add(\"-a\", b, map_fn = c)\n",
	"for l in \"abc\":\n    pass\n",
	"X = provider()\nY = [CcInfo, cc_common, DebugPackageInfo, CcSharedLibraryInfo, CcSharedLibraryHintInfo, ProtoLangToolchainInfo]\n",
	"cc_proto_library()\njava_proto_library()\njava_lite_proto_library()\ncc_shared_library()\nmemprof_profile()\npropeller_optimize()\n",
	"attrs = {\"licenses\": 1, \"package_metadata\": 2}\n",
}

// TestTriggersAllowEveryFinding runs each check on many sources, without its
// trigger. Where the check finds something, the trigger must hold.
func TestTriggersAllowEveryFinding(t *testing.T) {
	loaded := "macro = rule()\n\ndef old():\n    \"\"\"Old.\n\n    Deprecated:\n      Use new.\n    \"\"\"\n"
	readFile := func(name string) ([]byte, error) {
		if strings.HasSuffix(name, ".bzl") {
			return []byte(loaded), nil
		}
		return nil, os.ErrNotExist
	}
	checks := make(map[string]func(*build.File) []*warn.LinterFinding)
	for _, rule := range AllRules() {
		checks[rule.Name] = buildtoolsCheck(rule.Name, readFile)
	}
	fired := make(map[string]bool)
	for _, src := range append(upstreamSources(t), triggerSources...) {
		for _, typ := range []build.FileType{build.TypeBuild, build.TypeWorkspace, build.TypeBzl, build.TypeModule, build.TypeDefault} {
			parse := func() *build.File {
				f, err := parseAs(typ, "x", []byte(src))
				if err != nil {
					return nil
				}
				f.WorkspaceRoot, f.Pkg, f.Label = "/ws", "pkg", "x"
				return f
			}
			pristine, tree := parse(), parse()
			if pristine == nil {
				continue
			}
			state := newFileState(pristine, []byte(src))
			for name, check := range checks {
				if fired[name] && state.canReport(name) {
					continue
				}
				found := len(check(tree)) > 0
				if found {
					fired[name] = true
					tree = parse() // the check may have edited it
				}
				if found && !state.canReport(name) {
					t.Errorf("%s finds something without its trigger %q in a file of type %v:\n%s", name, triggers[name], typ, src)
				}
			}
		}
	}
	for name := range triggers {
		if checks[name] == nil {
			t.Errorf("trigger for %s, which is not a rule", name)
		} else if !fired[name] {
			t.Errorf("no source makes %s report something, so its trigger is not tested", name)
		}
	}
}

// upstreamSources returns the string literals in the tests of buildtools. They
// have a source for each finding of each check, also after an update.
func upstreamSources(t *testing.T) []string {
	t.Helper()
	file, _ := runtime.FuncForPC(reflect.ValueOf(warn.FileWarnings).Pointer()).FileLine(0)
	paths, err := filepath.Glob(filepath.Join(filepath.Dir(file), "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		if os.Getenv("TEST_SRCDIR") != "" {
			t.Skip("Bazel does not provide the tests of buildtools")
		}
		t.Fatalf("no tests of buildtools beside %s", file)
	}
	set := make(map[string]bool)
	for _, path := range paths {
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if src, err := strconv.Unquote(lit.Value); err == nil && strings.Contains(src, "\n") {
					set[src] = true
				}
			}
			return true
		})
	}
	if len(set) < 300 {
		t.Fatalf("only %d sources in the tests of buildtools", len(set))
	}
	sources := make([]string, 0, len(set))
	for src := range set {
		sources = append(sources, src)
	}
	slices.Sort(sources)
	return sources
}
