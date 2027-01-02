# Formatter oracle provenance

`just formatdiff` compares the Bazel corpus against the pinned buildifier.
`just formatdiff-buck` compares `buck2/build` against Meta's published
`starlark_fmt` release `2026-12-15`, whose tag resolves to commit
`5dfdf1e344924cf034eeb3ef0352ad3ae6659022`. The downloader verifies each
compressed release asset against its recorded SHA-256 before extraction.
It requires `zstd`; `just formatdiff-clean` removes downloaded and built files.

`starlark_fmt-config.json` is copied without modification from
[`tools/starlark_fmt/config.json` at that commit](https://github.com/meta/buck2/blob/5dfdf1e344924cf034eeb3ef0352ad3ae6659022/tools/starlark_fmt/config.json)
(Git blob `a0aa2dc87977a5ca1ac13981f71513849218a933`). Buck2 is dual-licensed
under MIT or Apache-2.0. The oracle is invoked with this config and the path
`BUCK`; skyfmt receives a temporary file named `BUCK` to select its Buck2
profile. Each oracle has its own allowlist and rejects entries naming another
oracle. An entry of `buck-allowlist.json` is a known difference, not an accepted
one: `BUCK` files should match `starlark_fmt`.

The plain `.star` and `.sky` fixtures are checked for idempotence and parse
equivalence by the formatter property tests; they are not passed to either
host-specific oracle. Buck2 `.bzl` remains untested because skyfmt currently
classifies `.bzl` as Bazel and has no dialect override.
