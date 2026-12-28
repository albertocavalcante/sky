package predeclared

import (
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// bazelCalls holds the parameters of Bazel's declaration functions, so that
// calls can be checked without the documentation data.
//
// The names of each function are all those of the @StarlarkMethod annotations
// of Bazel 6.0.0, 7.0.0, 8.0.0, 9.0.0 and of master on 2026-12-28, in
// StarlarkRuleFunctionsApi.java, StarlarkAttrModuleApi.java and
// repository/RepositoryModuleApi.java below
// https://github.com/bazelbuild/bazel/tree/9.0.0/src/main/java/com/google/devtools/build/lib/starlarkbuildapi
// A parameter that only some versions or flags accept is listed, so that no
// call is reported that a Bazel may accept. A leading "!" marks a parameter
// that all of them require.
var bazelCalls = map[string]string{
	"aspect":            "!implementation attr_aspects toolchains_aspects attrs required_providers required_aspect_providers provides requires propagation_predicate fragments host_fragments toolchains doc apply_to_generating_rules exec_compatible_with exec_groups subrules incompatible_use_toolchain_transition required_aspect_hints_providers",
	"exec_group":        "toolchains exec_compatible_with copy_from_rule",
	"macro":             "!implementation attrs inherit_attrs finalizer doc",
	"materializer_rule": "!implementation attrs doc allow_real_deps",
	"module_extension":  "!implementation tag_classes doc environ os_dependent arch_dependent facts_version",
	"provider":          "doc fields init",
	"repository_rule":   "!implementation attrs local environ configure remotable doc",
	"rule":              "!implementation test attrs outputs executable output_to_genfiles fragments host_fragments _skylark_testable toolchains doc provides dependency_resolution_rule exec_compatible_with analysis_test build_setting cfg exec_groups initializer parent extendable subrules incompatible_use_toolchain_transition compile_one_filetype name",
	"subrule":           "!implementation attrs toolchains fragments subrules",
	"tag_class":         "attrs doc",

	"attr.bool":                    "configurable default doc mandatory",
	"attr.dormant_label":           "default doc mandatory",
	"attr.dormant_label_list":      "allow_empty default doc mandatory",
	"attr.int":                     "configurable default doc mandatory values",
	"attr.int_list":                "mandatory allow_empty configurable default doc",
	"attr.label":                   "configurable default materializer doc executable allow_files allow_single_file mandatory skip_validations providers for_dependency_resolution allow_rules cfg aspects flags",
	"attr.label_keyed_string_dict": "allow_empty configurable default doc allow_files allow_rules providers for_dependency_resolution flags mandatory skip_validations cfg aspects",
	"attr.label_list":              "allow_empty configurable default materializer doc allow_files allow_rules providers for_dependency_resolution flags mandatory skip_validations cfg aspects",
	"attr.label_list_dict":         "allow_empty configurable default doc allow_files allow_rules providers for_dependency_resolution flags mandatory skip_validations cfg aspects",
	"attr.license":                 "default doc mandatory",
	"attr.output":                  "doc mandatory",
	"attr.output_list":             "allow_empty doc mandatory",
	"attr.string":                  "configurable default doc mandatory values",
	"attr.string_dict":             "allow_empty configurable default doc mandatory",
	"attr.string_keyed_label_dict": "allow_empty configurable default doc allow_files allow_rules providers for_dependency_resolution flags mandatory cfg aspects",
	"attr.string_list":             "mandatory allow_empty configurable default doc",
	"attr.string_list_dict":        "allow_empty configurable default doc mandatory",
}

// bazelSignatures returns the signatures of the functions that a file with
// these predeclared names can call.
func bazelSignatures(names []string) map[string]builtins.Signature {
	signatures := make(map[string]builtins.Signature)
	for name, params := range bazelCalls {
		root, _, _ := strings.Cut(name, ".")
		if slices.Contains(names, root) {
			signatures[name] = builtins.ParseSignature(name, params)
		}
	}
	return signatures
}
