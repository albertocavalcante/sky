# Bazel Setup

Sky uses Bazel with bzlmod enabled and Bazel 9.

## Version

- `.bazelversion` pins Bazel `9.0.0`.
- `.bazelrc` enables bzlmod and isolated module extension usage.

## Protocol Buffers compiler (protoc)

`proto_library` and `go_proto_library` need `protoc`. That includes sky's
`internal/starlark/builtins/proto` and the buildtools protos that gazelle
generates for `go_deps`. CI and local builds use protobuf's **prebuilt protoc**
instead of compiling protoc, abseil-cpp and zlib from C++ source. Source
builds of protoc meant about 640 C++ compile actions on a cold build.

- **Enabled by** `common --@protobuf//bazel/toolchains:prefer_prebuilt_protoc`
  in `.bazelrc`.
- **Integrity:** Bazel downloads the `protoc-<version>-<platform>.zip` release
  asset and checks it against a sha256 that ships inside the protobuf module
  archive. The Bazel Central Registry pins that archive by integrity hash.
  Before a proto action runs, a validation action also checks that
  `protoc --version` matches the protobuf module version.
- **Platforms:** prebuilt binaries exist for Linux (x86_64, aarch64 and
  others), macOS (arm64, x86_64) and Windows (win32, win64). On any other
  execution platform, toolchain resolution falls back automatically to
  building protoc from source.
- **Force a source build** for one invocation:

  ```bash
  bazel build --no@protobuf//bazel/toolchains:prefer_prebuilt_protoc //...
  ```

- **Why `protobuf` is pinned at 33.4 in `MODULE.bazel`:** 33.4 is the first
  regular release with this flag. It appeared in 33.3, which is yanked on the
  Bazel Central Registry. 33.4 is also what Bazel 9.0.0's own `bazel_tools`
  resolves protobuf to, so the pin changes no resolved version. From protobuf
  34.0 the flag defaults to true.
- **Revert:** delete the flag from `.bazelrc`. The protobuf pin can stay.

## Formatting

Rules from `aspect_rules_lint` provide `format_multirun`:

```bash
bazel run //:format
bazel run //:format.check
```

## Linting

Go linting is handled via `nogo` from `rules_go` and runs automatically during
Bazel builds.

```bash
bazel build //...
```

To opt out of nogo for generated code, add `tags = ["no-nogo"]`.
