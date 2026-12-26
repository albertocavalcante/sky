# AGENTS.md

Sky - Go monorepo for Starlark tooling.

## Setup (Run Once After Clone)

```bash
just setup     # Install git hooks (lefthook) and verify tools
```

## Commands

Prefer `just` (modern command runner). `make` also works for compatibility.

```bash
# Using just (preferred)
just setup     # ONE-TIME: Install git hooks
just build     # Build all CLI tools
just test      # Run all tests
just lint      # Run linter (nogo via bazel)
just format    # Format all Go files
just gazelle   # Update BUILD.bazel files
just tidy      # Tidy go modules
just check     # Run format + lint + test (CI)
just tool X    # Build specific tool (e.g., just tool skylint)
just run X     # Run specific tool (e.g., just run skylint -- --help)
just           # Show all available recipes

# Using make (legacy, still works)
make build   # Build all tools
make test    # Run tests
make lint    # Run Bazel build (nogo)
make format  # Run gofmt
make gazelle # Generate/update BUILD.bazel files
```

## Rules (ALWAYS APPLY)

1. Git: `git branch --show-current` before commit. `git add <file>` explicitly, never `git add .`.
2. Formatting: run `just format` (Go) and `just format-sh` (shell) before commit.
3. Lint: run `just lint` (Go) and `just lint-sh` (shell) before commit.
4. Bug fixes: write the failing regression test first and confirm it fails.
5. Never edit generated code by hand; change the generator and regenerate.
6. Push your branch and open the PR without asking when the work is in scope; merge under the review tiers in `.agent/rules/pull-requests.md`. Never `git push --force`.

## Keep the Starlark core independent of applications

Sky's reusable language features follow the core Starlark specification.
A new host application should be able to reuse them without changing a
shared LSP handler.

- Keep scope resolution, positions, protocol handling and rendering generic.
  Do not branch on an application name, file convention or concrete provider
  in shared feature code.
- Classify files at the boundary. Keep host rules, labels, signatures and
  documentation in dialect data or adapters. Compose the bundled providers
  under `internal/starlark/dialects`. Return language metadata and let the
  LSP render it. Prefer existing contracts over new extension machinery.
- Preserve plain Starlark and custom provider behavior. Check a dialect case,
  an unrelated dialect and a plain file. Test new capabilities with a small
  synthetic provider. Verify that a hover change does not silently change
  completion or signature help.

Existing host-specific logic in shared code is migration work, not a pattern
for new features. Move it in focused changes with behavior tests.

## Put name lookup in one place

