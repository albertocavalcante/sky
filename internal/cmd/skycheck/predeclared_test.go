package skycheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Fixtures for #171: valid Bazel files must not report their predeclared
// names (rules, module() and friends) as undefined.
const (
	nativeBUILD = `package(default_visibility = ["//visibility:public"])

licenses(["notice"])

exports_files(["LICENSE"])

cc_library(
    name = "lib",
    srcs = glob(["*.cc"]),
    deps = select({"//conditions:default": []}),
)

filegroup(name = "files", srcs = glob(["**"]))

config_setting(name = "opt", values = {"compilation_mode": "opt"})

genrule(name = "gen", outs = ["out.txt"], cmd = "echo %s > $@" % package_name())
`

	loadedBUILD = `load("@rules_go//go:def.bzl", "go_library")
load("//:macros.bzl", "my_macro")

go_library(name = "x", srcs = ["x.go"])

my_macro(name = "m")
`

	moduleBazel = `module(name = "demo", version = "1.0")

bazel_dep(name = "rules_go", version = "0.50.0")
bazel_dep(name = "gazelle", version = "0.40.0", dev_dependency = True)

go_sdk = use_extension("@rules_go//go:extensions.bzl", "go_sdk")
go_sdk.download(version = "1.23.0")
use_repo(go_sdk, "go_toolchains")

http_file = use_repo_rule("@bazel_tools//tools/build_defs/repo:http.bzl", "http_file")

http_file(name = "f", urls = ["https://example.com/f"])

register_toolchains("@go_toolchains//:all")

register_execution_platforms("//:platform")

single_version_override(module_name = "rules_go", version = "0.50.0")

git_override(module_name = "gazelle", remote = "https://example.com/g.git", commit = "abc")

local_path_override(module_name = "x", path = "../x")

archive_override(module_name = "y", urls = ["https://example.com/y.tgz"])

multiple_version_override(module_name = "z", versions = ["1.0", "2.0"])
`

	workspace = `workspace(name = "demo")

load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

http_archive(name = "a", urls = ["https://example.com/a.tgz"])

local_repository(name = "b", path = "../b")

new_local_repository(name = "c", path = "../c", build_file = "c.BUILD")

register_toolchains("//:tc")
`

	repoBazel = `repo(default_visibility = ["//visibility:public"])

ignore_directories(["**/node_modules"])
`

	macrosBzl = `MyInfo = provider(fields = ["x"])

def _impl(ctx):
    out = ctx.actions.declare_file(ctx.label.name)
    ctx.actions.write(out, json.encode({"x": 1}))
    return [
        DefaultInfo(files = depset([out])),
        MyInfo(x = struct(path = out.path)),
    ]

my_rule = rule(
    implementation = _impl,
    attrs = {"src": attr.label(allow_single_file = True)},
)

def my_macro(name, **kwargs):
    native.filegroup(name = name + "_files", srcs = native.glob(["*"]))
    my_rule(name = name, src = select({"//conditions:default": "x"}), **kwargs)
    if not Label("//foo").name:
        fail("unreachable")
`
)

type finding struct {
	file string
	line int
	code string

	severity string
}

func (f finding) String() string { return fmt.Sprintf("%s:%d:%s", f.file, f.line, f.code) }

// runJSON writes files into a temporary directory, runs skycheck with the
// given flags on the directory and returns the exit code and findings with
// paths relative to the directory.
func runJSON(t *testing.T, files map[string]string, flags ...string) (int, []finding) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	args := append(append([]string{"--json"}, flags...), dir)
	code := RunWithIO(context.Background(), args, nil, &stdout, &stderr)
	var out jsonOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decoding output: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
	var got []finding
	for _, d := range out.Diagnostics {
		rel, err := filepath.Rel(dir, d.File)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, finding{filepath.ToSlash(rel), d.Line, d.Code, d.Severity})
	}
	return code, got
}

