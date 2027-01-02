# Bazel release facts

Bazel releases differ in the Starlark calls they accept. This tool turns recorded
results from real Bazel binaries into the table that Sky uses to adjust editor
hints to a project's `.bazelversion`.

For example, Bazel 7.7.0 and 8.5.0 accept `flag_alias` in `MODULE.bazel`, but 8.0.0
rejects it. The change reached 7.x after 8.0 had branched. A minimum version
cannot describe that, so each fact belongs to one exact release.

```text
observations.json  ->  generate-bazel-releases  ->  internal/starlark/dialects/bazel_releases_generated.go
recorded by hand       checks and writes           compiled into Sky
```

## Update the table

Run from the repository root after changing `observations.json`:

```sh
go run ./tools/generate-bazel-releases
go run ./tools/generate-bazel-releases -check
go test ./tools/generate-bazel-releases
```

`-check` writes nothing and fails if the table is stale. CI runs it. The tool does
not run Bazel or use the network.

## What is recorded

There are three probes. Each one puts a deliberate failure after the call, so
Bazel always reports an error. Which error it reports is the result.

| Probe | Call on the first line | Deliberate failure on the second line |
| --- | --- | --- |
| `flag` | `MODULE.bazel`: `flag_alias(name = "probe", starlark_flag = "//:sample")` | `bazel_dep(name = "INVALID!")` |
| `none` | `MODULE.bazel`: `bazel_dep(name = "abc", version = "1.0", repo_name = None)` | `bazel_dep(name = "INVALID!")` |
| `eval` | `probe.bzl`: `result = attr.label_list_dict()` | `fail("REACHED_ATTR_SENTINEL")` |

| `outcome` | Meaning | `decision` |
| --- | --- | --- |
| `line2-invalid-module` | `flag` or `none` reached the second line | `accepted` |
| `line2-invalid-module-with-type-control` | The same for `none`, and an integer `repo_name` failed on line one | `accepted` |
| `line2-sentinel` | `eval` reached the second line | `accepted` |
| `line1-undefined-flag` | `flag_alias` is not defined | `rejected` |
| `line1-none-type` | `repo_name` does not take `None` | `rejected` |
| `line1-missing-method` | `attr` has no `label_list_dict` | `rejected` |
| `untested` | No conclusive run | `untested` |

Every release needs all three probes. For an `untested` call, Sky keeps the hints
of its bundled Bazel snapshot. Releases that are not listed get those hints too.

The other fields say where a result came from:

| Field | Meaning |
| --- | --- |
| `release`, `preview` | Exact release. `preview` is true for a release candidate and says nothing about the final release |
| `profile` | Always `default`: Bazel's default language flags |
| `source_revision` | Commit of the release's tag in `bazelbuild/bazel` |
| `reference` | Issue comment or pull request in this repository with the result |
| `log_sha256` | Digest of the captured log, if there is one. Some releases share one, so it does not identify a release |
| `binary_sha256` | Digest of the macOS arm64 binary, if it was recorded |

A missing digest means that it was not recorded. The original logs are not in this
repository.

## Add a result

1. In an empty folder, write the two lines of a probe. For `flag` and `none`, add an
   empty `BUILD.bazel`. For `eval`, write
   `module(name = "probe")` in `MODULE.bazel` and `load(":probe.bzl", "result")` in
   `BUILD.bazel`.
2. Run it with the exact release. [Bazelisk](https://github.com/bazelbuild/bazelisk)
   downloads it:

   ```sh
   USE_BAZEL_VERSION=8.5.0 bazelisk --batch --ignore_all_rc_files query --enable_bzlmod //:all
   ```

3. Compare the error with the table above. Record `accepted` only for the deliberate
   failure, and `rejected` only for the matching first-line error. Anything else, such as
   a failed download, is inconclusive: keep `untested`.
4. Publish the result in an issue or pull request of this repository. Then edit
   `observations.json`. A new release needs three rows, one for each probe, all with the
   same `source_revision`. A row with a result has every field above. Leave out a digest
   that you do not have. A row without a result looks like this:

   ```json
   {
     "release": "8.0.0",
     "preview": false,
     "probe": "eval",
     "profile": "default",
     "decision": "untested",
     "source_revision": "c8217fdd2f20e4a061122c0af0417380d09e9480",
     "outcome": "untested"
   }
   ```

   Update the expected counts in `main_test.go` too.
5. Update the table as above, and review the observations and the table together.

## Boundaries

- The observations describe Bazel, not Sky. Record what Bazel did, not what an
  editor should show.
- The tool uses only the Go standard library and no other Sky package.
- `parse` checks the observations. Only `render` and the output path in `main.go`
  know about Sky's Go code. `parse` also requires each `reference` to link here.

Keep it this way, so that the tool and its data could also serve another project.
