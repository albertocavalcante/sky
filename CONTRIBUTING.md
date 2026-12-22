# Contributing

Prefer small patches with clear behavior.

## Development

```bash
just setup
just format
just lint
just test
```

Binary sizes are budgeted per CLI (`just size-check`; see
[docs/binary-size.md](docs/binary-size.md)).

Go-only iteration is also supported:

```bash
go test ./...
```

The pre-push hook runs Go tests and Bazel for source and fixture changes,
website builds for changes under `docs/website/`, and an isolated hook test
for hook changes. If the local website toolchain is absent, the hook prints a
message and the documentation CI job builds the site.

On hosts with build admission, set `SKY_BAZEL_WRAPPER=build-slot` to run
Bazel through `build-slot -- bazel build //...`. A custom wrapper must
accept `--` followed by the command and arguments. Run the hook regression
with `bash tools/lefthook/pre_push_test.sh`.

## Builtins protobuf

After editing `internal/starlark/builtins/proto/builtins.proto`, regenerate
the checked-in Go source used by plain Go builds:

```bash
bash .github/scripts/builtins-proto.sh generate
bash .github/scripts/builtins-proto.sh check
```

The script downloads checksum-verified protoc 33.4 and protoc-gen-go v1.36.11
for Linux or macOS on ARM64 or x86-64. CI checks the result, ignoring only the
two generated version comments. Commit both the schema and regenerated Go file.

## Editor protocol types

`internal/protocol/protocol.go` is generated. This makes it again and changes
nothing if nobody edited it by hand:

```bash
just generate-protocol
```

It runs [lspls](https://github.com/albertocavalcante/lspls) on a pinned version of the
protocol, then `gen_unions.go` for the union types. Both versions are in the
`justfile`; lspls has no release that gives this file, so it is pinned by commit.

- To add a type, name it: `just generate-protocol CodeLens`. Types that it needs
  come along.
- For another protocol version, change `lsp_ref` and run it.

CI runs only `gen_unions.go`, because lspls needs the network.

## Versioning

Two release candidates are tagged: `v0.1.0-rc.0` and `v0.1.0-rc.1`. Other
builds are identified by immutable commit metadata:

```text
v0.0.0-YYYYMMDDHHMMSS-<commit12>
```

`go install` by module path with a version suffix does not work, because
`go.mod` has a `replace` directive. For a reproducible build, check out the
commit and build it:

```bash
git clone https://github.com/albertocavalcante/sky.git
cd sky
git checkout <commit-sha>
go build -o bin/ ./cmd/...
```

The build needs read access to the private CST modules listed in `go.mod`.

## Local Review Flow

- Keep changes focused.
- Add or update tests for behavior changes.
- Update docs when user-facing behavior changes.
- Do not commit generated binaries or local build outputs.

Work on a branch and open a pull request. `main` is protected and changes land
through PRs. See `.agent/rules/pull-requests.md` for the definition of done and
`.agent/rules/git-workflow.md` for branch and commit rules.

```bash
git switch main
git pull origin main
git switch -c fix/example
# make focused changes, with a regression test that fails first
go test -race ./...
git diff --check
git diff
git add path/to/file.go path/to/test.go
git commit -m "fix(scope): describe change"
```

Review the diff before staging. Stage files explicitly. Keep PRs small and
focused; they are squash-merged.

## Snapshot builds

Run the Snapshot workflow from protected `main`. Leave `ref` as `main` to build
the commit captured by that workflow event, or enter a full lowercase commit SHA
from that commit's first-parent history. Branch names, tags, SHA expressions and
other commits, including ones that entered `main` only through a merge commit's
second parent, are refused before authentication or builds. The selection is
checked against the full history of the captured commit; the check refuses to
run on a shallow clone.

This guarantees that the selected commit was merged to `main`'s first-parent
line, not that it was reviewed: the `main` ruleset requires a pull request but
no approvals, administrators can bypass it, and rebase merges put every commit
of a pull request on that line.

The build job loads the auth and Go setup actions from the workflow's own
commit, checked out to `.trusted/`, and checks the selected commit out into
`src/` as sources only, so the selected commit cannot supply action code. The
two trees are siblings, workspaces are off (`GOWORK=off`), and the build stops
unless Go uses `src/go.mod`. Builds run on GitHub-hosted runners with the Go
build and module caches in a private scratch directory that is deleted
afterwards. Binaries and checksums are written to that scratch directory too,
outside `src/`, so only files the build produced are uploaded.

These checks decide what the Snapshot workflow on `main` builds with
credentials. They do not decide which sky workflows can obtain credentials; the
octo-sts trust policies in the private module repositories do.

Every platform build and its summary use the same validated commit and version.
Snapshot builds fetch private modules with short-lived authentication into a
fresh module cache; they do not depend on a previous runner's cached sources.
Artifacts include per-platform checksums. Cross-compilation does not establish
native test coverage for each target platform.