func TestRun_PredeclaredNamesPerFileKind(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		content  string
		wantCode int
		want     []string
	}{
		{"BUILD with native rules", "BUILD", nativeBUILD, exitOK, nil},
		{"BUILD.bazel with loaded rules", "pkg/BUILD.bazel", loadedBUILD, exitOK, nil},
		{"third-party BUILD", "zlib.BUILD", nativeBUILD, exitOK, nil},
		{"MODULE.bazel", "MODULE.bazel", moduleBazel, exitOK, nil},
		{"included MODULE.bazel", "deps.MODULE.bazel", moduleBazel, exitOK, nil},
		{"WORKSPACE", "WORKSPACE", workspace, exitOK, nil},
		{"WORKSPACE.bzlmod", "WORKSPACE.bzlmod", workspace, exitOK, nil},
		{"REPO.bazel", "REPO.bazel", repoBazel, exitOK, nil},
		{".bzl", "macros.bzl", macrosBzl, exitOK, nil},
		{"scl globals", "defs.scl", "visibility(\"public\")\nx = struct(a = 1)\n", exitOK, nil},
		{"scl rejects bzl global", "defs.scl", "x = rule\n", exitError, []string{"defs.scl:1:undefined"}},
		{"scl rejects misspelling", "defs.scl", "visibilty(\"public\")\n", exitError, []string{"defs.scl:1:undefined"}},
		{"BUCK", "BUCK", "glob(['*.c'])\nx = select({'DEFAULT': read_config('a', 'b')})\n", exitOK, nil},
		{"standard prelude", "BUCK", "cxx_library(name = 'x')\nremote_file(name = 'r')\npython_binary(name = 'p')\napple_resource(name = 'a')\n", exitOK, nil},
		{"typo and custom rule", "BUCK", "cxx_libary(name = 'x')\nmy_custom_rule(name = 'y')\n", exitWarning, []string{"BUCK:1:unknown-name", "BUCK:2:unknown-name"}},

		// Plain Starlark gets no host builtins.
		{"plain Starlark undefined name", "lib.star", "def f(x):\n    return len(x) + missing\n", exitError, []string{"lib.star:2:undefined"}},
		{"plain Starlark with Bazel names", "lib.star", "x = glob(['*'])\ny = struct()\n", exitError, []string{"lib.star:1:undefined", "lib.star:2:undefined"}},

		// Environments do not leak between kinds. MODULE.bazel is closed,
		// so an unknown name is an error; BUILD is open, so a warning.
		{"glob in MODULE.bazel", "MODULE.bazel", "x = glob(['*'])\n", exitError, []string{"MODULE.bazel:1:undefined"}},
		{"module() in BUILD", "BUILD", "module(name = 'x')\n", exitWarning, []string{"BUILD:1:unknown-name"}},
		{"rule() in BUILD", "BUILD", "r = rule(implementation = None)\n", exitWarning, []string{"BUILD:1:unknown-name"}},
		// Only a called name may be a rule the host adds; a misspelt value
		// in a BUILD file is an error.
		{"misspelt value in BUILD", "BUILD", "alias(name = 'a', actual = SRCS_TYPO)\n", exitError, []string{"BUILD:1:undefined"}},
		{"misspelt value in WORKSPACE", "WORKSPACE", "bind(name = 'a', actual = TARGET)\n", exitError, []string{"WORKSPACE:1:undefined"}},
		{"misspelt value in BUCK", "BUCK", "x = glob(SRCS)\n", exitError, []string{"BUCK:1:undefined"}},
		// .bzl files use host providers as values, so any unknown name warns.
		{"unknown provider in .bzl", "defs.bzl", "x = [SomeNewInfo]\n", exitWarning, []string{"defs.bzl:1:unknown-name"}},
		{"bazel_dep in REPO.bazel", "REPO.bazel", "bazel_dep(name = 'x')\n", exitError, []string{"REPO.bazel:1:undefined"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, got := runJSON(t, map[string]string{tt.file: tt.content})
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (diagnostics %v)", code, tt.wantCode, got)
			}
			if gotS := findingStrings(got); !slices.Equal(gotS, tt.want) {
				t.Errorf("diagnostics = %v, want %v", gotS, tt.want)
			}
		})
	}
}

