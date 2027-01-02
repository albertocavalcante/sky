# Sky

> [!WARNING]
> Sky is **pre-release**. Commands, flags and output can still change.

[![CI](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml/badge.svg)](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

**Sky is a toolkit for the [Starlark](https://starlark-lang.org/) language.**

Check a script, test a library or step through a function in your editor.
Start with a single `.star` file. No build system is required.

**Starlark comes first.** Bazel and Buck2 are two of the applications that
[embed Starlark](https://github.com/bazelbuild/starlark/blob/master/spec.md).
Each application, or _host_, decides which extra functions are available and
how to find modules. If you embed Starlark in your own application, you can
[teach Sky its names](#what-your-application-adds) too.

[Install](#install) · [Test a helper](#test-an-image-tag-helper) · [Work in your editor](#work-in-your-editor) · [Find callers in Bazel](#find-callers-before-a-rename) · [All tools](#which-tool-do-i-need)

## Install

On macOS or Linux with [Homebrew](https://brew.sh/), install Sky and try a Starlark expression.

```bash
brew install albertocavalcante/tap/sky
sky repl -e '[x * x for x in range(5)]'
```

Expect `[0, 1, 4, 9, 16]`. All the terminal examples below use `sky`.
Homebrew also includes the [standalone tools](#which-tool-do-i-need) for VS Code.

**Windows or no Homebrew?** [Download Sky for your computer](https://albertocavalcante.github.io/sky/getting-started/installation/#release-binaries)
and [add it to your PATH](https://albertocavalcante.github.io/sky/getting-started/installation/#keep-sky-on-path).
The bundle includes every command in one executable. Neither method requires Go.

[Building from source](https://albertocavalcante.github.io/sky/getting-started/installation/#build-from-source)
requires access to private modules for some tools.

## Catch a typo in an error message

This helper builds a container image name. If the repository name is
empty, a typo in the error path hides the message you meant to show.

```starlark
# image.star
def image_ref(repo, tag = "latest"):
    """Returns the full name of an image."""
    if not repo:
        fail("no repository for tag %s" % tga)
    return "%s:%s" % (repo, tag)
```

Save the helper as `image.star`. Run [`sky check`](https://albertocavalcante.github.io/sky/tools/skycheck/)
in the same folder to catch undefined names without running the function.

```bash
sky check image.star
```

```text
image.star:5:43: error: undefined: tga [undefined]

Found 1 error(s) and 0 warning(s) in 1 file(s)
```

The check exits with code 1. Change `tga` to `tag` on line 5 and run it again.
You should see `Checked 1 file(s), no issues found`.

## Test an image tag helper

Use the [helper above](#catch-a-typo-in-an-error-message) with `tag` on line 5.
To try one input, preload the file in
[`sky repl`](https://albertocavalcante.github.io/sky/tools/skyrepl/).
For an interactive prompt, omit `-e` and the expression that follows it.

```bash
sky repl -preload image.star -e "image_ref('team/api', 'v2')"
```

This prints `"team/api:v2"`. Keep the single quotes around the two strings
so Windows PowerShell 5.1 passes them through to Starlark.

To catch a change to the default, save a test beside the helper.
[`sky test`](https://albertocavalcante.github.io/sky/tools/skytest/) discovers
the test by its `test_` prefix.

```starlark
# image_test.star
load("image.star", "image_ref")

def test_default_tag():
    assert.eq(image_ref("team/api"), "team/api:latest")
```

Run the test and print its coverage report.

```bash
sky test -v -coverage -coverprofile cov.json .
sky cov cov.json
```

```text
FILE  image_test.star
PASS  test_default_tag
skytest: coverage written to cov.json

Results: 1 passed, 0 failed, 1 total in 1 file(s)

Coverage Report
===============

Total: 85.7% (6/7 lines)
```

Add `-v` after `cov` to see what the passing test missed. It skipped
line 5, the `fail` call in `image.star`.

| File              | Lines covered |  Coverage |
| ----------------- | ------------: | --------: |
| `image.star`      |           3/4 |       75% |
| `image_test.star` |           3/3 |      100% |
| **Total**         |       **6/7** | **85.7%** |

To see the missed line in your browser, follow the
[HTML report example](https://albertocavalcante.github.io/sky/coverage/getting-started/#open-the-report-in-a-browser).
Add `-coverage-source` to the test command to see the code in the report.

An [80% CI threshold](#report-test-results-in-ci) passes because the test
file counts too. To check the error message, append this test to
`image_test.star` and rerun the two coverage commands above.

```starlark
def test_empty_repo():
    assert.fails(lambda: image_ref(""), "no repository for tag latest")
```

Both tests pass. [`sky cov`](https://albertocavalcante.github.io/sky/tools/skycov/)
now reports `100.0% (9/9 lines)`, including the test file. That measures lines
executed. Neither test checks an explicit tag like `v2`.

To rerun tests while editing, use `sky test --watch .`. Use [fixtures](https://albertocavalcante.github.io/sky/tools/skytest/#fixtures) to
share setup, parameterized tests for a matrix of versions, and snapshots for
large expected outputs. Mocks can record calls to a dependency.

## What your application adds

Suppose your deployment tool gives scripts a `deploy` function. Save this
as `app.star` beside the corrected helper.

```starlark
# app.star
load("image.star", "image_ref")

deploy(image_ref("team/api"))
```

By default, `sky check` treats this `.star` file as plain Starlark. The
`load` statement introduces `image_ref`, but nothing in the file defines `deploy`.
Describe that function in a [dialect file](https://albertocavalcante.github.io/sky/reference/dialect-files/)
called `deploy.pyi`.

```python
# deploy.pyi
dialect(name = "deploy")

def deploy(image: str): ...
```

Run the check without the dialect file first.

```bash
sky check app.star
```

```text
app.star:4:1: error: undefined: deploy [undefined]

Found 1 error(s) and 0 warning(s) in 1 file(s)
```

Now tell Sky about `deploy`.

```bash
sky check --dialect=./deploy.pyi app.star
```

You should see `Checked 1 file(s), no issues found`.
Change `deploy` to `deply` in `app.star` and rerun the second command.
Sky suggests `deploy`. The dialect file tells Sky which names to expect.
Only your application can perform the deployment.

See the [Tilt and Copybara descriptions](dialects/) for larger examples.
For Bazel and Buck2, Sky already knows about project files. A `.bzl` file
can belong to either host. Sky looks for markers such as `.buckconfig`,
or you can select one explicitly with `sky check --dialect=buck2 file.bzl`.

## Work in your editor

The [VS Code extension](editors/code/README.md#installation) (preview) needs
three standalone executables for this example. Homebrew includes `skyls`,
`skytest` and `skydap`. If you downloaded the single `sky` executable, get the
[separate tools](https://albertocavalcante.github.io/sky/getting-started/installation/#separate-tools)
and put them on `PATH` or set their paths in VS Code.

Install the extension and open the folder with [the two tests](#test-an-image-tag-helper) in a trusted workspace.

1. In `image_test.star`, click the play button in the gutter beside `test_default_tag` to run just that test.
2. In `image.star`, set a breakpoint on [the `return` statement at line 6](docs/images/sky-debug.png). Back in `image_test.star`, right-click the gutter icon and choose **Debug Test**, which starts the [debugger](https://albertocavalcante.github.io/sky/tools/skydap/).
3. Look under **Locals**. The caller passed only `"team/api"`, so `tag` has its default value, `"latest"`.

<picture>
  <source media="(max-width: 600px)" srcset="docs/images/sky-locals.png">
  <img src="docs/images/sky-debug.png" alt="VS Code paused in image_ref on line 6, with test_default_tag in the call stack and tag set to latest">
</picture>

The screenshots show the [VS Code example](editors/code/README.md#debug-a-test),
which calls the same helper in `image.bzl` and uses module docstrings.

[Sky’s language server](https://albertocavalcante.github.io/sky/lsp/) provides completion, hover,
signature help, diagnostics, formatting, references and rename. Try completing
a name inside `load()`, then jump to its definition. In Buck2 you can follow
labels across local cells.

Sky debugs scripts in its own interpreter. To debug a live build, use
`sky dap --attach-buck2` for Buck2 or [Bazel for VS Code](https://github.com/bazel-contrib/vscode-bazel) for Bazel.

## Find callers before a rename

In a Bazel project, which callers will break if you rename `image_tag` to `image_ref`?
Try it in a **new directory**. Create empty
`MODULE.bazel`, `lib/BUILD` and `app/BUILD` files, then add these two files.

```starlark
# lib/image.bzl
def image_tag(repo):
    return repo + ":latest"
```

Save the caller as `app/defs.bzl`.

```starlark
load("//lib:image.bzl", "image_tag")
REF = image_tag("team/api")
```

From the directory containing `MODULE.bazel`, use
[`sky query`](https://albertocavalcante.github.io/sky/tools/skyquery/) to find importers.

```bash
sky query 'loadedby("//lib:image.bzl")'
```

The result is `app/defs.bzl`. Now find calls to `image_tag` across the project.

```bash
sky query --output=location 'calls(image_tag, //...)'
```

```text
app/defs.bzl:2: image_tag
```

<details>
<summary>Follow aliases and indirect loads in a larger project</summary>

`calls` matches the written name. It can miss aliases or find unrelated functions.
If `facade/exports.bzl` re-exports the helper as `make`, follow that file’s
importers and search for the name they use.

```bash
sky query 'loadedby("//facade:exports.bzl")'
sky query --output=location 'calls(make, //app/...)'
```

For the other direction, `sky query 'allloads(//app/...)'` lists what
`app` loads directly or indirectly.

</details>

### Check for broken imports after the rename

> [!IMPORTANT]
> Use the latest [release](https://github.com/albertocavalcante/sky/releases).
> Older ones can report a clean file even with this broken import.
> Only local Bazel files get this check. Buck2 files skip it.

Run `sky check .` and confirm all five files pass. Rename `image_tag` to
`image_ref` in **`lib/image.bzl` only**. Check the caller again.

```bash
sky check app/defs.bzl
```

```text
app/defs.bzl:1:26: error: file "//lib:image.bzl" does not export symbol "image_tag" (did you mean "image_ref"?) [load-missing-symbol]

Found 1 error(s) and 0 warning(s) in 1 file(s)
```

In `app/defs.bzl`, change both occurrences of `image_tag` to `image_ref` and run `sky check .`.
All five files should pass again.

Sky checks local Bazel loads for missing files, package boundaries,
visibility and cycles. It also catches some Bzlmod mistakes, such as using a
module’s original name after assigning a different `repo_name`. It does
not fetch external repositories to verify their exports.

## Which tool do I need?

Start with the `sky` bundle. It runs every command in the table.

**Only need one command?** Each tool also ships as a smaller standalone
executable. For example, if a CI job only checks Starlark files, copy just
`skycheck` from the [`sky-tools` archive](https://albertocavalcante.github.io/sky/getting-started/installation/#separate-tools)
into the image. It runs the same checks as `sky check`.

| Task                                                                    | Command     | Standalone |
| ----------------------------------------------------------------------- | ----------- | ---------- |
| [Catch undefined names](#catch-a-typo-in-an-error-message)              | `sky check` | `skycheck` |
| [Test a helper](#test-an-image-tag-helper)                              | `sky test`  | `skytest`  |
| [Find untested lines](#test-an-image-tag-helper)                        | `sky cov`   | `skycov`   |
| [Try an expression](#test-an-image-tag-helper)                          | `sky repl`  | `skyrepl`  |
| [Follow definitions and get completions](#work-in-your-editor)          | `sky ls`    | `skyls`    |
| [Step through a script or test](#work-in-your-editor)                   | `sky dap`   | `skydap`   |
| [Preview lint fixes](#review-a-patch)                                   | `sky lint`  | `skylint`  |
| [Check formatting](#review-a-patch)                                     | `sky fmt`   | `skyfmt`   |
| [Generate library docs](#document-a-library)                            | `sky doc`   | `skydoc`   |
| [Report failures and enforce coverage](#report-test-results-in-ci)      | `sky ci`    | `sky-ci`   |
| [Find callers and importers](#find-callers-before-a-rename)             | `sky query` | `skyquery` |
| [Check local Bazel imports](#check-for-broken-imports-after-the-rename) | `sky check` | `skycheck` |

### Try features on main

A snapshot has changes that are not in a release yet.
[Sign in to GitHub](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/download-workflow-artifacts),
open a successful [Snapshot run](https://github.com/albertocavalcante/sky/actions/workflows/release.yml)
on `main` and download the artifact for your platform.
Sky’s [snapshot artifacts](.github/workflows/release.yml) expire after 30 days.

Extract the archive and verify its checksums before installing. On macOS and
Linux, `install -m 0755` also makes the file executable. For example, on
Apple silicon, run these commands in the extracted directory.

```bash
shasum -a 256 -c checksums-darwin-arm64.txt &&
  mkdir -p "$HOME/.local/bin" &&
  install -m 0755 sky_full-darwin-arm64 "$HOME/.local/bin/sky"
```

Put `$HOME/.local/bin` on your `PATH`. Choose `sky_full-<os>-<arch>` for the
bundle. The snapshot’s `sky-<os>-<arch>` is only a launcher for the standalone
tools. On Windows, keep `.exe`.

## Working alongside Bazel tools

The full bundle can preview removal of a dependency from a `java_library`.
From the repository root, pick one unconditional list or one `select` arm.

```sh
sky edit remove deps --target //app:lib --label :util --direct
sky edit remove deps --target //app:lib --label :util --branch :linux --output=json
```

The preview leaves files untouched. You decide whether a dependency is unused.
An absent member succeeds unless you pass `--require-match`. Ambiguous or
protected edits exit 3. Use `--check` to exit 2 when a change is available.
`--stdin` uses the supplied BUILD contents while still checking package
ownership in `--workspace`. JSON edits use zero-based byte offsets with an
exclusive end. Check the input digest before using those offsets.

You can keep using Buildifier to format a `.bzl` file and use Sky to test
what a function in it returns. Sky’s [host stubs](examples/skytest-bazel/)
can stand in for names like `rule` in a test. To check which actions a rule
registers, run it in Bazel. [Sky’s interpreter can behave differently](https://github.com/albertocavalcante/sky/issues/500).

| If you need…                                             | Use                                                                                                                       |
| -------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| A target browser and build commands in VS Code           | [Bazel for VS Code](https://github.com/bazel-contrib/vscode-bazel)                                                        |
| Exact Buildifier formatting or Bazel lint alone          | [Buildifier](https://github.com/bazel-contrib/buildtools/tree/main/buildifier)                                            |
| Scripted changes to many BUILD targets                   | [Buildozer](https://github.com/bazel-contrib/buildtools/tree/main/buildozer)                                              |
| Bazel type inference across files                        | [starpls](https://github.com/withered-magic/starpls)                                                                      |
| Dependencies between targets after macros run            | [`bazel query`](https://bazel.build/query/language)                                                                       |
| Tests of a rule’s actions and providers                  | [rules_testing](https://github.com/bazelbuild/rules_testing) or [Bazel analysis tests](https://bazel.build/rules/testing) |
| Reference docs for Bazel rules, attributes and providers | [Stardoc](https://github.com/bazelbuild/stardoc)                                                                          |

## Review a patch

- **[`sky lint`](https://albertocavalcante.github.io/sky/tools/skylint/)** applies
  Buildifier warnings for Bazel files and a smaller set for other dialects.
  After the typo fix, `sky lint image.star` still warns about
  the missing module docstring. The existing docstring describes the function.
  Preview available fixes with `sky lint --fix --diff image.star`. This warning
  needs a description from you.
- **[`sky fmt`](https://albertocavalcante.github.io/sky/tools/skyfmt/)** prints
  formatted code by default. Use `sky fmt -d image.star` for a diff, `-w` to write
  or `--check` in CI. The default uses Buildtools. Try `-engine=compare` to
  compare it with Sky’s experimental formatter without writing changes.
  Projects that require exact Buildifier output should check the
  [formatting differences](https://albertocavalcante.github.io/sky/tools/skyfmt/#compatibility-with-buildifier).

Both `sky check` and `sky lint` support JSON and SARIF reports for automation.
`sky check` finds code that will fail. `sky lint` finds code that could be better,
and can fix some of it. They
[overlap on unused names](https://albertocavalcante.github.io/sky/tools/overview/#skycheck-or-skylint).

## Document a library

**[`sky doc`](https://albertocavalcante.github.io/sky/tools/skydoc/)** reads one
file at a time. Run `sky doc image.star` for Markdown with the function signature,
default tag and docstring, or use `sky doc -format json image.star` for a custom site.

## Report test results in CI

**[`sky ci`](https://albertocavalcante.github.io/sky/tools/sky-ci/)** turns
test results into annotations and summaries. To enforce a line coverage
threshold, run this in Bash beside [`image_test.star`](#test-an-image-tag-helper).

```bash
set -o pipefail
sky test -json -coverage -coverprofile cov.json . |
  sky ci -coverage-file cov.json -coverage-threshold 90
```

The [coverage breakdown](#test-an-image-tag-helper) includes the tests.
With just the first test, 85.7% fails the 90% threshold. With both tests,
all nine lines run and the check passes.

`pipefail` keeps a failure in either command visible. To emit GitHub annotations
directly, use `sky test -github .`. For JUnit XML, use `sky test -junit .`. See the
[Sky test action](sky-action/README.md).

## Further reading

- [Tool guides](https://albertocavalcante.github.io/sky/tools/overview/) and [project configuration](https://albertocavalcante.github.io/sky/reference/config-schema/)
- [Native and WebAssembly plugins](https://albertocavalcante.github.io/sky/plugins/) for adding a command such as a team-specific policy check. Native plugins run with your user permissions.
- [Troubleshooting](https://albertocavalcante.github.io/sky/getting-started/troubleshooting/), [contributing](CONTRIBUTING.md) and [reporting a security issue](SECURITY.md)

If Sky reports a surprising result, [open an issue](https://github.com/albertocavalcante/sky/issues/new)
with the command, version, expected result and smallest example you can share.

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

Thanks also to the people behind stardbg, starlark-rust, Aspect CLI,
Buildozer, Tilt’s starlark-lsp, JetBrains’ Hirschgarten and Stack Build’s
Bazel extension. [See how these projects use Starlark](docs/starlark-community.md)
to extend a CLI, debug builds or support other editors.

Licensed under [Apache 2.0](LICENSE).
