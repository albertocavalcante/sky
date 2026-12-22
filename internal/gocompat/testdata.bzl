"""Makes starlark-go's own test files available to gocompat_test.

Gazelle writes no target for them. This links them into a repository of their
own, so that nothing about the starlark-go module itself has to change.
"""

_PACKAGES = ["resolve", "starlark", "starlarkstruct", "syntax"]

def _starlark_go_testdata_impl(rctx):
    root = rctx.path(rctx.attr.go_mod).dirname
    for package in _PACKAGES:
        rctx.symlink(root.get_child(package, "testdata"), package + "/testdata")
    rctx.file("BUILD.bazel", """\
filegroup(
    name = "testdata",
    srcs = glob(["*/testdata/*.star"]),
    visibility = ["//visibility:public"],
)
""")

_starlark_go_testdata = repository_rule(
    implementation = _starlark_go_testdata_impl,
    attrs = {"go_mod": attr.label(mandatory = True)},
)

def _testdata_impl(_mctx):
    _starlark_go_testdata(name = "starlark_go_testdata", go_mod = "@net_starlark_go//:go.mod")

testdata = module_extension(implementation = _testdata_impl)