// A small but realistic Bazel workspace is clean, and a typo in any of its
// files is still reported.
func TestRun_RealisticBazelWorkspace(t *testing.T) {
	clean := map[string]string{
		"MODULE.bazel":        moduleBazel,
		"REPO.bazel":          repoBazel,
		"BUILD.bazel":         nativeBUILD,
		"macros.bzl":          macrosBzl,
		"pkg/BUILD.bazel":     loadedBUILD,
		"third_party/z.BUILD": nativeBUILD,
	}
	if code, got := runJSON(t, clean); code != exitOK || len(got) != 0 {
		t.Fatalf("clean workspace: exit code %d, diagnostics %v; want 0 and none", code, got)
	}

	typos := []struct {
		file, from, to string
		want           []string
	}{
		{"BUILD.bazel", "cc_library(", "cc_libary(", []string{"BUILD.bazel:7:unknown-name"}},
		{"BUILD.bazel", "srcs = glob(", "srcs = glb(", []string{"BUILD.bazel:9:unknown-name"}},
		// The misspelt call also leaves the loaded macro unused.
		{"pkg/BUILD.bazel", `my_macro(name = "m")`, `my_macr(name = "m")`, []string{"pkg/BUILD.bazel:2:unused", "pkg/BUILD.bazel:6:unknown-name"}},
		{"pkg/BUILD.bazel", `my_macro(name = "m")`, `my_macro(name = NAME)`, []string{"pkg/BUILD.bazel:6:undefined"}},
		{"MODULE.bazel", "bazel_dep(name = \"rules_go\"", "bazel_depp(name = \"rules_go\"", []string{"MODULE.bazel:3:undefined"}},
		{"REPO.bazel", "repo(", "rpo(", []string{"REPO.bazel:1:undefined"}},
		{"macros.bzl", "MyInfo(x = struct(", "MyInfo(x = strcut(", []string{"macros.bzl:8:unknown-name"}},
		{"macros.bzl", "native.glob(", "natve.glob(", []string{"macros.bzl:17:unknown-name"}},
	}
	for _, typo := range typos {
		t.Run(typo.to, func(t *testing.T) {
			files := make(map[string]string, len(clean))
			for name, content := range clean {
				files[name] = content
			}
			if !strings.Contains(files[typo.file], typo.from) {
				t.Fatalf("fixture %s does not contain %q", typo.file, typo.from)
			}
			files[typo.file] = strings.Replace(files[typo.file], typo.from, typo.to, 1)
			code, got := runJSON(t, files)
			if code == exitOK {
				t.Errorf("exit code = 0, want non-zero")
			}
			if gotS := findingStrings(got); !slices.Equal(gotS, typo.want) {
				t.Errorf("diagnostics = %v, want %v", gotS, typo.want)
			}
		})
	}
}

func TestRun_PredeclaredFlag(t *testing.T) {
	files := map[string]string{
		"BUILD":     "my_native_rule(name = 'x')\n",
		"tool.star": "x = docker_build('img', '.')\ny = k8s_yaml\n",
	}
	code, got := runJSON(t, files, "--predeclared=my_native_rule, docker_build", "--predeclared", "k8s_yaml")
	if code != exitOK || len(got) != 0 {
		t.Errorf("exit code %d, diagnostics %v; want 0 and none", code, got)
	}

	// Without the flag the names are reported.
	code, got = runJSON(t, files)
	want := []string{"BUILD:1:unknown-name", "tool.star:1:undefined", "tool.star:2:undefined"}
	if code != exitError || !slices.Equal(findingStrings(got), want) {
		t.Errorf("exit code %d, diagnostics %v; want 1 and %v", code, findingStrings(got), want)
	}
}

func TestRun_PredeclaredFlagRejectsInvalidNames(t *testing.T) {
	for _, value := range []string{"", "a,,b", "1abc", "a-b", "a b", "if", "a,lambda"} {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), []string{"--predeclared=" + value, "x.star"}, nil, &stdout, &stderr)
		if code != exitError || !strings.Contains(stderr.String(), "predeclared") {
			t.Errorf("--predeclared=%q: exit code %d, stderr %q; want 1 and an error naming the flag", value, code, stderr.String())
		}
	}
}

func findingStrings(fs []finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.String())
	}
	slices.Sort(out)
	return out
}

