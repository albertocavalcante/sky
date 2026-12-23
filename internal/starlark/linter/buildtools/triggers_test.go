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

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/tables"
	"github.com/bazel-contrib/buildtools/v10/warn"
)

// triggerSources has sources in which a check reports something, by check. Each
// name in a trigger has one that needs it, so the list is written out here and
// not taken from the triggers. The files that a source can load are in loadable.
var triggerSources = map[string][]string{
	"allowed-symbol-load-locations": {`load(":a.bzl", "restricted_macro")`},
	"attr-applicable_licenses":      {`x = {"applicable_licenses": 1}`, `x = {"package_metadata": 1}`},
	"attr-cfg":                      {`x = attr.string(cfg = "data")`, `x = attr.string(cfg = "host")`},
	"attr-license":                  {`x = attr.license()`},
	"attr-licenses":                 {`x = {"licenses": 1}`, `x = {"licen\163es": 1}`},
	"attr-non-empty":                {`x = attr.string_list(non_empty = True)`},
	"attr-output-default":           {`x = attr.output(default = "a")`},
	"attr-single-file":              {`x = attr.label(single_file = True)`},
	"build-args-kwargs":             {`f(*a)`, `f(**a)`},
	"bzl-visibility": {
		`load("//a/internal:b.bzl", "b")`,
		`load("//a/private:b.bzl", "b")`,
		`load("//a/int\145rnal:b.bzl", "b")`,
	},
	"confusing-name": {"I = 1", "l = 1", "O = 1", "for l in x:\n    pass", "def l():\n    pass", "def f(l):\n    pass", "[1 for l in x]", "def f(I: int):\n    pass", "type A[l] = list[l]"},
	"constant-glob":  {`glob(["a"])`},
	"ctx-actions": {
		"ctx.new_file(a)",
		"ctx.experimental_new_directory(a)",
		"ctx.file_action(a)",
		"ctx.action(a)",
		"ctx.empty_action(a)",
		"ctx.template_action(a)",
	},
	"ctx-args": {
		"def f(ctx):\n    ctx.actions.args().add(a, before_each = b)",
		"def f(ctx):\n    ctx.actions.args().add(a, join_with = b)",
		"def f(ctx):\n    ctx.actions.args().add(a, map_fn = b)",
	},
	"deprecated-function":       {`load(":old.bzl", "old")`, `load(":old.bzl", o = "old")`, `load(":escaped.bzl", "old")`},
	"depset-items":              {"depset(items = a)"},
	"depset-iteration":          {"[1 for a in depset()]", "len(depset())"},
	"depset-union":              {"depset() | a"},
	"dict-concatenation":        {"x = {} + a", "x += {}"},
	"dict-method-named-arg":     {"{}.pop(a, default = 1)", "{}.get(a, default = 1)", "{}.setdefault(a, default = 1)"},
	"filetype":                  {"FileType()"},
	"function-docstring":        {"def f():\n" + strings.Repeat("    f()\n", 10)},
	"function-docstring-args":   {"def f(a):\n    \"\"\"F.\n\n    Args:\n      b: c\n    \"\"\"\n    f()"},
	"function-docstring-header": {"def f():\n    \"\"\"One\n    two.\n    \"\"\"\n    f()"},
	"function-docstring-return": {"def f():\n    \"\"\"F.\n\n    More.\n    \"\"\"\n" + strings.Repeat("    f()\n", 10) + "    return 1"},
	"git-repository":            {"git_repository()", "new_git_repository()", "native.git_repository()"},
	"http-archive":              {"http_archive()", "native.http_archive()"},
	"integer-division":          {"x = 1 / 2", "x = 1\nx /= 2"},
	"keyword-positional-params": {
		"all(elements = a)",
		"any(elements = a)",
		"tuple(x = a)",
		"list(x = a)",
		"len(x = a)",
		"str(x = a)",
		"repr(x = a)",
		"bool(x = a)",
		"int(x = a)",
		"dir(x = a)",
		"type(x = a)",
		"select(x = a)",
		"native.select(x = a)",
		`hasattr(a, name = "b")`,
		`getattr(a, name = "b")`,
		`getattr(a, "b", default = 1)`,
	},
	"list-append":      {"x += [1]"},
	"load":             {`load(":a.bzl", "a")`, `load(":a.bzl", a = "b")`},
	"make-location":    {`x = "$(location :a)"`, `x = "$(loc\141tion :a)"`},
	"name-conventions": {"xY: int", "type badName = int", "xY = 1", "xY, a = 1, 2"},
	"native-android": {
		"aar_import()",
		"android_binary()",
		"android_device()",
		"android_instrumentation_test()",
		"android_library()",
		"android_local_test()",
		"android_ndk_respository()", // as buildtools spells it
		"android_sdk_repository()",
	},
	"native-build":                       {"native.x()"},
	"native-cc-binary":                   {"cc_binary()", "native.cc_binary()"},
	"native-cc-common":                   {"cc_common.x()"},
	"native-cc-debug-package-info":       {"[DebugPackageInfo]"},
	"native-cc-fdo-prefetch-hints":       {"fdo_prefetch_hints()"},
	"native-cc-fdo-profile":              {"fdo_profile()"},
	"native-cc-import":                   {"cc_import()"},
	"native-cc-info":                     {"[CcInfo]"},
	"native-cc-library":                  {"cc_library()"},
	"native-cc-memprof-profile":          {"memprof_profile()"},
	"native-cc-objc-import":              {"objc_import()"},
	"native-cc-objc-library":             {"objc_library()"},
	"native-cc-propeller-optimize":       {"propeller_optimize()"},
	"native-cc-proto":                    {"cc_proto_library()"},
	"native-cc-shared-library":           {"cc_shared_library()"},
	"native-cc-shared-library-hint-info": {"[CcSharedLibraryHintInfo]"},
	"native-cc-shared-library-info":      {"[CcSharedLibraryInfo]"},
	"native-cc-test":                     {"cc_test()"},
	"native-cc-toolchain":                {"cc_toolchain()"},
	"native-cc-toolchain-suite":          {"cc_toolchain_suite()"},
	"native-java-binary":                 {"java_binary()"},
	"native-java-common":                 {"java_common.x()"},
	"native-java-import":                 {"java_import()"},
	"native-java-info":                   {"[JavaInfo]"},
	"native-java-library":                {"java_library()"},
	"native-java-lite-proto":             {"java_lite_proto_library()"},
	"native-java-package-config":         {"java_package_configuration()"},
	"native-java-plugin":                 {"java_plugin()"},
	"native-java-plugin-info":            {"[JavaPluginInfo]"},
	"native-java-proto":                  {"java_proto_library()"},
	"native-java-runtime":                {"java_runtime()"},
	"native-java-test":                   {"java_test()"},
	"native-java-toolchain":              {"java_toolchain()"},
	"native-package":                     {"native.package()"},
	"native-proto":                       {"proto_library()"},
	"native-proto-common":                {"proto_common.x()"},
	"native-proto-info":                  {"[ProtoInfo]"},
	"native-proto-lang-toolchain":        {"proto_lang_toolchain()"},
	"native-proto-lang-toolchain-info":   {"[ProtoLangToolchainInfo]"},
	"native-py":                          {"py_library()", "py_binary()", "py_test()", "py_runtime()"},
	"native-sh-binary":                   {"sh_binary()"},
	"native-sh-library":                  {"sh_library()"},
	"native-sh-test":                     {"sh_test()"},
	"output-group":                       {"ctx.attr.x.output_group"},
	"overly-nested-depset":               {"for a in b:\n    x = depset(transitive = [x])"},
	"package-name":                       {"f(PACKAGE_NAME)"},
	"package-on-top":                     {"f()\npackage()"},
	"print":                              {"print()"},
	"provider-params":                    {"provider()"},
	"redefined-variable":                 {"x = 1\nx = 2", "x: int = 1\nx: int = 2", "type A = int\ntype A = str", "A: int\ntype A = str"},
	"repository-name":                    {"f(REPOSITORY_NAME)"},
	"return-value":                       {"def f():\n    if a:\n        return 1"},
	"rule-impl-return":                   {"def f(ctx):\n    return struct()\n\nx = rule(f)"},
	"skylark-comment":                    {"# Skylark\nf()", "# \u017fKYLAR\u212a\nf()"},
	"skylark-docstring":                  {`"""Skylark."""`, "\"\"\"\u017fkylar\u212a.\"\"\"", `"""S\153ylark."""`},
	"string-iteration": {
		`[1 for a in "b"]`,
		"for a in \"b\":\n    pass",
		`all("a")`,
		`any("a")`,
		`reversed("a")`,
		`max("a")`,
		`min("a")`,
		`zip("a")`,
	},
	"uninitialized": {
		"def f():\n    if a:\n        b = 1\n    f(b)",
		"def f():\n    if a:\n        b: int = 1\n    f(b)",
		"def f():\n    for b in a:\n        pass\n    f(b)",
		"def f():\n    b: int\n    f(b)",
	},
	"unnamed-macro": {"def f():\n    native.cc_library()"},
	"unreachable": {
		"def f():\n    return\n    f()",
		"def f():\n    for a in b:\n        break\n        f()",
		"def f():\n    for a in b:\n        continue\n        f()",
		"def f():\n    fail()\n    f()",
	},
	"unsorted-dict-items": {"x = {\"b\": 1, \"a\": 2}"},
	"unused-variable":     {"def _f():\n    pass", "x = 1", "for x in y:\n    pass", "type A[T] = int"},
}

