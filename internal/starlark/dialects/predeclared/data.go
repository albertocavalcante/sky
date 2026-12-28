package predeclared

import (
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Host globals each kind of file predeclares beyond the core Starlark
// universe. These are names only: documentation and signatures live in the
// builtin data, which also supplies the native rules (see Environment).
//
// Bazel names follow the API reference generated from Bazel's sources,
// https://bazel.build/rules/lib/globals (one page per file kind),
// https://bazel.build/rules/lib/toplevel and
// https://bazel.build/rules/lib/providers. The BUILD, .bzl, MODULE.bazel,
// REPO.bazel and VENDOR.bazel names were checked with Bazel 9.0.0: each
// candidate was referenced in a probe workspace and `bazel query //...` (or
// `bazel vendor` for VENDOR.bazel) reported the ones that are not defined.
// That found names the pages omit, such as json and licenses in BUILD files.
// Names marked legacy below are not Bazel 9.0.0 globals; they stay listed,
// like the autoloaded providers, so files written for older versions still
// check cleanly. WORKSPACE names were not probed, as Bazel 9 no longer reads
// WORKSPACE files: they come from the Bazel 8 reference and Bazel 8's
// WorkspaceFactory, and a WORKSPACE file also sees every native rule a BUILD
// file does. To refresh, compare the lists with the pages of a new release
// and repeat the probe.
//
// Buck2 gives the same names to all its files, BXL names included: see
// base_globals in its globals.rs. gen_buck2_names.go asks a Buck2 binary for
// them, and buck2OtherNames has the few it does not list. The prelude adds each
// rule in BUCK files.
//
// Kinds whose host binds names no list can pin down are open. Bazel BUILD
// and WORKSPACE files get the native rules of whatever Bazel version runs
// them, and Buck2 BUCK files every rule of the repository's own prelude; the
// files only call these, so those kinds are open to callees only and any
// other unknown name is an error. Bazel .bzl and Buck2 .bxl files also use
// version- and flag-dependent providers and modules as values, so they are
// fully open. MODULE.bazel, REPO.bazel and VENDOR.bazel have small fixed
// APIs, so they are closed.

var bazelEnvironments = map[filekind.Kind]builtins.Environment{
	// Bazel parses BUILD files with loadBindsGlobally(true) and
	// allowToplevelRebinding(true): PackageFunction.java, 7.7.3 line 1541,
	// 8.9.0 line 1287 and 9.3.2 line 1361.
	filekind.KindBUILD: {GlobalReassign: true, LoadBindsGlobally: true, Openness: builtins.OpenCallees, Names: []string{
		"depset", "environment_group", "existing_rule", "existing_rules",
		"exports_files", "glob", "json", "licenses", "module_name",
		"module_version", "package", "package_default_visibility",
		"package_group", "package_name", "package_relative_label", "proto",
		"repo_name", "repository_name", "select", "subpackages",
		// Legacy: removed in Bazel 8.0.
		"distribs",
	}},
	// filekind never classifies a file as KindBzlmod, so it has no entry.
	// Bazel accepts type annotations here by default since 8.8.0, and never in the
	// other files: DEFAULT_EXPERIMENTAL_STARLARK_TYPE_SYNTAX in FlagConstants.java
	// and shouldUseTypeSyntax in BzlCompileFunction.java.
	filekind.KindBzl: {Openness: builtins.Open, Names: bzlGlobals, Types: builtins.IgnoredTypes},
	// Bazel 9.0.0 StarlarkGlobalsImpl.getSclToplevels:
	// https://github.com/bazelbuild/bazel/blob/93f38093f8e24875c1d015e67311853756bdb27e/src/main/java/com/google/devtools/build/lib/analysis/starlark/StarlarkGlobalsImpl.java#L111-L126
	filekind.KindScl: {Names: []string{"struct", "visibility"}},
	// WORKSPACE files use the same two options: WorkspaceFileFunction.java,
	// 7.7.3 lines 162-166 and 8.9.0 lines 170-174. Bazel 9 does not read them.
	filekind.KindWORKSPACE: {GlobalReassign: true, LoadBindsGlobally: true, Openness: builtins.OpenCallees, Names: []string{
		"DEFAULT_SYSTEM_JAVABASE", "__embedded_dir__", "__workspace_dir__", "bind",
		"depset", "json", "proto", "register_execution_platforms",
		"register_toolchains", "select", "workspace",
	}},
	filekind.KindMODULE: {Names: []string{
		"archive_override", "bazel_dep", "flag_alias", "git_override", "include",
		"inject_repo", "local_path_override", "module", "multiple_version_override",
		"override_repo", "register_execution_platforms", "register_toolchains",
		"single_version_override", "use_extension", "use_repo", "use_repo_rule",
	}},
	filekind.KindREPO:   {Names: []string{"ignore_directories", "repo"}},
	filekind.KindVENDOR: {Names: []string{"ignore", "pin"}},
}

var bzlGlobals = []string{
	// Functions.
	"Label", "analysis_test_transition", "aspect", "configuration_field",
	"depset", "exec_group", "exec_transition", "macro", "materializer_rule",
	"module_extension", "provider", "repository_rule", "rule", "select",
	"struct", "subrule", "tag_class", "transition", "visibility",
	// Modules.
	"android_common", "apple_common", "attr", "cc_common", "config",
	"config_common", "coverage_common", "java_common", "json", "native",
	"platform_common", "proto", "testing",
	// Providers.
	"Actions", "AnalysisFailureInfo", "AnalysisTestResultInfo", "CcInfo",
	"CcSharedLibraryHintInfo", "CcSharedLibraryInfo", "CcToolchainConfigInfo",
	"DebugPackageInfo", "DefaultInfo", "InstrumentedFilesInfo",
	"MaterializedDepsInfo", "OutputGroupInfo", "PackageSpecificationInfo",
	"RunEnvironmentInfo",
	// Providers that Bazel 9 only predeclares through autoloads.
	"JavaInfo", "JavaPluginInfo", "ProtoInfo", "PyInfo", "PyRuntimeInfo",
	// Undocumented names that protobuf and rules_python use. Bazel 9.0.0 reports
	// py_internal outside rules_python, tools/build_defs/python and its own files:
	// BazelRuleClassProvider.java. A file name does not tell which repository it is.
	"proto_common_do_not_use", "py_internal",
	// Not listed: providers and build_options. Only the file of
	// `bazel cquery --starlark:file` has them.
}

// buck2OtherNames are the names that buck2Names lacks.
var buck2OtherNames = []string{
	// dir(__buck2_builtins__) leaves out the two namespaces of base_globals.
	"__buck2_builtins__", "__internal__",
	// The one public symbol of the standard prelude.bzl. The rules it carries,
	// which BUCK files also see as globals, depend on the repository's prelude.
	"native",
	// In facebook/buck2 commit 588f3e828a606321a670492562b4f4c7697f2201, which is
	// newer than the release that buck2Names comes from.
	"ArtifactMetadata",
	// Legacy: in a build of commit 7e3d2cbc338b085ecdc236c5c326ab6bfd30eb17 of
	// 2026-01-24, and removed before release 2026-12-15.
	"PromiseArtifact", "implicit_package_symbol", "soft_error", "warning",
}

var buck2Globals = slices.Concat(buck2Names, buck2OtherNames)

var buck2Environments = map[filekind.Kind]builtins.Environment{
	filekind.KindBUCK: {Openness: builtins.OpenCallees, Names: buck2Globals, Escapes: builtins.Buck2Escapes, FStrings: true, RebindGlobals: true, Syntax: builtins.SyntaxRules{Files: "build files", NoDef: true, NoKeywordOnly: true, NoTabs: true}},
	// A .bzl file that the user says is Buck2's. No file name leads here.
	filekind.KindBzl:     {Openness: builtins.Open, Names: buck2Globals, Escapes: builtins.Buck2Escapes, FStrings: true, RebindGlobals: true, Syntax: builtins.SyntaxRules{NoTabs: true}, TopLevelControl: true, Types: builtins.ResolvedTypes},
	filekind.KindBzlBuck: {Openness: builtins.Open, Names: buck2Globals, Escapes: builtins.Buck2Escapes, FStrings: true, RebindGlobals: true, Syntax: builtins.SyntaxRules{NoTabs: true}, TopLevelControl: true, Types: builtins.ResolvedTypes},
}

// buck2PreludeNames is a sorted snapshot of the open-source standard prelude
// at facebook/buck2 commit 81ce9cbd9b8f23c2a704adefc3f957b0cb67e77b.
// See the skycheck documentation for source paths and the refresh procedure.
// These are added only to BUCK files; repository-specific rules remain open.
var buck2PreludeNames = []string{
	"alias",
	"android_aar",
	"android_app_modularity",
	"android_binary",
	"android_build_config",
	"android_bundle",
	"android_emulators",
	"android_instrumentation_apk",
	"android_instrumentation_test",
	"android_library",
	"android_manifest",
	"android_prebuilt_aar",
	"android_resource",
	"apk_genrule",
	"apple_app_intents",
	"apple_asset_catalog",
	"apple_binary",
	"apple_bundle",
	"apple_info_plist",
	"apple_ipa_package",
	"apple_library",
	"apple_library_for_distribution",
	"apple_macos_bundle",
	"apple_metal_library",
	"apple_package",
	"apple_provisioning_profile_sources",
	"apple_resource",
	"apple_resource_dedupe_alias",
	"apple_selective_debugging",
	"apple_simulators",
	"apple_spm_package",
	"apple_static_archive",
	"apple_test",
	"apple_toolchain",
	"apple_tools",
	"apple_universal_executable",
	"apple_watchos_bundle",
	"apple_xcframework",
	"apple_xcuitest",
	"build_variants",
	"command_alias",
	"config_setting",
	"configuration_alias",
	"configured_alias",
	"constraint",
	"constraint_setting",
	"constraint_value",
	"core_data_model",
	"csharp_binary",
	"csharp_library",
	"cxx",
	"cxx_binary",
	"cxx_flags",
	"cxx_genrule",
	"cxx_headers_bundle",
	"cxx_library",
	"cxx_lua_extension",
	"cxx_precompiled_header",
	"cxx_python_extension",
	"cxx_test",
	"cxx_toolchain",
	"cxx_toolchain_override",
	"cxx_universal_executable",
	"cython_library",
	"cython_static_extension",
	"cython_toolchain",
	"erlang_app",
	"erlang_app_includes",
	"erlang_application",
	"erlang_escript",
	"erlang_otp_binaries",
	"erlang_release",
	"erlang_test",
	"erlang_tests",
	"exec_platform_marker_constraint",
	"export_file",
	"extract_archive",
	"filegroup",
	"gen_aidl",
	"genrule",
	"git_fetch",
	"go_binary",
	"go_bootstrap_binary",
	"go_exported_library",
	"go_library",
	"go_stdlib",
	"go_test",
	"gwt_binary",
	"haskell_binary",
	"haskell_ghci",
	"haskell_haddock",
	"haskell_ide",
	"haskell_library",
	"haskell_prebuilt_library",
	"http_archive",
	"http_file",
	"jar_genrule",
	"java_annotation_processor",
	"java_binary",
	"java_library",
	"java_plugin",
	"java_test",
	"js_bundle",
	"js_bundle_genrule",
	"js_library",
	"julia_binary",
	"julia_jll_library",
	"julia_library",
	"julia_test",
	"keystore",
	"kotlin_library",
	"kotlin_test",
	"link_group_map",
	"llvm_link_bitcode",
	"lua_binary",
	"lua_library",
	"matlab_program",
	"mockingbird_mock",
	"ndk_toolchain",
	"nodejs_binary",
	"nodejs_build",
	"nodejs_library",
	"nodejs_node_modules",
	"nodejs_runtime",
	"nodejs_test",
	"ocaml_binary",
	"ocaml_library",
	"ocaml_object",
	"ocaml_shared",
	"platform",
	"prebuilt_apple_framework",
	"prebuilt_apple_xcframework",
	"prebuilt_cxx_library",
	"prebuilt_cxx_library_group",
	"prebuilt_dotnet_library",
	"prebuilt_jar",
	"prebuilt_native_library",
	"prebuilt_ocaml_library",
	"prebuilt_python_library",
	"python",
	"python_binary",
	"python_bootstrap_binary",
	"python_bootstrap_binary_stage0",
	"python_bootstrap_library",
	"python_library",
	"python_needed_coverage_test",
	"python_runtime_bundle",
	"python_test",
	"remote_file",
	"required_reasons_tools",
	"resource_group_map",
	"robolectric_test",
	"rust_binary",
	"rust_library",
	"rust_python_extension",
	"rust_test",
	"rust_with_workspace",
	"scene_kit_assets",
	"sh_binary",
	"sh_test",
	"swift_toolchain",
	"test_suite",
	"toolchain_alias",
	"transformation_spec",
	"versioned_alias",
	"windows_resource",
	"worker_tool",
	"write_file",
	"xcode_files",
	"zip_file",
}