// SARIF reports an unknown name as a warning under its own rule.
func TestRun_UnknownNameSARIF(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "BUILD"), []byte("cc_libary(name = 'x')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=sarif", "BUILD"}, nil, &out, &stderr)
	if code != exitWarning {
		t.Fatalf("exit code = %d, want %d: %s", code, exitWarning, stderr.String())
	}
	for _, want := range []string{`"ruleId": "unknown-name"`, `"level": "warning"`, `"id": "unknown-name"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("SARIF report lacks %s:\n%s", want, out.String())
		}
	}
}

// The hint names the predeclared rule, not only names the file defines.
func TestRun_SuggestsPredeclaredRule(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "BUILD")
	src := "load(':defs.bzl', 'cc_binary')\ncc_libary(name = 'x')\ncc_binary(name = 'y')\n"
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)
	if code != exitWarning || !strings.Contains(stdout.String(), "undefined: cc_libary (did you mean cc_library?) [unknown-name]") {
		t.Errorf("exit code %d, output:\n%s", code, stdout.String())
	}
}

// Bazel parses BUILD and WORKSPACE files with loadBindsGlobally(true) and
// allowToplevelRebinding(true), so rebinding a top-level name, including a
// loaded one, is valid there and still an error in .bzl files (#379).
func TestRun_TopLevelRebinding(t *testing.T) {
	const doubleLoad = `load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")
http_archive(name = "a", urls = ["u"])
load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")
http_archive(name = "b", urls = ["u"])
`
	const reassign = "x = 1\nx = 2\nprint(x)\n"
	const loadThenAssign = "load(\"//:a.bzl\", \"f\")\nf = 1\nprint(f)\n"
	tests := []struct {
		name     string
		file     string
		content  string
		wantCode int
		want     []string
	}{
		{"WORKSPACE repeated load", "WORKSPACE", doubleLoad, exitOK, nil},
		{"WORKSPACE.bazel repeated load", "WORKSPACE.bazel", doubleLoad, exitOK, nil},
		{"WORKSPACE.bzlmod repeated load", "WORKSPACE.bzlmod", doubleLoad, exitOK, nil},
		{"BUILD reassignment", "BUILD", reassign, exitOK, nil},
		{"BUILD.bazel reassignment", "pkg/BUILD.bazel", reassign, exitOK, nil},
		{"third-party BUILD reassignment", "zlib.BUILD", reassign, exitOK, nil},
		{"BUILD repeated load", "BUILD", doubleLoad, exitOK, nil},
		{"BUILD assignment over a load", "BUILD", loadThenAssign, exitOK, nil},
		{"WORKSPACE reassignment", "WORKSPACE", reassign, exitOK, nil},
		{"BUILD loaded name is global", "BUILD", "load(\"//:a.bzl\", \"f\")\nf(name = \"x\")\nf(name = \"y\")\n", exitOK, nil},
		{"BUILD duplicate name in one load", "BUILD", "load(\"//:a.bzl\", \"f\", \"f\")\nf()\n", exitError, []string{"BUILD:1:resolve-error"}},
		{"WORKSPACE duplicate name in one load", "WORKSPACE", "load(\"@ext//:a.bzl\", \"f\", f = \"g\")\nf()\n", exitError, []string{"WORKSPACE:1:resolve-error"}},

		// Other kinds keep the defaults.
		{".bzl reassignment", "defs.bzl", reassign, exitError, []string{"defs.bzl:2:resolve-error"}},
		{".bzl repeated load", "defs.bzl", doubleLoad, exitError, []string{"defs.bzl:3:rejected-syntax", "defs.bzl:3:resolve-error"}},
		{".star reassignment", "lib.star", "x = 1\nx = 2\n", exitError, []string{"lib.star:2:resolve-error"}},
		{".scl reassignment", "defs.scl", "x = 1\nx = 2\n", exitError, []string{"defs.scl:2:resolve-error"}},
		{"MODULE.bazel reassignment", "MODULE.bazel", "x = 1\nx = 2\n", exitError, []string{"MODULE.bazel:2:resolve-error"}},

		{"private load", "defs.bzl", "load(\"//:a.bzl\", \"_f\")\n_f()\n", exitError, []string{"defs.bzl:1:load-private-symbol"}},

		// Buck2 always allows it, also in one load.
		{"BUCK reassignment", "BUCK", "x = 1\nx = 2\n", exitOK, nil},
		{"BUCK duplicate name in one load", "BUCK", "load(\"//:a.bzl\", \"f\", \"f\")\nf()\n", exitWarning, []string{"BUCK:1:unused"}}, // the first f
		{"BXL reassignment", "a.bxl", reassign, exitOK, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, got := runJSON(t, map[string]string{tt.file: tt.content})
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (diagnostics %v)", code, tt.wantCode, findingStrings(got))
			}
			if gotS := findingStrings(got); !slices.Equal(gotS, tt.want) {
				t.Errorf("diagnostics = %v, want %v", gotS, tt.want)
			}
		})
	}
}