var loadable = map[string]string{
	"pkg/old.bzl":     "def old():\n    \"\"\"Old.\n\n    Deprecated:\n      Use new.\n    \"\"\"\n",
	"pkg/escaped.bzl": "def old():\n    \"\"\"Old.\n\n    D\\145precated:\n      Use new.\n    \"\"\"\n",
}

// skylint has no table of its own for this rule.
func init() {
	tables.AllowedSymbolLoadLocations["restricted_macro"] = map[string]bool{"//only:here.bzl": true}
}

// triggerCheck returns the check without its trigger.
func triggerCheck(rule string) func(*build.File) []*warn.LinterFinding {
	return buildtoolsCheck(rule, readingWith(func(name string) ([]byte, error) {
		if src, ok := loadable[name]; ok {
			return []byte(src), nil
		}
		return nil, os.ErrNotExist
	}))
}

// forEachType calls f with the state of src as each type of file that can have it.
func forEachType(src string, f func(typ build.FileType, state *fileState)) {
	for _, typ := range []build.FileType{build.TypeBuild, build.TypeWorkspace, build.TypeBzl, build.TypeModule, build.TypeDefault} {
		file, err := parseAs(typ, "x", []byte(src))
		if err == nil {
			file.WorkspaceRoot, file.Pkg, file.Label = "/ws", "pkg", "x"
			f(typ, newFileState(file, []byte(src)))
		}
	}
}

