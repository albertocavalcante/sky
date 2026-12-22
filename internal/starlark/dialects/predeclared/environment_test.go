package predeclared

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// TestEnvironment checks, per file name, which names resolve and how an
// unknown name is reported. Files are classified as the tools classify them.
func TestEnvironment(t *testing.T) {
	tests := []struct {
		file      string
		defined   []string
		undefined []string // names that do not resolve
		openness  builtins.Openness
	}{
		{
			file:      "BUILD.bazel",
			defined:   []string{"glob", "select", "package", "package_group", "licenses", "exports_files", "package_name", "repo_name", "existing_rules", "depset", "json", "proto", "environment_group", "cc_library", "filegroup", "genrule", "config_setting", "test_suite", "alias", "starlark_doc_extract", "py_library"},
			undefined: []string{"struct", "Label", "DefaultInfo", "module", "bazel_dep", "rule", "attr", "provider", "native", "workspace", "repo", "cc_libary"},
			openness:  builtins.OpenCallees,
		},
		{
			file:      "zlib.BUILD",
			defined:   []string{"glob", "cc_library"},
			undefined: []string{"module"},
			openness:  builtins.OpenCallees,
		},
		{
			file:      "defs.bzl",
			defined:   []string{"rule", "attr", "provider", "struct", "depset", "select", "native", "aspect", "macro", "repository_rule", "module_extension", "tag_class", "transition", "Label", "visibility", "json", "proto", "DefaultInfo", "OutputGroupInfo", "CcInfo", "CcSharedLibraryInfo", "JavaInfo", "AnalysisFailureInfo", "config_common", "platform_common", "testing"},
			undefined: []string{"glob", "package", "cc_library", "http_archive", "local_repository", "module", "bazel_dep", "ToolchainInfo", "py_internal", "proto_common_do_not_use", "strcut"},
			openness:  builtins.Open,
		},
		{
			file:      "MODULE.bazel",
			defined:   []string{"module", "bazel_dep", "use_extension", "use_repo", "use_repo_rule", "register_toolchains", "register_execution_platforms", "single_version_override", "multiple_version_override", "archive_override", "git_override", "local_path_override", "include", "inject_repo", "override_repo"},
			undefined: []string{"glob", "select", "rule", "cc_library", "workspace", "load_extension"},
		},
		{
			file:      "deps.MODULE.bazel",
			defined:   []string{"bazel_dep", "use_repo"},
			undefined: []string{"glob"},
		},
		{
			file:      "WORKSPACE",
			defined:   []string{"workspace", "register_toolchains", "register_execution_platforms", "bind", "local_repository", "new_local_repository", "select", "__workspace_dir__", "filegroup"},
			undefined: []string{"module", "bazel_dep", "glob", "rule"},
			openness:  builtins.OpenCallees,
		},
		{
			file:      "REPO.bazel",
			defined:   []string{"repo", "ignore_directories"},
			undefined: []string{"module", "glob", "package", "ignore", "pin"},
		},
		{
			file:      "BUCK",
			defined:   []string{"glob", "select", "read_config", "package_name", "host_info", "struct", "load_symbols", "rule_exists", "read_package_value", "oncall", "native", "cxx_library", "remote_file", "python_binary", "apple_resource"},
			undefined: []string{"module", "bazel_dep", "attr", "cxx_libary", "my_custom_rule"},
			openness:  builtins.OpenCallees,
		},
		{
			file:      "VENDOR.bazel",
			defined:   []string{"ignore", "pin"},
			undefined: []string{"glob", "bazel_dep", "repo", "ignore_directories"},
		},
		{
			file:      "query.bxl",
			defined:   []string{"bxl", "bxl_main", "cli_args", "ctarget_set", "struct"},
			undefined: []string{"bazel_dep"},
			openness:  builtins.Open,
		},
		{
			file:      "lib.star",
			defined:   []string{"len", "print", "None"},
			undefined: []string{"glob", "select", "struct", "rule", "module", "cc_library", "json"},
		},
		{
			file:      "Tiltfile",
			defined:   []string{"len"},
			undefined: []string{"glob", "cc_library"},
		},
		{
			// Please Build files are plain Starlark to the classifier.
			file:      "BUILD.plz",
			defined:   []string{"len"},
			undefined: []string{"glob", "cc_library"},
		},
	}
	cl := classifier.NewDefaultClassifier()
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			class, err := cl.Classify(tt.file)
			if err != nil {
				t.Fatal(err)
			}
			opts := checker.OptionsFor(Provider{}, class.Dialect, class.FileKind)
			opts.ReportUnused = false
			c := checker.New(opts)
			for _, name := range tt.defined {
				if diags := check(t, c, tt.file, "_x = "+name+"\n"); len(diags) != 0 {
					t.Errorf("%s: %s should be predeclared, got %v", tt.file, name, diags)
				}
			}
			for _, name := range tt.undefined {
				// A value use, then a call.
				for i, src := range []string{"_x = " + name + "\n", name + "()\n"} {
					wantCode, wantSeverity := "undefined", checker.SeverityError
					if tt.openness == builtins.Open || tt.openness == builtins.OpenCallees && i == 1 {
						wantCode, wantSeverity = "unknown-name", checker.SeverityWarning
					}
					diags := check(t, c, tt.file, src)
					if len(diags) != 1 || diags[0].Code != wantCode || diags[0].Severity != wantSeverity {
						t.Errorf("%s: %q should be reported as %s %s, got %v", tt.file, src, wantSeverity, wantCode, diags)
					}
				}
			}
		})
	}
}

