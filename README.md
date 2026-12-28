# Sky

[![CI](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml/badge.svg)](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

**Find callers, check local Bazel imports and test Starlark helpers without starting a build.**

Sky provides command-line tools, a language server and a debugger for
[Starlark](https://starlark-lang.org/) in Bazel, Buck2 and [other hosts](#other-starlark-dialects).

[Install](#install) · [Choose a tool](#which-tool-do-i-need) · [When to use something else](#when-to-use-something-else)

> [!NOTE]
> Sky is **pre-release**. This guide follows `main`. Commands, settings and output can change.

## Catch a typo before you build

Save this helper as `image.bzl` in an empty directory. The typo is in an
error message that only appears when the repository name is empty.

```starlark
# image.bzl
def image_ref(repo, tag = "latest"):
    """Returns the full name of an image."""
    if not repo:
        fail("no repository for tag %s" % tga)
    return "%s:%s" % (repo, tag)
```

[`skycheck`](https://albertocavalcante.github.io/sky/tools/skycheck/) finds the
undefined name without executing the function. A warning alone gives exit code 2.

```console
$ skycheck image.bzl
image.bzl:5:43: warning: undefined: tga [unknown-name]

Found 0 error(s) and 1 warning(s) in 1 file(s)
```

Change `tga` to `tag` and run `skycheck image.bzl` again. The warning disappears.
[Try the helper and test the error path](#test-an-image-tag-helper).

## Which tool do I need?

Each tool runs on its own. The bundled `sky` executable accepts the short commands below.

| Task                                               | Tool                                     | Bundle      |
| -------------------------------------------------- | ---------------------------------------- | ----------- |
| Catch undefined names and broken local Bazel loads | [`skycheck`](#before-you-rename-a-macro) | `sky check` |
| Find callers and importers before a rename         | [`skyquery`](#before-you-rename-a-macro) | `sky query` |
| Try an expression with your own helpers loaded     | [`skyrepl`](#test-an-image-tag-helper)   | `sky repl`  |
| Test helpers without a build target                | [`skytest`](#test-an-image-tag-helper)   | `sky test`  |
| Find lines the tests missed                        | [`skycov`](#test-an-image-tag-helper)    | `sky cov`   |
| Preview fixes for lint warnings                    | [`skylint`](#review-a-patch)             | `sky lint`  |
| Format files or check a diff in CI                 | [`skyfmt`](#review-a-patch)              | `sky fmt`   |
| Follow definitions and get completions             | [`skyls`](#work-in-your-editor)          | `sky ls`    |
| Step through a script or a failing test            | [`skydap`](#work-in-your-editor)         | `sky dap`   |
| Publish function signatures and docstrings         | [`skydoc`](#document-a-library)          | `sky doc`   |
| Annotate test failures and enforce coverage        | [`sky-ci`](#report-test-results-in-ci)   | `sky ci`    |

## When to use something else

Already using Buildifier? Keep it and try `skycheck` alongside it.
On the original example, `buildifier -mode=check -lint=warn image.bzl`
(Buildifier 10.2.0) flags the missing module docstring. `skycheck` catches
the undefined `tga` inside the function.

| If you need…                                             | Use                                                                                                                       |
| -------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| Exact Buildifier formatting or Bazel lint alone          | [Buildifier](https://github.com/bazel-contrib/buildtools/tree/main/buildifier)                                            |
| Scripted changes to many BUILD targets                   | [Buildozer](https://github.com/bazel-contrib/buildtools/tree/main/buildozer)                                              |
| Bazel type inference across files                        | [starpls](https://github.com/withered-magic/starpls)                                                                      |
| Dependencies between targets after macros run            | [`bazel query`](https://bazel.build/query/language)                                                                       |
| Tests of a rule’s actions and providers                  | [rules_testing](https://github.com/bazelbuild/rules_testing) or [Bazel analysis tests](https://bazel.build/rules/testing) |
| Reference docs for Bazel rules, attributes and providers | [Stardoc](https://github.com/bazelbuild/stardoc)                                                                          |

## Install

Download a [release](https://github.com/albertocavalcante/sky/releases) for
Linux, macOS or Windows. Follow the [verification and installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/).

- **Separate tools** (`sky-tools-<os>-<arch>`) match the examples and the VS Code extension’s default executable names.
- **One executable** (`sky-<os>-<arch>`) bundles the tools available in that release. Run `sky help` for the [command list](https://albertocavalcante.github.io/sky/tools/sky/).

### Try features on main

For the debugger and local Bazel load checks, use a recent [Snapshot run](https://github.com/albertocavalcante/sky/actions/workflows/release.yml)
if your release lacks them. [Sign in to GitHub](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/download-workflow-artifacts),
open a successful run on `main` and download the artifact for your platform.
Sky’s [snapshot artifacts](.github/workflows/release.yml) expire after 30 days.

Extract the archive and verify its checksums before installing. On macOS and
Linux, `install -m 0755` also makes the file executable. For example, on
Apple silicon, run these commands in the extracted directory.

```bash
shasum -a 256 -c checksums-darwin-arm64.txt &&
  mkdir -p "$HOME/.local/bin" &&
  install -m 0755 skycheck-darwin-arm64 "$HOME/.local/bin/skycheck"
```

Put `$HOME/.local/bin` on your `PATH` and repeat the install step for each
tool you need. For the bundle, install `sky_full-<os>-<arch>` as `sky`.
The snapshot’s `sky-<os>-<arch>` is only a launcher. On Windows, keep `.exe`.

<details>
<summary>Build a subset from source with Go 1.27 or later</summary>

```bash
git clone https://github.com/albertocavalcante/sky.git
cd sky
go build -o bin/ ./cmd/sky ./cmd/skytest ./cmd/skycov ./cmd/sky-ci ./cmd/skyrepl ./cmd/skydap
```

This builds a launcher that finds tools next to it or on `PATH`. The full
bundle and the other tools, including `skycheck`, require access to private
modules. Use the downloads for those. `go install …@latest` fails because
[`go.mod`](go.mod) has a `replace` directive.

</details>

## Test an image tag helper

Use the [helper above](#catch-a-typo-before-you-build) with `tag` on line 5.
To try one input, preload the file in
[`skyrepl`](https://albertocavalcante.github.io/sky/tools/skyrepl/).
Omit `-e` for an interactive prompt.

```console
$ skyrepl -preload image.bzl -e 'image_ref("team/api", "v2")'
"team/api:v2"
```

To catch a change to the default, save a test beside the helper.
[`skytest`](https://albertocavalcante.github.io/sky/tools/skytest/) discovers
the function without a `BUILD` target.

```starlark
# image_test.star
load(":image.bzl", "image_ref")

def test_default_tag():
    assert.eq(image_ref("team/api"), "team/api:latest")
```

```console
$ skytest -v -coverage -coverprofile cov.json .
FILE  image_test.star
PASS  test_default_tag
skytest: coverage written to cov.json

Results: 1 passed, 0 failed, 1 total in 1 file(s)

$ skycov cov.json
Coverage Report
===============

Total: 85.7% (6/7 lines)
```

`skycov -v cov.json` shows what the passing test missed in `image.bzl` —
line 5, the `fail` call. Append this test to `image_test.star` and rerun both
commands to check the message itself.

```starlark
def test_empty_repo():
    assert.fails(lambda: image_ref(""), "no repository for tag latest")
```

Both tests pass. [`skycov`](https://albertocavalcante.github.io/sky/tools/skycov/)
now reports `100.0% (9/9 lines)`, including the test file. That measures lines
executed. Neither test checks an explicit tag like `v2`.

For a larger suite, use `skytest --watch .` while editing. Use [fixtures](https://albertocavalcante.github.io/sky/tools/skytest/#fixtures) to
share setup, parameterized tests for a matrix of versions, and snapshots for
large expected outputs. Mocks can record calls to a dependency.

Sky uses a Go interpreter. [Host stubs](examples/skytest-bazel/) let you test
helpers in a file that calls `rule()`. They cannot tell you which actions Bazel
registers. Run the build too, since [interpreter behavior can differ](https://github.com/albertocavalcante/sky/issues/500).

## Before you rename a macro

Suppose you plan to rename `image_tag` to `image_ref` in `lib/image.bzl`.
Run [`skyquery`](https://albertocavalcante.github.io/sky/tools/skyquery/) from
the repository root.

```bash
skyquery 'loadedby("//lib:image.bzl")'             # Who imports the library?
skyquery --output=location 'calls(image_tag, //...)'
skyquery 'allloads(//app/...)'                     # What does app load, directly or indirectly?
```

`calls` matches the written name. It can miss aliases or find unrelated functions.
If `facade/exports.bzl` re-exports the helper as `make`, follow that file’s
importers and search for the name they use.

```bash
skyquery 'loadedby("//facade:exports.bzl")'
skyquery --output=location 'calls(make, //app/...)'
```

### Check for broken imports after the rename

Use a [snapshot](#try-features-on-main) for this check. Older releases can
report a clean file even when the import is broken. Cross-file load checks
apply to **local Bazel files**. Buck2 files skip this check.

To reproduce the error, start in a new directory with empty `MODULE.bazel`,
`app/BUILD` and `lib/BUILD` files. Copy the corrected helper to `lib/image.bzl`
and save this caller as `app/defs.bzl`.

```starlark
load("//lib:image.bzl", "image_tag")
REF = image_tag("team/api")
```

```console
$ skycheck app/defs.bzl
app/defs.bzl:1:26: error: file "//lib:image.bzl" does not export symbol "image_tag" (did you mean "image_ref"?) [load-missing-symbol]

Found 1 error(s) and 0 warning(s) in 1 file(s)
```

Change both occurrences of `image_tag` to `image_ref` and run `skycheck .`.
The error disappears.

Sky checks local Bazel loads for missing files, package boundaries,
visibility and cycles. It also catches some Bzlmod mistakes, such as using a
module’s original name after assigning a different `repo_name`. It does
not fetch external repositories to verify their exports.

## Review a patch

- **[`skylint`](https://albertocavalcante.github.io/sky/tools/skylint/)** applies
  Buildifier warnings for Bazel files and a smaller set for other dialects.
  After the typo fix, `skylint image.bzl` still warns about
  the missing module docstring. The existing docstring describes the function.
  Preview available fixes with `skylint --fix --diff image.bzl`. This warning
  needs a description from you.
- **[`skyfmt`](https://albertocavalcante.github.io/sky/tools/skyfmt/)** prints
  formatted code by default. Use `skyfmt -d image.bzl` for a diff, `-w` to write
  or `--check` in CI. The default uses Buildtools. Try `-engine=compare` to
  compare it with Sky’s experimental formatter without writing changes.
  Projects that require exact Buildifier output should check the
  [formatting differences](https://albertocavalcante.github.io/sky/tools/skyfmt/#compatibility-with-buildifier).

Both `skycheck` and `skylint` support JSON and SARIF reports for automation.
They overlap on unused names. Only the linter offers automatic fixes.

## Work in your editor

The [VS Code extension](editors/code/README.md) is a preview. Install the
separate tools you need on `PATH` or set their paths in your user settings.

- **[`skyls`](https://albertocavalcante.github.io/sky/lsp/)** provides completion,
  hover, signature help, diagnostics, formatting, references and rename in
  editors that support the Language Server Protocol. Try completing a symbol
  inside `load()`, then jump to its definition. In Buck2, you can follow
  labels across local cells.
- **[`skydap`](https://albertocavalcante.github.io/sky/tools/skydap/)** lets you
  step through a script or test. Use a [snapshot](#try-features-on-main) if your release lacks it.
  Set a breakpoint inside `image_ref` and choose
  **Debug Test** above `test_default_tag` to inspect `tag`. **Run Test** uses
  `skytest`. Native debugging runs in Sky’s interpreter. For a live Buck2
  daemon, use `skydap --attach-buck2`. For live Bazel debugging, use [Bazel for VS Code](https://github.com/bazel-contrib/vscode-bazel).

## Other Starlark dialects

A `.bzl` file can belong to Bazel or Buck2. Sky looks for project markers
such as `.buckconfig`. Hover over a builtin to see why Sky chose a dialect,
or use `skycheck --dialect=buck2 file.bzl` to make the choice explicit.

For Tilt, Copybara or an in-house host, a [dialect file](https://albertocavalcante.github.io/sky/reference/dialect-files/)
describes the names and signatures the host supplies. For example, copy
[`dialects/`](dialects/) into your project and put `git.destinaton()` on the
first line of `copy.bara.sky`.

```console
$ skycheck --dialect=dialects/copybara.pyi copy.bara.sky
copy.bara.sky:1:5: error: undefined: git.destinaton (did you mean git.destination?) [undefined]
```

A dialect file helps Sky check names. You still need Copybara to run a migration.

## Document a library

**[`skydoc`](https://albertocavalcante.github.io/sky/tools/skydoc/)** reads one
file at a time. Run `skydoc image.bzl` for Markdown with the function signature,
default tag and docstring, or use `skydoc -format json image.bzl` for a custom site.

## Report test results in CI

**[`sky-ci`](https://albertocavalcante.github.io/sky/tools/sky-ci/)** turns
test results into annotations and summaries. To enforce a line coverage
threshold, run this in Bash beside [`image_test.star`](#test-an-image-tag-helper).

```bash
set -o pipefail
skytest -json -coverage -coverprofile cov.json . |
  sky-ci -coverage-file cov.json -coverage-threshold 90
```

The gate counts **test files too**. With just the first test, Sky executes
3/4 lines of `image.bzl` (75%) and 3/3 lines of `image_test.star`.
The combined 6/7 (85.7%) passes an 80% gate but fails the 90% gate above.
With both tests, all nine lines run and the gate passes.

`pipefail` keeps a failure in either command visible. For GitHub annotations without `sky-ci`,
use `skytest -github .`. For JUnit XML, use `skytest -junit .`. See the
[Sky test action](sky-action/README.md).

## Further reading

- [Tool guides](https://albertocavalcante.github.io/sky/tools/overview/) and [project configuration](https://albertocavalcante.github.io/sky/reference/config-schema/)
- [Native and WebAssembly plugins](https://albertocavalcante.github.io/sky/plugins/) for adding a command such as a team-specific policy check. Native plugins run with your user permissions.
- [Troubleshooting](https://albertocavalcante.github.io/sky/getting-started/troubleshooting/), [contributing](CONTRIBUTING.md) and [reporting a security issue](SECURITY.md)

## Acknowledgements

A special thank you to [Shashank Bharadwaj](https://github.com/bshashank)
for first sparking my interest in Starlark.

Thank you to [Alan Donovan](https://github.com/adonovan) for his contributions
to Starlark’s design and implementation. His
[GothamGo 2017 talk on implementing Skylark in Go](https://www.youtube.com/watch?v=9P_YKVhncWI&t=9s)
was an important inspiration for Sky.

Thank you to [Laurent Le Brun](https://github.com/laurentlb) for helping
design Starlark and making it easier to learn. His work includes
[starlark-lang.org](https://github.com/laurentlb/starlark-lang.org),
[Try Starlark](https://github.com/laurentlb/try-starlark) for running code
in a browser and [awesome-starlark](https://github.com/laurentlb/awesome-starlark)
for discovering what people build with the language.

### What Sky uses

- Sky uses the formatting and warning libraries from
  [Bazel Buildtools](https://github.com/bazel-contrib/buildtools) that power
  [Buildifier](https://github.com/bazel-contrib/buildtools/tree/main/buildifier).
- Testing, coverage and debugging run on an
  [interpreter fork](https://github.com/albertocavalcante/starlark-go-x)
  based on [Starlark in Go](https://github.com/google/starlark-go#credits),
  written by [Alan Donovan](https://github.com/adonovan) and
  [Jay Conrod](https://github.com/jayconrod).
- [Bazel for VS Code](https://github.com/bazel-contrib/vscode-bazel) supplied
  the [Starlark grammar and starting point for Sky’s language configuration](editors/code/syntaxes/VENDOR.md).
  The grammar traces back to [MagicPython](https://github.com/MagicStack/MagicPython).
- Sky adapts descriptions of built-in functions and rules from
  [Bazel](https://github.com/bazelbuild/bazel) and
  [starpls](https://github.com/withered-magic/starpls). Sky generates its
  Language Server Protocol types from Microsoft’s
  [vscode-languageserver-node](https://github.com/microsoft/vscode-languageserver-node).

### Starlark in the community

Thanks to the teams showing what else you can do with Starlark.
Inclusion here doesn’t imply that Sky uses or integrates with a project.

<details>
<summary>Explore Starlark interpreters, command-line tools, editors and debuggers</summary>

- **Embed Starlark in Rust.** Meta’s [starlark-rust](https://github.com/meta/starlark-rust)
  powers Buck2 and lets Rust applications expose their own types and functions to Starlark.
- **Add a project command.** [Aspect CLI](https://github.com/aspect-build/aspect-cli)
  lets you define commands in AXL, its Starlark dialect. See how to
  [turn code generation into `aspect codegen`](https://albertocavalcante.github.io/sky/starlark/aspect-cli-axl/#add-a-command).
- **Edit BUILD files in bulk.** [Buildozer](https://github.com/bazel-contrib/buildtools/tree/main/buildozer)
  can add a dependency to many Bazel targets in one command.
- **Teach an editor about a host.** [Tilt’s starlark-lsp](https://github.com/tilt-dev/starlark-lsp)
  powers the Tiltfile extension for VS Code and lets hosts supply their own built-ins.
- **Follow a build in an IDE.** [JetBrains’ Hirschgarten](https://github.com/JetBrains/hirschgarten)
  brings Starlark highlighting, navigation and debugging to IntelliJ IDEA through its Bazel plugin.
  [Stack Build’s Bazel extension](https://github.com/stackb/bazel-stack-vscode)
  lets VS Code users follow Bazel labels and debug Starlark during a build.
- **Debug in a browser.** Laurent Le Brun’s [stardbg](https://github.com/laurentlb/stardbg)
  is an experimental web debugger for Starlark running in Bazel.

</details>

Licensed under [Apache 2.0](LICENSE).
