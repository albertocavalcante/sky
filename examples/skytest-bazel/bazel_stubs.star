"""Bazel's .bzl names for skytest.

    skytest -stubs bazel_stubs.star .

With these names, files that declare rules, providers and attributes load, so
their helper functions can be tested. Nothing here imitates the build. A value
that this file cannot provide faithfully comes from stub.value or stub.module.
Such a placeholder can be stored and passed on, and type() works. Anything else
fails the test, even a comparison with None.

provider() makes real providers, because helpers create provider instances:
fields as a list or dict, the error for an undeclared field, init, attribute
access and equality only within one provider. Error messages say "Provider" and
not the name of the variable.

Arguments of declarations such as rule() are not checked. Names and types follow
Bazel 9.3.2, plus the names that older versions predeclare. Copy the file and
replace what your tests need, for example Label or select, with real functions.
"""

def _declares(name, type):
    """A function that can be called, with a result that only has a type."""

    def declare(*_args, **_kwargs):
        return stub.value(name + "(...)", type = type)

    return declare

def _functions(module, names):
    return {
        name: stub.value(module + "." + name, type = "builtin_function_or_method")
        for name in names
    }

# Declarations.

analysis_test_transition = _declares("analysis_test_transition", "transition")
aspect = _declares("aspect", "Aspect")
configuration_field = _declares("configuration_field", "LateBoundDefault")
exec_group = _declares("exec_group", "exec_group")
exec_transition = _declares("exec_transition", "transition")
macro = _declares("macro", "macro")
materializer_rule = _declares("materializer_rule", "rule")
module_extension = _declares("module_extension", "ModuleExtension")
repository_rule = _declares("repository_rule", "repository_rule")
rule = _declares("rule", "rule")
subrule = _declares("subrule", "Subrule")
tag_class = _declares("tag_class", "tag_class")
transition = _declares("transition", "transition")

def visibility(_value):
    """Limits who may load a file. skytest does not check it."""

# Values that files often create at the top level. They can be stored, not read.

Label = _declares("Label", "Label")
depset = _declares("depset", "depset")
select = _declares("select", "select")

# Providers.

def provider(doc = None, *, fields = None, init = None):
    """A working provider; with init, a pair as in Bazel."""
    return stub.record("Provider", fields = fields, init = init)

def _provider(name):
    return stub.value(name, type = "Provider")

AnalysisFailureInfo = _provider("AnalysisFailureInfo")
AnalysisTestResultInfo = _provider("AnalysisTestResultInfo")
CcInfo = _provider("CcInfo")
CcSharedLibraryHintInfo = _provider("CcSharedLibraryHintInfo")
CcSharedLibraryInfo = _provider("CcSharedLibraryInfo")
CcToolchainConfigInfo = _provider("CcToolchainConfigInfo")
DebugPackageInfo = _provider("DebugPackageInfo")
DefaultInfo = _provider("DefaultInfo")
InstrumentedFilesInfo = _provider("InstrumentedFilesInfo")
JavaInfo = _provider("JavaInfo")
JavaPluginInfo = _provider("JavaPluginInfo")
MaterializedDepsInfo = _provider("MaterializedDepsInfo")
OutputGroupInfo = _provider("OutputGroupInfo")
PackageSpecificationInfo = _provider("PackageSpecificationInfo")
ProtoInfo = _provider("ProtoInfo")
PyInfo = _provider("PyInfo")
PyRuntimeInfo = _provider("PyRuntimeInfo")
RunEnvironmentInfo = _provider("RunEnvironmentInfo")

Actions = _provider("Actions")

# Modules. Reading a member that is not listed fails and names it.

attr = stub.module("attr", **{
    name: _declares("attr." + name, "Attribute")
    for name in [
        "bool",
        "dormant_label",
        "dormant_label_list",
        "int",
        "int_list",
        "label",
        "label_keyed_string_dict",
        "label_list",
        "label_list_dict",
        "license",
        "output",
        "output_list",
        "string",
        "string_dict",
        "string_keyed_label_dict",
        "string_list",
        "string_list_dict",
    ]
})

config = stub.module("config", **{
    name: _declares("config." + name, type)
    for name, type in {
        "bool": "BuildSetting",
        "exec": "ExecTransitionFactory",
        "int": "BuildSetting",
        "none": "transition",
        "string": "BuildSetting",
        "string_list": "BuildSetting",
        "string_set": "BuildSetting",
        "target": "transition",
    }.items()
})

config_common = stub.module(
    "config_common",
    FeatureFlagInfo = _provider("config_common.FeatureFlagInfo"),
    config_feature_flag_transition = _declares("config_common.config_feature_flag_transition", "transition"),
    toolchain_type = _declares("config_common.toolchain_type", "toolchain_type"),
)

platform_common = stub.module("platform_common", **{
    name: _provider("platform_common." + name)
    for name in [
        "ConstraintSettingInfo",
        "ConstraintValueInfo",
        "PlatformInfo",
        "TemplateVariableInfo",
        "ToolchainInfo",
    ]
})

testing = stub.module(
    "testing",
    ExecutionInfo = _provider("testing.ExecutionInfo"),
    **_functions("testing", ["TestEnvironment", "analysis_test"])
)

apple_common = stub.module(
    "apple_common",
    platform = stub.value("apple_common.platform", type = "struct"),
    platform_type = stub.value("apple_common.platform_type", type = "struct"),
    XcodeProperties = _provider("apple_common.XcodeProperties"),
    XcodeVersionConfig = _provider("apple_common.XcodeVersionConfig"),
    **_functions("apple_common", [
        "apple_host_system_env",
        "apple_toolchain",
        "dotted_version",
        "target_apple_env",
    ])
)

native = stub.module("native", **_functions("native", [
    "existing_rule",
    "existing_rules",
    "exports_files",
    "glob",
    "module_name",
    "module_version",
    "package_default_visibility",
    "package_group",
    "package_name",
    "package_relative_label",
    "repo_name",
    "repository_name",
    "subpackages",
]))

coverage_common = stub.module("coverage_common", **_functions("coverage_common", ["instrumented_files_info"]))
proto = stub.module("proto", **_functions("proto", ["encode_text"]))
android_common = stub.module("android_common")
cc_common = stub.module("cc_common")
java_common = stub.module("java_common")
proto_common_do_not_use = stub.module("proto_common_do_not_use")
py_internal = stub.module("py_internal")