`github.com/albertocavalcante/starlark-hir-go`, a semantic model on top of
`starlark-cst-go`, says what a name refers to. Semantic highlighting uses it, with the names
of the host from `internal/starlark/hirhost`. `skyls` still has two older pieces of code for
this: `lexicalScan` in `internal/lsp` and `Scope` in `internal/types`. Fix bugs in them, but
do not extend them and do not add another one. The library will replace them.
[#674](https://github.com/albertocavalcante/sky/issues/674) has the plan. Read it before you
work on scopes, definitions, references, rename, completion or highlighting.

The library is private, like the other CST libraries. Use it for another feature only as a
step of #674. If the library cannot answer what your task needs, write on #674 what is
missing and tell the owner, instead of a local copy.

`skycheck` uses `go.starlark.net/resolve`, the resolver of the Go interpreter, and stays
on it.

What you need to answer the question decides where the code goes:

| You need                         | Layer                                                                                         |
| -------------------------------- | --------------------------------------------------------------------------------------------- |
| only the text of this construct  | Syntax tree, `starlark-cst-go`                                                                |
| the other names in this file     | Semantic model, `starlark-hir-go`                                                             |
| what Bazel, Buck2 or a host adds | Dialect data, `internal/starlark/dialects`                                                    |
| another file                     | Workspace: `internal/lsp/workspace.go` and `links.go`; labels in `internal/starlark/resolver` |
| an opinion                       | Lint rule, `internal/starlark/linter`                                                         |

The text of a name does not say what it refers to: `cc_library` can be Bazel's rule, a
function of this file or a loaded symbol.

## Say what is in the Starlark spec and what is an extension

The spec decides what Starlark is:
[`spec.md` in bazelbuild/starlark](https://github.com/bazelbuild/starlark/blob/master/spec.md).
An implementation (Go, Java, Rust) does not, and a proposal is not the spec
until it is merged. Sky may read more, so that one tool works for Bazel,
Buck2 and Tilt.

- Look a feature up in `spec.md` before you call it Starlark. Do not go by
  memory or by what an interpreter accepts. The table in
  [`implementations.mdx`](docs/website/src/content/docs/starlark/implementations.mdx)
  has the common cases and the date they were read.
- Say "valid Starlark" or "standard Starlark" only of what the spec has.
  Otherwise name who accepts it: "starlark-go accepts tabs for indentation".
- Mark an extension where the code reads it, in the name or the doc comment:
  its status (proposed, or only in an implementation), who has it, and a link.

  ```go
  // parseFString reads an f-string. Extension, not in the Starlark spec:
  // proposed in bazelbuild/starlark#365; starlark-rust has it by option.
  ```

- For plain Starlark, an extension is off by default. A dialect or an option
  turns it on. The one exception is what starlark-go always accepts and has
  no option for, such as tabs for indentation: Go hosts must work without
  settings. It is still an extension, so mark it as one. Some code does not
  follow this yet; see
  [#505](https://github.com/albertocavalcante/sky/issues/505).
- In messages, "not in the Starlark spec" and "Bazel does not support this"
  are different statements. Use the one that is true.

## Check every fact in the docs

Each fact in the docs about Starlark, an implementation or a host needs a
primary source or a run.

- A primary source is the spec, source code at a fixed commit or tag, or
  official documentation. Link it beside the fact if a reader could doubt it.
  Memory, blogs and other pages of these docs are not sources.
- For a run, say the version and the options. Code samples must run, or say
  why they do not. A sample that needs an extension says so.
- "Option" is half a fact: also say the default.
- An empty search, a 404 or a failed download is not evidence that something
  does not exist.
- Say what is not verified, or leave it out. Give no number without its source.

## Show changed output on the sample projects

`internal/samples` has small invented projects and the recorded output of skyfmt,
skycheck and skylint for them. Its test fails when the output changes.

- Run `just record-samples` after a change of output that you want, also after an
  update of buildtools. Never record only to make the test pass.
- Read the whole diff before you commit it. A recorded output says what Sky does,
  not that it is right.
- The PR explains each kind of change in the diff, not each line.
- Output that is known to be wrong has the number of its issue in a comment beside
  the code. Remove the comment with the fix.
- Keep it small: add lines to a file before you add a file, and a file only for
  something that no other file shows. All code is invented.
- Rules, edge cases and invariants still need their own tests.

## File upstream bugs here

When a bug comes from something Sky builds on, such as buildtools (buildifier) or
starlark-go, file an issue in this repository with the label `upstream`, also when
Sky works around it.

- Say that it is an upstream bug, and whether that is sure or only likely.
- Give the input, the command and the real output of the original tool, with its
  version. Without that repro it is not an upstream bug yet.
- Say why the output is wrong, with a primary source, where the cause is, and what
  Sky does today.
- Search first: here, and in the upstream tracker. One issue for each bug. Name an
  upstream issue only in backticks, so that GitHub posts no reference there.
- Do not report anything upstream without the owner. Do not file crashes or hangs
  of an interpreter in public; tell the owner.

## READ BEFORE ACTING

| IF task involves...           | THEN read                       |
| ----------------------------- | ------------------------------- |
| Creating branch, committing   | `.agent/rules/git-workflow.md`  |
| Opening or updating a PR      | `.agent/rules/pull-requests.md` |
| Writing tests, naming, style  | `.agent/rules/code-quality.md`  |
| Addressing PR review feedback | `.agent/workflows/review.md`    |

## Repository Layout

| Path        | Purpose                        |
| ----------- | ------------------------------ |
| `cmd/`      | CLI entrypoints for tools      |
| `internal/` | Shared, non-public Go packages |
| `docs/`     | Website, guides and archive    |

## Helper Files

| Path            | Contains        |
| --------------- | --------------- |
| `.agent/rules/` | Permanent rules |
