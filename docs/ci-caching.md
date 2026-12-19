# CI caching

Only the `Bazel Build & Test` job in `.github/workflows/ci.yml` persists a cache,
and only a cache of **public** material. Every other job (Go, lint, vet, binary
size, security, release snapshot) is deliberately cold.

## Why the cache is split

Sky is a public repository that builds against private CST modules. GitHub
documents that a workflow can restore caches from its own ref and from the
default branch, that this includes pull requests from forks, and that anyone
with read access can create a pull request and read a cache's contents
([dependency caching reference][gh-cache]). A cache saved from `main` is
therefore readable by anyone, so it must not contain private module source or
anything compiled from it.

The job therefore has two phases:

1. **Warm-up (cached).** Builds `//internal/starlark/builtins/proto:proto`,
   whose closure is protoc compiled from source (protobuf, abseil, upb) plus
   the Go SDK. All inputs are public downloads and public sources. Its disk
   cache and repository cache are scanned for private module names and token
   patterns, then saved (default branch only).
2. **Main build and tests (not saved).** Run with the same cache directories,
   but only after the save step. A measured run showed that this build writes
   private module material into both directories (121 disk-cache files and 238
   repository-cache files matched the private module names), so nothing that
   runs after the save step may ever be saved.

## Keys, eviction, invalidation

- Key: `bazel-public-v1-<os>-<arch>-<hash of .bazelversion, .bazelrc,
  MODULE.bazel, MODULE.bazel.lock, go.mod, go.sum>`. `restore-keys` falls back
  to the newest cache for the same OS and architecture, so a pull request that
  changes an input still starts from the last `main` cache.
- Only default-branch runs save, and an exact-key hit is never re-saved.
  Pull requests restore only.
- A restore-keys fallback is re-saved under a new key, so generations could
  accumulate. If the restored directories exceed 1.5 GiB they are discarded and
  rebuilt (a normal generation is about 340 MB of disk cache plus 260 MB of
  repository cache, 260 MiB compressed).
- GitHub evicts entries unused for 7 days and the least recently used entries
  once the repository exceeds 10 GB.
- To invalidate everything, bump `v1` in the key (both `key` and `restore-keys`)
  or delete the entries with `gh cache delete`.

## Adding a cache elsewhere

Do not cache `GOMODCACHE`, `GOCACHE`, the Bazel output base, or a disk cache
that a build with private modules has written to. If a job needs a cache,
produce it from public inputs only and extend the private-material check.

[gh-cache]: https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching
