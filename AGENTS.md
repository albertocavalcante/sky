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
| `docs/`     | Design notes and roadmap       |

## Helper Files

| Path            | Contains        |
| --------------- | --------------- |
| `.agent/rules/` | Permanent rules |
