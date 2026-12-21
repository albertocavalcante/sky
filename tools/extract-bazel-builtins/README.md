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

The checked-in BUILD data has not yet been regenerated with this procedure.
After review, regenerate from a **committed** checkout on Linux with the official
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

Once those artifacts land, remove the six Bazel 9 stopgap names in
`internal/starlark/dialects/predeclared/data.go`, update completion tests, and
run `TestNativeRulesMatchBuiltinData`. Keep legacy rules until a versioned
policy replaces them.