// finds reports whether the check finds something, on a tree of its own.
func finds(t *testing.T, state *fileState, check func(*build.File) []*warn.LinterFinding) bool {
	t.Helper()
	state.tree = nil
	tree, err := state.takeTree()
	if err != nil {
		t.Fatal(err)
	}
	return len(check(tree)) > 0
}

// TestTriggersAreExact runs each check on its sources without its trigger. The
// trigger must hold where the check finds something, and each name in it must be
// the only one of its list in some source. So a name that is missing from the
// table, or is there without a source, fails.
func TestTriggersAreExact(t *testing.T) {
	registered := make(map[string]bool)
	for _, rule := range AllRules() {
		registered[rule.Name] = true
	}
	for rule := range triggerSources {
		if _, ok := triggers[rule]; !ok {
			t.Errorf("sources for %s, which has no trigger", rule)
		}
	}
	for rule, needed := range triggers {
		if !registered[rule] {
			t.Errorf("trigger for %s, which is not a rule", rule)
			continue
		}
		check := triggerCheck(rule)
		proved := make(map[[2]int]bool) // list and name
		for _, src := range triggerSources[rule] {
			found := false
			forEachType(src, func(typ build.FileType, state *fileState) {
				if !finds(t, state, check) {
					return
				}
				found = true
				if !state.canReport(rule) {
					t.Errorf("%s is skipped in a file of type %v, but finds something in\n%s", rule, typ, src)
				}
				for i, names := range needed {
					for j := range names {
						less := slices.Clone(needed)
						less[i] = slices.Delete(slices.Clone(names), j, j+1)
						if !less.holds(state.features) {
							proved[[2]int{i, j}] = true
						}
					}
				}
			})
			if !found {
				t.Errorf("%s finds nothing in\n%s", rule, src)
			}
		}
		for i, names := range needed {
			for j, name := range names {
				if !proved[[2]int{i, j}] {
					t.Errorf("%s: no source needs %q, so nothing tests it", rule, name)
				}
			}
		}
	}
}

// TestFeaturesSeeTypes checks that the names in types are features too.
func TestFeaturesSeeTypes(t *testing.T) {
	forEachType("def f(a: CcInfo) -> list[JavaInfo]:\n    glob: ProtoInfo | None = a\n", func(typ build.FileType, state *fileState) {
		has := features(state.pristine, state.content)
		for _, name := range []string{"CcInfo", "JavaInfo", "glob", "ProtoInfo"} {
			if !has[name] {
				t.Errorf("no %s in a file of type %v", name, typ)
			}
		}
	})
}

// TestTriggersAllowUpstreamFindings runs all checks without their triggers on the
// sources in the tests of buildtools. An update adds sources for what it adds.
func TestTriggersAllowUpstreamFindings(t *testing.T) {
	checks := make(map[string]func(*build.File) []*warn.LinterFinding)
	for _, rule := range AllRules() {
		checks[rule.Name] = triggerCheck(rule.Name)
	}
	for _, src := range upstreamSources(t) {
		forEachType(src, func(typ build.FileType, state *fileState) {
			for name, check := range checks {
				if !state.canReport(name) && finds(t, state, check) {
					t.Errorf("%s is skipped in a file of type %v, but finds something in\n%s", name, typ, src)
				}
			}
		})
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
			t.Skip("Bazel does not provide the tests of buildtools; TestTriggersAreExact runs there")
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
