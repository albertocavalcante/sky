# CLI documentation smoke test

Run `bash tools/docs-smoke/smoke.sh` from any directory. It builds the
exercised binaries in one Go invocation, copies the quick-start Starlark
fixtures directly from their fenced blocks, and runs selected command lines
checked against their source pages. It uses a private temporary workspace and
removes it on exit. Private module dependencies must already be accessible.

The gate covers the README example, whose files it runs and whose main output lines it compares; the
`sky` wrapper and standalone examples; quick-start
formatting, linting, and prelude tests; representative query definitions,
loads, calls and filtering; Markdown and JSON documentation; expression mode
in the REPL, including preload, environment and piped input; query workspace,
count and partial-parse behavior; documentation visibility and layout flags;
test selection, parallel and report options; a bounded watch rerun and SIGINT;
an LSP initialize/shutdown lifecycle and version output; all coverage report formats, demo
and a threshold failure; local marketplace search, install, execution and
removal; and standalone and wrapper test-to-CI pipelines. It checks results and exit statuses,
including a formatting failure and a failed test.

This is a selected local smoke suite, not a proof that every documentation
snippet runs. Installation, editor setup, network-dependent examples,
interactive REPL sessions, editor integration, remote plugin marketplaces and installation, external
build systems, other unselected flags and examples, and CI-provider integration
templates are not executed by this gate. The website build and
link checks are separate.
