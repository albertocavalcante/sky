# Sky - Starlark for VS Code

Run a Starlark test from your editor, step into a helper loaded from another
file and inspect its arguments without starting a build.

<picture>
  <source media="(max-width: 600px)" srcset="https://raw.githubusercontent.com/albertocavalcante/sky/main/docs/images/sky-test-actions.png">
  <img src="https://raw.githubusercontent.com/albertocavalcante/sky/main/docs/images/sky-test.png" alt="Run Test and Debug Test above test_default_tag in image_test.star">
</picture>

Sky shows test actions in the gutter. The picture has the optional
[inline actions](#choose-how-to-run-tests) turned on.

**Preview.** [Sky](https://github.com/albertocavalcante/sky) may change the
extension’s commands, settings and language server without a deprecation period.

## Installation

Use VS Code 1.107.0 or later. The extension package (VSIX) includes syntax
highlighting. Install the tools for the features you need separately.

### Choose the tools

For the [example below](#debug-a-test), install `skyls`, `skytest` and `skydap`
from the `sky-tools-<os>-<arch>` archive of the latest [release](https://github.com/albertocavalcante/sky/releases).
The [installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/#separate-tools)
shows how to verify and extract it. Choose one way for the extension to find the tools.

- **Set their [absolute paths](#configuration).** This works without changing `PATH`.
- **Use `PATH`.** Put the folder with the tools on it.

| To do this                                                           | Install                    | Path setting                 |
| -------------------------------------------------------------------- | -------------------------- | ---------------------------- |
| Get completions, diagnostics, hover, go to definition and formatting | `skyls`                    | `sky-starlark.server.path`   |
| Run tests                                                            | `skytest`                  | `sky-starlark.test.path`     |
| Debug a file or test                                                 | `skydap`                   | `sky-starlark.debugger.path` |
| Attach to a live Buck2 daemon                                        | `buck2` alongside `skydap` | `sky-starlark.buck2.path`    |

For changes that are not in a release yet, use a [snapshot of main](https://github.com/albertocavalcante/sky#try-features-on-main).
Its files have a platform suffix, so rename `skyls-linux-amd64` to `skyls` if you use `PATH`.
The extension expects individual executables. It can’t use the single `sky`
bundle or a command like `sky ls` in a path setting.

### Install the extension

If you have a VSIX, choose **Extensions: Install from VSIX...** in the Command
Palette and select the file.

To build a VSIX, start at the root of a [Sky checkout](https://github.com/albertocavalcante/sky)
with Node.js 22.18 or later and pnpm. In PowerShell, Bash or Zsh, run
each command after the previous one succeeds.

```sh
cd editors/code
pnpm install --frozen-lockfile
pnpm run package --out sky-starlark.vsix
```

In VS Code, choose **Extensions: Install from VSIX...** and select
`sky-starlark.vsix` from `editors/code`.

Prefer the terminal? Check which editor owns `code` with `Get-Command code`
in PowerShell or `command -v code` in Bash or Zsh. If it points to VS Code,
run this from `editors/code`.

```sh
code --install-extension sky-starlark.vsix
```

### Configuration

By default each path setting is empty (`""`), so VS Code looks for the tool
on `PATH`. To choose a specific binary, set its absolute path in **User** or
**Remote** settings. VS Code ignores these four paths in workspace settings,
including `.vscode/settings.json`.

For example, if the tools from the Windows x64 release archive are in
`C:\Tools\Sky`, use these entries in your **User** `settings.json`. JSON
requires two backslashes for each path separator.

```json
{
  "sky-starlark.server.path": "C:\\Tools\\Sky\\skyls.exe",
  "sky-starlark.test.path": "C:\\Tools\\Sky\\skytest.exe",
  "sky-starlark.debugger.path": "C:\\Tools\\Sky\\skydap.exe"
}
```

Open a saved `.bzl` file. When the language server is ready, a check mark
appears beside **Sky - Starlark** in the status bar.

## Debug a test

Create an empty folder, open it in VS Code and trust that folder. Save
these two files side by side.

**`image.bzl`**

```starlark
"""Build image references."""
def image_ref(repo, tag = "latest"):
    """Returns the full name of an image."""
    if not repo:
        fail("no repository for tag %s" % tag)
    return "%s:%s" % (repo, tag)
```

**`image_test.star`**

```starlark
"""Test image tags and missing repository names."""
load(":image.bzl", "image_ref")

def test_default_tag():
    assert.eq(image_ref("team/api"), "team/api:latest")

def test_empty_repo():
    assert.fails(lambda: image_ref(""), "no repository for tag latest")
```

1. In `image_test.star`, click the green play button beside line 4. Look for a check mark and `PASS  test_default_tag` in **Test Results**.
2. In `image.bzl`, click the gutter beside `return` on line 6 to set a breakpoint.
3. Back in `image_test.star`, right-click the gutter icon beside line 4 and choose **Debug Test**. [VS Code pauses on line 6](https://github.com/albertocavalcante/sky#work-in-your-editor).
4. Expand **Variables → Locals**. The test supplied only `repo = "team/api"`, so `tag` took its default value, `"latest"`. Choose **Continue** to finish.

To run the test from the keyboard, put the cursor on line 4 and choose
**Test: Run Test at Cursor** or **Test: Debug Test at Cursor** in the
Command Palette. The gutter works as soon as you open a test file.

### Find tests across a workspace

Choose **Sky - Starlark: Discover Workspace Tests** in the Command Palette.
Expand a file in **Testing** to see its tests, or run the whole file without
opening it. **Test: Refresh Tests** picks up new files. Run All includes
discovered files as well as open tests.

Discovery searches trusted local folders for `*_test.star` and `test_*.star`.
It skips common build and dependency directories. Each folder can contain
up to 10,000 matching files. To run tests in a file larger than 2 MiB,
open it in the editor. Sky reads closed files only when you expand or run them.

If `sky.toml` sets another `prefix` under `[test]`, Sky looks for functions
with that prefix, as `skytest` does. It does not read the prefix from
`config.sky` or `sky.star`, because that would run project code. After you
change a config outside the workspace or one named by `SKY_CONFIG`, choose
**Test: Refresh Tests**. In remote sessions and for files outside the workspace,
use **Run Test** for a custom prefix. **Debug Test** needs `test_` there.

### Choose how to run tests

Sky shows test actions in the gutter by default. To also see **Run Test**
and **Debug Test** above each eligible function, set
`sky-starlark.test.codeLens` to `true` with `editor.codeLens` enabled.
Inline and palette **Run Test** show results in **Output** under **Sky - Test Results**.
Use **Cancel** in the progress notification to stop a run.

To try a failure, change the expected tag on line 5 from `latest` to
`wrong` and run the test again. Select the failure in **Test Results** to
compare the values and jump to the assertion. Undo the change to pass again.
This requires a version of `skytest` that reports the line and comparison
in JSON. Older versions still show the error text. A custom `assert.eq`
message replaces the comparison.

Ordinary test runs in the editor turn off coverage even if `sky.toml` enables it.
Use the CLI to write a suite report and enforce its coverage threshold.
VS Code collects coverage in a temporary file when you request it.

For coverage, put the cursor on line 4 and choose **Test: Run Test at
Cursor with Coverage**. Line 5 runs, but line 8 belongs to the other test.
Open **Test Coverage** in the Testing view for the totals. Sky counts
lines where statements start. The extension deletes its temporary report
after reading it. A regular run does not request coverage.

When you select several tests in the Testing view, Sky starts `skytest`
once per file. Tests in that file share file-scoped fixtures. Running a
single test from the gutter still selects just that function.
If a file's selected tests miss the configured coverage threshold, the output
labels that percentage as a selection result. The Testing view combines the
selected files' coverage; use the CLI for the full suite's threshold result.

Try **Debug Test** on `test_empty_repo` with the same breakpoint. The
test passes without reaching `return` because `assert.fails` catches the
error on line 5. Move the breakpoint to that line to see the empty `repo`.

## Commands

The play triangle and inline actions (CodeLens) select one function. In the Command Palette,
search for **Sky - Starlark** to work with the active file instead.

| Command                     | What it does                                                                           |
| --------------------------- | -------------------------------------------------------------------------------------- |
| **Run Test**                | Runs the test file with `skytest`.                                                     |
| **Debug Test**              | Runs the file’s `test_*` functions in `skydap` test mode.                              |
| **Debug Current File**      | Runs the active Starlark file as a script. It won’t call test functions automatically. |
| **Restart Language Server** | Restarts `skyls` after a configuration change or startup failure.                      |

The **Run Test** and **Debug Test** commands in the palette require a trusted
workspace and a saved `*_test.star` or `test_*.star` file. Sky saves changes to
the selected test file before starting. These commands leave other drafts
alone. VS Code’s own Auto Save and Testing settings still apply.

In a trusted local workspace, **Debug Test** looks for test stubs and
preludes from the workspace folder, like **Run Test**. Check `SKY_CONFIG`
and parent directories up to the Git root (or filesystem root outside Git).
Starlark config files execute. Use a matching version of `skydap`, since
older adapters may ignore these settings.

Remote sessions and saved files outside the workspace skip automatic discovery.
In a `launch.json` test configuration, list files in order under `stubs` and
`preludes`. Set `useTestConfig` to `true` to load configured files first.

To debug a test with fixtures, use a [test launch configuration](https://albertocavalcante.github.io/sky/tools/skydap/#debug-a-test-with-fixtures)
with `"mode": "test"` and `"useTestFixtures": true`. This runs discovered
`conftest.star` files, so enable it only for a trusted project. **Debug Test**
and `useTestConfig` leave fixture execution off by default.

Sky runs scripts and tests in its own interpreter. To debug a live Buck2
build, use the **Attach to Buck2 Starlark** configuration. Start with a
line breakpoint. Buck2 controls the available features. On some versions
a logpoint can pause the build. See the
[debugging guides](https://albertocavalcante.github.io/sky/debugging/)
for a helper test, a configured Bazel action and a Buck2 attach exercise,
as well as standalone features and Buck2 limits.

## Troubleshooting

- **No test actions?** Check that the workspace is trusted and the language mode is **Sky - Starlark**. Open and save the file as `*_test.star` or `test_*.star` and define `test_*` functions, or functions with the `prefix` from `sky.toml`, at the top level. The play triangle requires a current source build and `testing.gutterEnabled`. If you hide the gutter, use **Test: Run Test at Cursor** or [enable inline actions](#choose-how-to-run-tests).
- **Only Run Test appears?** **Debug Test** beside a test requires a function with no parameters. Use **Run Test** or enable `useTestFixtures` in a test launch configuration for fixture arguments.
- **A tool won’t start?** Check the [path settings](#configuration) and open **Output → Sky - Starlark**. If `skyls` doesn’t respond within 30 seconds, the extension stops it. After fixing the path, choose **Sky - Starlark: Restart Language Server**.

For language server traces, use **Developer: Set Log Level...** to set
**Sky - Starlark** to **Trace**. At this level, `sky-starlark.trace.server`
treats the default `"off"` as `"messages"`. Choose `"verbose"` for more detail.
Lower the log level to stop tracing.

[Report a problem](https://github.com/albertocavalcante/sky/issues) with the
smallest example you can share, what you expected and what happened. Remove
private code, paths and values from logs before sharing them.

## Development

Open `editors/code` in VS Code and run `pnpm install --frozen-lockfile`. Press **F5**
to build and launch the Extension Development Host. Use `pnpm run build` for
a single build or `pnpm run watch` to rebuild on changes. Run these checks
before opening a pull request.

```sh
pnpm run typecheck
pnpm run lint
pnpm run format:check
pnpm test
```

List files copied from other projects in `scripts/notices.mts` so the package
includes their license texts.

## License

[Apache-2.0](https://github.com/albertocavalcante/sky/blob/main/LICENSE).
The VSIX includes `ThirdPartyNotices.txt` with third-party software and licenses.
