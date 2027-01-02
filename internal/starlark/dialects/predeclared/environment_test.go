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
			defined:   []string{"rule", "attr", "provider", "struct", "depset", "select", "native", "aspect", "macro", "repository_rule", "module_extension", "tag_class", "transition", "Label", "visibility", "json", "proto", "DefaultInfo", "OutputGroupInfo", "CcInfo", "CcSharedLibraryInfo", "JavaInfo", "AnalysisFailureInfo", "config_common", "platform_common", "testing", "py_internal", "proto_common_do_not_use"},
			undefined: []string{"glob", "package", "cc_library", "http_archive", "local_repository", "module", "bazel_dep", "ToolchainInfo", "providers", "build_options", "strcut"},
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
			file:    "WORKSPACE",
			defined: []string{"workspace", "register_toolchains", "register_execution_platforms", "bind", "local_repository", "new_local_repository", "select", "__workspace_dir__", "filegroup"},
			// Label() is only predeclared in .bzl files (StarlarkRuleFunctionsApi /
			// StarlarkGlobalsImpl.getFixedBzlToplevels); WorkspaceFactory does not bind it.
			undefined: []string{"module", "bazel_dep", "glob", "rule", "Label"},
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

// Buck2 gives every kind of file the same names. Only BUCK files also have the
// rules of the prelude.
func TestBuck2Names(t *testing.T) {
	names := []string{
		// Issue #667.
		"DefaultExecGroup", "__buck2_builtins__", "__internal__", "assembled_dir", "bxl",
		"call_stack_frame", "deprecation", "exec_group", "namespace", "regex",
		// Older and newer releases than the one that the list comes from.
		"ArtifactMetadata", "PromiseArtifact", "soft_error", "warning",
		"AnalysisContext", "Artifact", "Dependency", "attrs", "bxl_main", "bytes", "field",
		"native", "ord", "read_config", "record",
	}
	for _, kind := range []filekind.Kind{filekind.KindBUCK, filekind.KindBzl, filekind.KindBzlBuck} {
		c := checker.New(checker.OptionsFor(Provider{}, "buck2", kind))
		for _, name := range names {
			if diags := check(t, c, "f", "_x = "+name+"\n"); len(diags) != 0 {
				t.Errorf("%s: %s should be predeclared, got %v", kind, name, diags)
			}
		}
		for _, name := range []string{"attr", "depset", "atrs", "Artefact", "regexp"} {
			if diags := check(t, c, "f", "_x = "+name+"\n"); len(diags) != 1 {
				t.Errorf("%s: %s should be reported once, got %v", kind, name, diags)
			}
		}
	}
	for _, name := range buck2OtherNames {
		if slices.Contains(buck2Names, name) {
			t.Errorf("%s is in the generated list too: remove it from buck2OtherNames", name)
		}
	}
}

// No file name gives Buck2's .bzl environment, so the user has to choose it.
func TestBuck2ExtensionFiles(t *testing.T) {
	c := checker.New(checker.OptionsFor(Provider{}, "buck2", filekind.KindBzl))
	diags := check(t, c, "defs.bzl", "_x = cxx_library\n")
	if len(diags) != 1 || diags[0].Code != "unknown-name" || diags[0].Severity != checker.SeverityWarning {
		t.Errorf("a rule of the prelude should be an unknown name, got %v", diags)
	}
	// Bazel rejects both statements.
	if diags := check(t, c, "defs.bzl", "X = b\"a\"\nload(\"//a:b.bzl\", \"y\")\nZ = y\n"); len(diags) != 0 {
		t.Errorf("Buck2 syntax is reported: %v", diags)
	}
}

// Only Bazel has depset, and only in some files.
func TestOpaqueConstructors(t *testing.T) {
	for _, tt := range []struct {
		dialect string
		kind    filekind.Kind
		want    bool
	}{
		{"bazel", filekind.KindBzl, true},
		{"bazel", filekind.KindBUILD, true},
		{"bazel", filekind.KindMODULE, false},
		{"bazel", filekind.KindScl, false},
		{"buck2", filekind.KindBzl, false},
		{"starlark", filekind.KindStarlark, false},
	} {
		env, _ := Provider{}.Environment(tt.dialect, tt.kind)
		if got := slices.Contains(env.OpaqueConstructors, "depset"); got != tt.want {
			t.Errorf("%s %v: depset is opaque: %v, want %v", tt.dialect, tt.kind, got, tt.want)
		}
	}
}

// A type that takes the values of another must not be in the list, or right code gets
// a warning.
func TestTypeNames(t *testing.T) {
	env, _ := Provider{}.Environment("buck2", filekind.KindBzl)
	for name, want := range map[string]bool{
		"AnalysisContext": true, "Artifact": true, "DefaultInfo": true, "Dependency": true,
		"Label": true, "OutputArtifact": true, "cmd_args": true,
		"CmdArgsLike": false, "ConfiguredProvidersLabel": false, "Provider": false, "Select": false, "provider": false,
	} {
		if got := slices.Contains(env.TypeNames, name); got != want {
			t.Errorf("%s stands for a type: %v, want %v", name, got, want)
		}
		if !slices.Contains(env.Names, name) {
			t.Errorf("Buck2 has no %s", name)
		}
	}
	// The names of the types of Bazel differ between versions.
	if env, _ := (Provider{}).Environment("bazel", filekind.KindBzl); len(env.TypeNames) != 0 {
		t.Errorf("types of Bazel: %v", env.TypeNames)
	}
}