func check(t *testing.T, c *checker.Checker, file, src string) []checker.Diagnostic {
	t.Helper()
	diags, err := c.CheckFile(file, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return diags
}

// Unsupported dialects and kinds are reported as unknown, so callers do not
// mistake an empty environment for a complete one.
func TestEnvironment_Unknown(t *testing.T) {
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
	}{
		{"buck2", filekind.KindScl},
		{"tilt", filekind.KindStarlark},
		{"", filekind.KindBUILD},
		{"bazel", filekind.KindSkyI},
		{"buck2", filekind.KindBUILD},
	} {
		if env, known := (Provider{}).Environment(tc.dialect, tc.kind); known {
			t.Errorf("Environment(%q, %q) = %v, true; want unknown", tc.dialect, tc.kind, env)
		}
	}
}

// native_rules.go must match the builtin data it is generated from, so the
// data stays the single source of native rule names.
func TestNativeRulesMatchBuiltinData(t *testing.T) {
	p := loader.NewProtoProvider()
	for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindWORKSPACE} {
		documented, err := p.Builtins("bazel", kind)
		if err != nil || len(documented.Functions) == 0 {
			t.Fatalf("Builtins(bazel, %s) = %d functions, %v; want rules", kind, len(documented.Functions), err)
		}
		var want []string
		for _, fn := range documented.Functions {
			want = append(want, fn.Name)
		}
		slices.Sort(want)
		want = slices.Compact(want)
		if got := bazelNativeRules[kind]; !slices.Equal(got, want) {
			t.Errorf("native_rules.go for %s is stale; run go generate in this package\ngot  %v\nwant %v", kind, got, want)
		}
	}
}

// Callers may modify the names they receive without changing the data.
func TestEnvironmentReturnsCopies(t *testing.T) {
	for _, dialect := range []string{"bazel", "buck2"} {
		kind := filekind.KindBUILD
		if dialect == "buck2" {
			kind = filekind.KindBUCK
		}
		env, _ := Provider{}.Environment(dialect, kind)
		env.Names[0] = "clobbered"
		again, _ := Provider{}.Environment(dialect, kind)
		if again.Names[0] == "clobbered" {
			t.Errorf("Environment(%s, %s) shares its names with the caller", dialect, kind)
		}
	}
}

func TestBuck2PreludeSnapshot(t *testing.T) {
	if len(buck2PreludeNames) != 170 {
		t.Fatalf("snapshot has %d names, want 170", len(buck2PreludeNames))
	}
	if !slices.IsSorted(buck2PreludeNames) {
		t.Error("snapshot must be sorted")
	}
	for i := 1; i < len(buck2PreludeNames); i++ {
		if buck2PreludeNames[i-1] == buck2PreludeNames[i] {
			t.Errorf("duplicate %q", buck2PreludeNames[i])
		}
	}
	for _, name := range []string{"cxx_library", "python_binary", "remote_file", "apple_resource", "rust_with_workspace", "extract_archive", "cxx", "python"} {
		if !slices.Contains(buck2PreludeNames, name) {
			t.Errorf("missing pinned prelude export %q", name)
		}
	}
	bxl, ok := (Provider{}).Environment("buck2", filekind.KindBzlBuck)
	if !ok || slices.Contains(bxl.Names, "cxx_library") {
		t.Errorf("BUCK-only names leaked to BXL: %+v", bxl)
	}
}

// No file name gives Buck2's .bzl environment, so the user has to choose it. The
// names of its types must not reach BUCK files, whose findings would change without
// a choice. A .bxl file needs them for its type annotations.
func TestBuck2ExtensionFiles(t *testing.T) {
	opts := checker.OptionsFor(Provider{}, "buck2", filekind.KindBzl)
	c := checker.New(opts)
	for _, name := range []string{"attrs", "record", "field", "read_config", "native", "Artifact", "AnalysisContext", "Dependency", "bytes", "ord"} {
		if diags := check(t, c, "defs.bzl", "_x = "+name+"\n"); len(diags) != 0 {
			t.Errorf("%s should be predeclared, got %v", name, diags)
		}
	}
	for _, name := range []string{"attr", "depset", "atrs", "Artefact", "cxx_library", "bxl_main"} {
		diags := check(t, c, "defs.bzl", "_x = "+name+"\n")
		if len(diags) != 1 || diags[0].Code != "unknown-name" || diags[0].Severity != checker.SeverityWarning {
			t.Errorf("%s should be an unknown name, got %v", name, diags)
		}
	}
	// Bazel rejects both statements.
	if diags := check(t, c, "defs.bzl", "X = b\"a\"\nload(\"//a:b.bzl\", \"y\")\nZ = y\n"); len(diags) != 0 {
		t.Errorf("Buck2 syntax is reported: %v", diags)
	}
	// Update the count with the list. It catches a name that is lost by accident.
	if len(buck2Types) != 65 || !slices.IsSorted(buck2Types) {
		t.Errorf("%d types, want 65 sorted ones", len(buck2Types))
	}
	for _, name := range buck2Types {
		if slices.Contains(buck2Globals, name) {
			t.Errorf("%s is listed twice", name)
		}
		if env, _ := (Provider{}).Environment("buck2", filekind.KindBUCK); slices.Contains(env.Names, name) {
			t.Errorf("%s leaked to BUCK files", name)
		}
		if env, _ := (Provider{}).Environment("buck2", filekind.KindBzlBuck); !slices.Contains(env.Names, name) {
			t.Errorf("%s is missing in .bxl files", name)
		}
	}
}
