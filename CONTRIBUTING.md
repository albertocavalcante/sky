# Contributing

Keep patches small, with clear behavior. Project rules are in
[AGENTS.md](AGENTS.md).

## What builds without private access

`go.mod` requires seven **private** modules: `bazel-cst-go`, `buck2-cst-go`,
`cst-go`, `starlark-cst-go`, `starlark-format-go`, `starlark-hir-go` and
`starlark-refactor-go`. Without read access to them:

| Works                                                   | Fails                                                                |
| ------------------------------------------------------- | -------------------------------------------------------------------- |
| Build `sky` (without `sky_full`)                        | Build `skycheck`, `skydoc`, `skyfmt`, `skylint`, `skyls`, `skyquery` |
| Build and test `skytest`, `sky-ci`, `skycov`, `skyrepl` | Test `./cmd/sky`                                                     |
| Test packages that do not import those modules          | `go mod download`, `go build ./...`, `go test ./...`                 |

For example:

```bash
go build -o bin/ ./cmd/sky ./cmd/skytest
go test ./internal/cmd/skytest ./internal/starlark/tester ./internal/plugins
```

The website and the VS Code extension are separate projects and do not use these
modules. The Git hooks run module-wide Go commands, so they fail without access, even
for some changes outside Go. Do not run `just setup` in that case.

**Pull requests from forks:** GitHub does not give them the credentials for the
private modules. The jobs that need the modules fail or are skipped. Shell lint,
the website build and the VS Code extension checks do not need them. A
maintainer has to verify the rest. A first-time contributor's workflows also
wait for a maintainer's approval.

## Setup

| Tool                  | Version                                                 |
| --------------------- | ------------------------------------------------------- |
| Go                    | See `go.mod`                                            |
| Bazel                 | See `.bazelversion`                                     |
| `just`                | Recent                                                  |
| ShellCheck, `shfmt`   | CI uses 0.11.0 and 3.14.1                               |
| Website: Bun, Node    | Bun 1.5.0, Node in `docs/website/.node-version`         |
| Extension: Node, pnpm | See `editors/code/.node-version` and its `package.json` |

```bash
just setup   # install the Git hooks
just         # list all recipes
```

## Before a pull request

For a bug fix, write the regression test first and see it fail. Then run:

```bash
just format && just format-sh
just gazelle           # update BUILD.bazel files
go vet ./...
go test -race ./...
just lint && just lint-sh
just test              # Bazel; catches fixtures that go test misses
git diff --check
```

Without private access, run the formatters, `just lint-sh` and the tests of the
packages you changed.

CI also runs golangci-lint (`.golangci.toml`), checks that module files and
generated files are current, and compares the size and linked modules of each
binary with their budget
(`just size-check`, see [docs/binary-size.md](docs/binary-size.md)).

The hooks only run quick checks of what you changed. Committing checks formatting,
shell scripts and `go.mod`. Pushing runs `go test`, without the race detector, for
the changed packages and those that import them, or for all after a change of
`go.mod`, `dialects/` or `examples/`. It also runs the website checks for
`docs/website/` and the hook tests for hook changes.

CI runs all tests with the race detector and with Bazel. Wait for it before a
merge: `main` does not require it. `just verify` runs the race and Bazel checks on
your machine. On a host that queues heavy
builds, set `SKY_HOOK_WRAPPER=build-slot`. A wrapper must accept `--` followed by
the command.

## Branches, review and merging

- Work on a `<type>/<short-description>` branch and open a pull request. `main`
  is protected.
- Use [Conventional Commits](https://www.conventionalcommits.org/), for example
  `fix(skylint): handle empty files`. Stage files by name.
- Fill in the pull request template. Say what you could not run.
- Every change is reviewed. Higher-risk paths (`.agent/review-tiers.json`) and
  large diffs are reviewed before merge. Others may be reviewed after. See
  [the pull request rules](.agent/rules/pull-requests.md).
- Pull requests are squash-merged. A maintainer merges contributions from
  outside.

## Documentation

| Path            | Content                                                                           |
| --------------- | --------------------------------------------------------------------------------- |
| `docs/website/` | The [published site](https://albertocavalcante.github.io/sky/). User docs go here |
| `docs/*.md`     | Maintainer notes: Bazel, releases, analyzers, binary size                         |
| `docs/archive/` | Old material                                                                      |
| `editors/code/` | VS Code extension, with its own `README.md` and `AGENTS.md`                       |
| `SECURITY.md`   | Reporting vulnerabilities, and what Sky runs                                      |

Update the docs and help text when behavior that users see changes. To check the
website:

```bash
cd docs/website
bun install --frozen-lockfile
bun run check && bun run build
```

## Generated files

Do not edit them by hand. Do not commit binaries or build output.

| After you change                                  | Run                                                              |
| ------------------------------------------------- | ---------------------------------------------------------------- |
| `internal/starlark/builtins/proto/builtins.proto` | `bash .github/scripts/builtins-proto.sh generate`, then `check`  |
| Editor protocol types                             | `just generate-protocol` (needs the network)                     |
| Command flags or help                             | `go run ./tools/generate-reference`, then the same with `-check` |
| Output of `skyfmt`, `skycheck` or `skylint`       | `just record-samples`, then read the whole diff                  |

The protobuf script downloads pinned, checksum-verified tools. The protocol
generator is [lspls](https://github.com/albertocavalcante/lspls), pinned by
commit in the `justfile`. `just generate-protocol CodeLens` adds a type and the
types it needs. CI does not run lspls, so it does not notice every stale
protocol type. For another protocol version, change `lsp_ref` there.

## Versions and releases

`go install <module>@<version>` does not work, because `go.mod` has a `replace`
directive. Build from a checkout. Releases and snapshot builds are described in
[docs/RELEASES.md](docs/RELEASES.md).
