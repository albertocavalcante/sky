# Refresh Bazel BUILD builtins

`bazel info build-language` emits a binary `BuildLanguage` protobuf containing
native BUILD rule definitions. The extractor merges those rules into an existing
`bazel_build.pb`: observed attributes are refreshed by name, while public
attributes missing from the source are retained for compatibility. Bazel 9's
output can omit rule-specific attributes, so these retained attributes are
legacy data and are not verified against the current Bazel version. Empty
source documentation does not replace existing documentation. Older rules,
unrelated values, and type definitions remain available for older workspaces.
Implicit and private attributes (`$`, `:`, or `_` prefixes) are excluded from
refreshed user-facing signatures. Ambiguous non-callable name collisions,
duplicate names, and empty input are errors. Rule ordering and protobuf
encoding are deterministic.

The checked-in BUILD data was refreshed with Bazel 9.0.0 while retaining
legacy public attributes. Regenerate from a **committed** checkout on Linux with the official
Bazel 9.0.0 release installed as `bazel` and the repository's Go toolchain:

```sh
tools/extract-bazel-builtins/regenerate.sh /path/to/new-artifacts
```

The script verifies the Linux x86-64 or ARM64 Bazel binary against the pinned
SHA-256 used by CI, checks `bazel --version` and `.bazelversion`, and runs
`bazel info build-language` in an archived copy of `HEAD`. It then runs:

```sh
go run ./tools/extract-bazel-builtins -input "$build_language_pb" \
  -base internal/starlark/builtins/loader/data/proto/bazel_build.pb \
  -output internal/starlark/builtins/loader/data/proto
(cd internal/starlark/dialects/predeclared && go generate)
```

Only `bazel_build.pb` and `native_rules.go` are copied to the new artifact
directory. Review both artifacts and their provenance before applying them.
The pinned Bazel source and binaries can require network access; use the same
authentication setup as CI for the Go module graph. Do not run Bazel locally
on a resource-constrained host.

Run `TestNativeRulesMatchBuiltinData` after applying the artifacts. Keep legacy
rules until a versioned policy replaces them.

## Extension and module APIs

`bazel info build-language` describes BUILD rules. For extension functions,
`attr` methods and module directives, read the Starlark annotations in
the [Bazel 9.0.0 release](https://github.com/bazelbuild/bazel/releases/tag/9.0.0).
The generated parameter data and abridged summaries derive from
[Bazel](https://github.com/bazelbuild/bazel/tree/93f38093f8e24875c1d015e67311853756bdb27e/src/main/java/com/google/devtools/build/lib),
copyright The Bazel Authors, [Apache 2.0](https://github.com/bazelbuild/bazel/blob/93f38093f8e24875c1d015e67311853756bdb27e/LICENSE).

From the repository root, use JDK 21, `unzip`, `shasum` and `protoc`
(tested with 36.2). Pass the actual release binary, not a Bazelisk launcher.
The script accepts the pinned macOS arm64 and Linux arm64 and x86-64
distributions. It checks the digest before loading any classes.

```sh
tools/extract-bazel-builtins/api.sh /path/to/bazel-9.0.0-darwin-arm64 new-api
diff -r internal/starlark/builtins/loader/data/proto/bazel/9.0.0 new-api
```

Review differences before replacing both files. The generator sorts
functions, preserves positional and keyword argument boundaries and selects
documented members and parameters under the annotation flag defaults.
It omits private parameters and leaves a type blank when it cannot map
every alternative. The snapshot does not record
the history of a flag or return types. Use this snapshot
for editor hints only. It cannot establish availability in other versions.
