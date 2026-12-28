# CLI documentation smoke test

From the repository root, run `bash tools/docs-smoke/smoke.sh`. You need
`go`, `jq`, `shasum` and access to the private Go dependencies.
The script builds the tools in one Go
invocation and removes its temporary workspace on exit.

The script copies Starlark examples from the README and quick start. It checks
selected command lines against the source pages and compares actual output and
exit codes with the documented results.

## README checks

- Find the typo with both `skycheck` and `sky check`, fix it and run the first test.
- Check that the uncovered line is the error path. Counting the test file
  brings overall coverage to 85.7%, enough for an 80% threshold.
- Check that the 90% threshold fails despite a passing test. Append the second
  test and verify that both tests pass with all nine lines covered.
- Locate a caller in a two-package Bazel workspace. Rename the function,
  check the missing export, fix the caller and check the workspace again.

## Other examples

The suite exercises the wrapper and standalone tools, including formatting,
lint, prelude tests, source queries, generated documentation, REPL expressions,
test selection, parallel execution, watch mode, reports and coverage formats.
It also checks language server and debugger startup and shutdown, local plugin
installation and removal, and test reporting pipelines.

Installation, editor sessions, remote marketplaces, external builds and CI
provider templates are outside the suite. Website builds and link checks run
separately.
