# Bazel release observations

This input records exact-release decisions for three call forms under default
language semantics. Each row applies only to the recorded release and flags.
For an `untested` call, Sky keeps the bundled snapshot. The `rc` entry
covers only that release candidate.

| Probe | File role and first statement | Positive control | Rejection |
| --- | --- | --- | --- |
| `flag` | `MODULE.bazel`: `flag_alias(name = "probe", starlark_flag = "//:sample")` | Invalid module name on the deliberately invalid second line | `flag_alias` is undefined on line one |
| `none` | `MODULE.bazel`: `bazel_dep(name = "abc", version = "1.0", repo_name = None)` | Invalid module name on the deliberately invalid second line | `repo_name` rejects `NoneType` on line one |
| `eval` | Loaded `probe.bzl`: `result = attr.label_list_dict()` followed by `fail("REACHED_ATTR_SENTINEL")` | The sentinel is reached | `attr` has no such method |

The second module line is `bazel_dep(name = "INVALID!")`. For `eval`, the
BUILD file loads `result` from `:probe.bzl`. The native experiments used
`--ignore_all_rc_files`, `query --enable_bzlmod //:all`, and Bazel's default
language flags. Some initial runs disabled fetching. Inconclusive setup failures were rerun
with fetching permitted. Reaching the sentinel shows that the first call passed.
The build then fails on purpose.

`source_revision` identifies the commit of the Bazel source tag. The normalized outcome and decision come from the linked public probe
record. `log_sha256` identifies a captured log when available and
`binary_sha256` identifies a captured Darwin arm64 binary checksum when
available. Empty digests are not assertions about the binary or log. The two
8.9.0 MODULE decisions are from [the public decision record](https://github.com/albertocavalcante/sky/pull/1057),
which records the line-two result and the `repo_name` invalid-type control.
The original logs and binary digest are not included here.

From `internal/starlark/dialects`, run `go generate` to regenerate the compiled
table. Run `go test gen_bazel_releases.go gen_bazel_releases_test.go` to check
that it is current, deterministic, complete and rejects malformed inputs. The
generator reads only this directory and writes Go source. It does not run
Bazel or access the network. Review changes to observations and compiled output
together. Do not promote missing or inconclusive evidence to rejection.

The `outcome` values record the decisive observation, separately from its
accepted or rejected decision. `line2-invalid-module` is the second-line module
control. `line1-undefined-flag`, `line1-none-type` and
`line1-missing-method` identify the three corresponding first-line rejections.
`line2-sentinel` is the extension's deliberate failure after the call. The
8.9.0 `repo_name` result also records the invalid-type control with
`line2-invalid-module-with-type-control`.
