# Contributing

Keep patches small, with clear behavior.

## Design rules

- **The core is independent of applications.** Shared features (scopes,
  positions, protocol, rendering) do not branch on an application name, file
  convention or provider. Host rules live in dialect data and adapters under
  `internal/starlark/dialects`. Check a dialect case, an unrelated dialect and a
  plain file.
- **Name lookup lives in one place**, the private module `starlark-hir-go`. Fix
  bugs in `lexicalScan` (`internal/lsp`) and `Scope` (`internal/types`), but do
  not extend them or add another.
  [#674](https://github.com/albertocavalcante/sky/issues/674) has the plan.
  `skycheck` stays on `go.starlark.net/resolve`.
- **The [Starlark spec](https://github.com/bazelbuild/starlark/blob/master/spec.md)
  decides what Starlark is**, not an implementation or a proposal. Mark an
  extension in the code, with its status and a link, and keep it off for plain
  Starlark unless starlark-go always accepts it.
- **Facts in the docs need a primary source or a run**, with the version and the
  options. Say what is not verified, or leave it out.
- **Do not guess with regular expressions.** Use the lexer, the syntax tree, a
  typed error or a parser for the format. The linter refuses a new `regexp` import
  outside tests and `tools/`; `.golangci.toml` lists the files that still have one.
- **No emojis in production code.** Use plain ASCII/Unicode symbols (`✓`, `✗`,
  `-`, `!`, `->`) and ANSI color helpers that respect `NO_COLOR` and non-TTY
  output. Emojis stay allowed in test inputs that exercise Unicode or UTF-16
  handling. Enforced by `tools/lefthook/check-no-emojis.sh`.
- **Test hostile input** for anything that parses protocol, config or files.
- **Known traps:** LSP positions are UTF-16 code units
  (`internal/lsp/position.go`); file URIs are percent-encoded; handle every
  variant of a generated `Or_*` union; a directory walk must not skip a root
  that starts with `.`; a check that finds problems exits non-zero; write
  user-supplied output paths atomically.
- **Report a crash or hang of an interpreter privately**, as
  [SECURITY.md](SECURITY.md) says, not in a public issue.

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

For a bug fix, write the regression test first and see it fail. When users will
notice a change, add a line under **Unreleased** in `CHANGELOG.md`. Then run:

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
- Every change is reviewed. Large changes and higher-risk areas (transport,
  install and store code, protocol, CI, manifests) are reviewed before merge.
- Pull requests are squash-merged. A maintainer merges contributions from
  outside.

## Documentation

| Path            | Content                                                                           |
| --------------- | --------------------------------------------------------------------------------- |
| `docs/website/` | The [published site](https://albertocavalcante.github.io/sky/). User docs go here |
| `docs/*.md`     | Maintainer notes: Bazel, releases, analyzers, binary size                         |
| `editors/code/` | VS Code extension, with its own `README.md`                                       |
| `SECURITY.md`   | Reporting vulnerabilities, and what Sky runs                                      |

Update the docs and help text when behavior that users see changes. To check the
website:

```bash
cd docs/website
bun install --frozen-lockfile
bun run check && bun run build
```

### Write a guide someone can follow

Start with the result. Name the download, working folder and files the reader
needs. Carry them through the example. If the next step needs a different
tool or folder, explain the switch before the command.

- **Save** names a file and its location. **Run** introduces a command.
  **Choose** names a control exactly as it appears in the editor.
- **Check** points to something the reader can observe. Show the result next
  to the action. If success is silent, say so. For a deliberate failure,
  show how to get back to a passing result.
- Keep commands and output separate so readers can copy just the command.
  Use a diff for a small edit and a cropped screenshot to locate a control.
  Include the control name and location in text.

Before submitting, follow the guide from a clean folder with the documented
download. Check that each step works with only what the previous steps provided.

## Generated files

Do not edit them by hand. Do not commit binaries or build output.

| After you change                                  | Run                                                              |
| ------------------------------------------------- | ---------------------------------------------------------------- |
| `internal/starlark/builtins/proto/builtins.proto` | `bash .github/scripts/builtins-proto.sh generate`, then `check`  |
| Editor protocol types                             | `just generate-protocol` (needs the network)                     |
| Command flags or help                             | `go run -tags=sky_no_lint_checks ./tools/generate-reference`, then the same with `-check` |
| `tools/generate-bazel-releases/observations.json` | `go run ./tools/generate-bazel-releases`, then the same with `-check`. See its [README](tools/generate-bazel-releases/README.md) |
| Output of `skyfmt`, `skycheck`, `skylint`, `skyquery`, `skydoc` or `skyls` | `just record-samples`, read the whole diff, and explain each kind of change in the PR |

The protobuf script downloads pinned, checksum-verified tools. The protocol
generator is [lspls](https://github.com/albertocavalcante/lspls), pinned by
commit in the `justfile`. `just generate-protocol CodeLens` adds a type and the
types it needs. CI does not run lspls, so it does not notice every stale
protocol type. For another protocol version, change `lsp_ref` there.

## Versions and releases

`go install <module>@<version>` does not work, because `go.mod` has a `replace`
directive. Build from a checkout. Releases and snapshot builds are described in
[docs/RELEASES.md](docs/RELEASES.md).
