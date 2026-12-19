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
// Buck2 names come from https://buck2.build/docs/api/build/ and were checked
// with `buck2 uquery` in a cell without a prelude; the BXL additions come
// from Buck2's bxl starlark_defs sources. BUCK, .bzl and PACKAGE files share
// them. The prelude adds `native` and, in BUCK files, each rule.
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
	filekind.KindBUILD: {Openness: builtins.OpenCallees, Names: []string{
		"depset", "environment_group", "existing_rule", "existing_rules",
		"exports_files", "glob", "json", "licenses", "module_name",
		"module_version", "package", "package_default_visibility",
		"package_group", "package_name", "package_relative_label", "proto",
		"repo_name", "repository_name", "select", "subpackages",
		// Native rules of Bazel 9.0.0 that the generated rule data predates.
		"cc_shared_library", "cc_static_library", "java_plugins_flag_alias",
		"memprof_profile", "propeller_optimize", "starlark_doc_extract",
		// Legacy: removed in Bazel 8.0.
		"distribs",
	}},
	// filekind never classifies a file as KindBzlmod, so it has no entry.
	filekind.KindBzl: {Openness: builtins.Open, Names: bzlGlobals},
	filekind.KindWORKSPACE: {Openness: builtins.OpenCallees, Names: []string{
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
	// REPO.bazel and VENDOR.bazel; the classifier gives both this kind.
	filekind.KindStarlark: {Names: []string{"ignore", "ignore_directories", "pin", "repo"}},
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
	// Not listed: py_internal and proto_common_do_not_use, which Bazel binds
	// only in .bzl files of the few repositories allowlisted to use them, so a
	// reference elsewhere is a real error.
}

var buck2Globals = []string{
	// Functions.
	"anon_rule", "dedupe", "dynamic_actions", "get_base_path", "get_cell_name",
	"get_parent_modifiers", "glob", "host_info", "implicit_package_symbol",
	"load_symbols", "oncall", "package", "package_name", "provider",
	"provider_field", "read_config", "read_oncall", "read_package_value",
	"read_parent_package_value", "read_root_config", "regex_match",
	"repository_name", "rule", "rule_exists", "select", "select_map",
	"select_test", "set_cfg_constructor", "set_modifiers", "sha1", "sha256",
	"soft_error", "transition", "transitive_set", "warning",
	"write_package_value",
	// Modules and helpers.
	"attrs", "breakpoint", "call_stack", "cmd_args", "debug", "dynattrs",
	"enum", "eval_type", "field", "filter", "isinstance", "json", "map",
	"partial", "plugins", "pprint", "prepr", "pstr", "record", "struct",
	"typing",
	// Providers and types commonly named in build files.
	"ConstraintSettingInfo", "ConstraintValueInfo", "DefaultInfo", "Label",
	"PlatformInfo", "RunInfo",
	// The one public symbol of the standard prelude.bzl. The rules it carries,
	// which BUCK files also see as globals, depend on the repository's prelude.
	"native",
}

var buck2Environments = map[filekind.Kind]builtins.Environment{
	filekind.KindBUCK: {Openness: builtins.OpenCallees, Names: buck2Globals},
	// BXL files add the BXL API.
	filekind.KindBzlBuck: {Openness: builtins.Open, Names: slices.Concat(buck2Globals, []string{
		"bxl", "bxl_main", "cli_args", "ctarget_set", "fail_no_stacktrace",
		"get_path_without_materialization", "get_paths_without_materialization",
		"now", "utarget_set",
	})},
}
