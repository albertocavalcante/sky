# Bazel builtin data

`bazel_build.pb` was refreshed against Bazel 9.0.0. Older rules and public
attributes omitted by the current Bazel output are retained for compatibility.
The reproducible procedure and exact `bazel info build-language` command are
documented in [`tools/extract-bazel-builtins/README.md`](../../../../../../tools/extract-bazel-builtins/README.md).

The [9.0.0 directory](bazel/9.0.0) holds the separate extension and module
APIs. See the [refresh instructions](../../../../../../tools/extract-bazel-builtins/README.md#extension-and-module-apis)
for inputs, provenance and limitations.
