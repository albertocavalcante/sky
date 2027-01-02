# Changelog

What changes for people who use Sky. Internal work is only in the
[commit history](https://github.com/albertocavalcante/sky/commits/main/). To get
a release, see the
[installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/).

Sky is a pre-release: commands, flags and output can still change.

## Unreleased

### Added

- **skyls** offers to remove the dependency under the cursor in a Bazel
  `java_library` in editors that support versioned edits. In a `select()`,
  it edits only the selected branch.
- **`sky edit remove deps`** in the full bundle previews removal of one
  local dependency from a Java library. Use `sky plugin run edit` to run
  an installed plugin named `edit`.
- **`skydap`** can debug tests with fixtures from the test file or
  `conftest.star`. Set `useTestFixtures` to `true` in a trusted test launch.
- The folder `dialects` has the names of lucicfg, for its configuration
  (`lucicfg.pyi`) and for `PACKAGE.star` (`lucicfg-package.pyi`).
- A [dialect file](https://albertocavalcante.github.io/sky/reference/dialect-files/#format-style)
  can set `format_style = "lucicfg"`. **skyfmt** and the editor then match
  the brackets of `lucicfg fmt`, so the two no longer undo each other.
  `format_style = "buildifier@10.2"` does this for buildifier 10.1 and 10.2, and
  for 8.5 unless a comment stands before the `)` of a `def`.
- **`skyfmt --style=NAME`** writes one of these styles without a dialect file, also
  for Bazel files. **`skyfmt --compare=A,B`** shows how two styles differ on your
  files and writes nothing.
- A dialect file can name the files that mark a project root with `root_files`.
  **skyls** then finds `load("//...")` from the nearest one, also in nested projects.
  With `load_functions`, it also opens the paths in calls such as `exec("//a.star")`.

- **skycheck** and **skyls** warn about a loop over a Bazel `depset`, and about
  operators such as `+`, `|` and `in` on one, with the code `type-error`.
  Bazel rejects these. Hovering over a variable shows the type `depset`.
- **skycheck** and **skyls** compare results, defaults and arguments with the type
  annotations of a function, and warn with the code `type-error`. Before, they
  did this only for variables. Loaded functions are not checked yet.
- **skycheck** and **skyls** report an attribute with a `cfg` that Bazel rejects,
  such as `attr.label(cfg = "data")`, with the code `attr-invalid-cfg`.
- **skyls** reports loads of missing files and symbols in Buck2 files, and
  wrong arguments to loaded functions, as it does for Bazel. It follows the
  cells in `.buckconfig` and stays silent about external cells.

### Changed

- The help and guides of **skycheck** and **skylint** say which one to use:
  skycheck finds code that will fail, skylint finds code that could be better.
  What they report has not changed.
- **skycheck** and **skyls** find the "did you mean" name for an unknown name
  faster, which matters in files with many of them.
- **skycheck** and the editor check the arguments of functions that a dialect file
  describes, such as a misspelt keyword. Write `*args, **kwargs` in the file for a
  function whose parameters you do not know.
- The tools do less work on large repositories, with the same output. On Buck2
  and Bazel, they need fewer CPU instructions and a little more memory:
  **skycheck** 15 to 28% fewer, **skyfmt** and **skylint** 9 to 18% fewer, for 2
  to 13 MB more. **skyquery** needs 11 to 19% fewer, for 11 to 25 MB more, and
  answers sooner because it reads up to four files at once.
- The same tools collect garbage less often, unless you set `GOGC` or
  `GOMEMLIMIT`.
- **skyls** needs about 20% fewer instructions to find references in the Buck2
  repository. It no longer parses most files that have the name but do not load
  it. It skips a `load` that spells the name with an escape, such as `"\x61bc"`.

### Fixed

- **skytest** and test debugging in **skydap** give a list for `"ab".elems()` in a
  Bazel project, as Bazel does, so `s.elems()[:1]` works. Buck2 projects and plain
  Starlark keep the value of the Starlark spec.
- **skytest** loads a repository that is named like its file, such as
  `load("@toml.bzl", "toml")`. Bazel reads this as `@toml.bzl//:toml.bzl`.
  **skycheck** and **skyls** now check such a load as well, so they can report
  `bzlmod-reponame-mismatch`, which is an error, and `bzlmod-dev-dep-leak`.
- **`skyfmt --engine=cst`** reports type parameters that are not valid, such as
  `def f[T, T](x)` and `def f[](x)`. It used to format them.
- **skyfmt**, **skytest**, **skyrepl** and **sky-ci** fail if they cannot
  write to standard output, for example on a full disk. They used to exit 0
  with an empty or cut file.
- **skyls** finds references in the workspace files that load the symbol, also
  under an alias. It used to list only those in the current file.
- **`skyquery compare`** and the `--buck2-label` flag of **`skydap`** accept
  target names such as `sub/file.txt` and `a=b`, and `compare` also accepts
  `a+b`. They refused them as invalid labels.
- **skyls** keeps the color of numbers such as `1.5` and `0x25` while the file
  has a syntax error.
- **`skylint --list-rules`** no longer warns that the rules of the project are
  not listed because a comment in `config.sky` has the word `"ban"`. It now
  warns for `dict(ban = [...])`, which it missed.
- The **VS Code** extension no longer lists a test for a `def` inside a string
  that a backslash continues on the next line.
- **skyls** shows the type of a parameter from its own line in the docstring.
  It could take a wrong one from an example or a code block below it.
- **`skytest --watch`** counts a test file that it cannot load or read as
  failed. It used to leave the file out and could report that all tests passed.
- A NUL byte in a Starlark file is a syntax error. The tools took it for the end
  of the file, so **skytest** did not run the tests after it, and **skycheck**,
  **skyls** and **skydoc** ignored the rest without a message.
- **`skytest -github`** names the right file when a test file has a syntax
  error or an undefined name, so GitHub can show the error on its line.
  `-json` now has the `line` for these errors too.
- **`skyfmt -w`** writes nothing if it cannot read or parse a dialect file of the
  project. It printed only a note, and could sort files that are not Bazel's.
  The editor does not format such a project either, unless it read a valid version
  of the file since it started.
- In VS Code, pressing Enter after a block header with a trailing comment,
  such as `def welcome(name):  # helper`, indents the next line. A comment
  that ends in a colon no longer does.
- VS Code preserves test outcomes when selected coverage misses a threshold,
  and labels the threshold diagnostic with its selection scope.
- VS Code’s **Run Test** and **Debug Test** commands reject non-test
  targets before saving the file or launching a process.
- Running tests in VS Code leaves the coverage report configured in
  `sky.toml` intact, even when running one test or one file.
- Starting a valid test from Sky’s palette or inline actions no longer
  requests a save of other editors. Find **Run Test** results in the
  **Sky - Test Results** output channel.
- VS Code finds tests that use the `prefix` under `[test]` in `sky.toml`.
  Previously, it showed only `test_*` functions.
- VS Code refreshes language-server workspace roots when folders are added
  or removed, so definitions use the current workspace.
- VS Code updates Bazel load errors in open files as soon as `.bazelignore`
  is created or edited.

- `sky test . hello_test.star::test_greet` runs every test found by `.` once.
  Adding a named test can no longer hide failures in the same file.
- When a custom prefix matches no tests, `sky test` shows where the prefix
  came from and how to try the default.

- **`sky check` and editor hovers** account for values added to lists and
  dictionaries. After `cups = [1]` and `cups.append("tea")`, Sky shows
  `list[int | string]` on reads and accepts `cups[1].upper()`.
- **`skycheck` and `skyls`** no longer report unknown Bazel rule attributes
  and provider fields added through loops such as `enumerate([attrs])` or
  a dictionary literal's `.items()`.
- **`skyls`** opens the target of Buck2 labels without a cell, such as
  `//lib:hello`, and of `:hello` in a build file.
- **`skycheck` and `skyls`** no longer report names from Bazel's
  `tools/build_rules/prelude_bazel` as undefined in `BUILD` files.
- **`skydap`** directs you to `skytest` for tests with declared parameter cases.
  Previously, it could report a pass using the default argument without running a case.
- **`skydap`** stops when a fixture could override a test parameter's default
  and fixture execution is off. Previously, the debugger could pass a failing test.

- **`sky test`** includes unmatched selections in saved reports. `sky ci`
  rejects the incomplete run, and `-coverage` leaves no partial profile.

## v0.1.0-rc.4 (2027-01-02)

[Download](https://github.com/albertocavalcante/sky/releases/tag/v0.1.0-rc.4) ·
[All changes](https://github.com/albertocavalcante/sky/compare/v0.1.0-rc.3...v0.1.0-rc.4)

### Added

- **`sky new hello`** creates a greeting and two tests in a new folder.
  Run `cd hello` and `sky test` to try them. If you have a plugin named
  `new`, run it with `sky plugin run new`.
- **`skydap --attach-buck2 --guard-buck2-logpoints`** keeps unsupported
  logpoints from unexpectedly pausing a Buck2 command.
- **`skyquery --output=json`** lists call arguments in `args` in source order.
  Each entry includes the strings, numbers and names in the expression, plus
  the keyword for a named argument.
- **`skydap --buck2-trigger`** can run one target or BXL command after the
  Buck2 debugger is configured.
- **`skyquery`:** `attr(name, "regex", query)` finds calls by the value of an
  argument, also inside lists and `select()`.
- **`skyquery compare`** shows which provider values and planned file writes
  change between two Bazel or Buck2 configurations. Use a trusted workspace.
  The build tool can run project code and fetch dependencies.
- **`skyquery`:** `hasarg(name, query)` finds the calls that pass an argument, such
  as `hasarg(testonly, calls("*", //...))`. With `-`, it finds those that do not
  name it.
- **`skylint --baseline`** fails only where a file has more findings of a rule
  than `--write-baseline` recorded, so that a rule can be turned on before the
  existing findings are fixed.
- **`skylint --test`** tests the rules that a project defines, against
  `# want namespace/rule` comments in example files.
- **`sky.toml` and `config.sky`** set the severity of one lint rule with
  `[lint.rules.NAME]`.
- **skylint** and **skyls** apply a project's own rules from `sky.toml`:
  `[[lint.ban]]` forbids a call or a load, and `[[lint.require]]` asks calls
  for keyword arguments. These rules are declarative, but Starlark configuration
  files still run. A banned call also means a name
  that the file loads, unless the ban sets `allow_loaded = true`.
  Use `paths` and `exclude_paths` to limit a ban or requirement to part of
  the project, for example to skip generated files for just one rule.
- **`skycheck` and `skyls`** warn about operations that fail for the types of their
  values, such as `"cups: " + [1]` or `"tea".pour()`, with the code `type-error`.
- **`skycheck` and `skyls`** check keywords and required arguments of core
  functions and of Bazel's `rule`, `attr.*`, `provider` and other declaration
  functions, and warn about `fail(msg=)` and `fail(attr=)` in Bazel files.
- **`skycheck --ext`** checks files with other extensions found in directories.
  A named file that is surely not Starlark, such as `notes.txt`, is now ignored
  with a warning instead of failing to parse.
- **skyls** now marks `flag_alias` and `bazel_dep(repo_name = None)` as
  verified for projects pinned to Bazel 8.9.0.
- **skyls** shows the signature and documentation of a function or global that
  comes from `load()` when you hover over it.
- **skyls** shows the type of a variable on hover, such as `cups: list[int]`, if
  the file itself says enough about it.
- **skyls** completes the methods of strings, lists and dictionaries after more
  values, such as `"a,b".split(",").`, an element, a loop variable or an alias.
- **`skycheck` and `skyls`** report `load()` of a file that Bazel cannot load,
  one whose name does not end in `.bzl` or `.scl`.
- **skyls:** Go to Definition follows Bazel labels in strings, such as `:name`,
  `//pkg:name` and the label of a source file, and loads that name the workspace
  by its own name. It does not run Bazel or follow other repositories.

### Changed

- **`skyfmt`**, **`skycheck`** and **`skylint`** work on several files at once, so
  large trees take less time. The output is the same as before. They also use less
  CPU, for some more memory, unless you set `GOGC` or `GOMEMLIMIT`.
- **skyls** keeps what it learns about each version of an open file. In large files,
  hover, Go to Definition, Find References, signature help and completion answer
  much faster after the first request for a version.
- **skyls** uses about 10% less CPU while you type, for about 10 MB more memory,
  unless you set `GOGC` or `GOMEMLIMIT`.
- **skyls** does less work after each edit when several Bazel files are open. It
  checks the other files only for what the edit can change.
- **skyls** remembers which loaded functions are macros while the loaded files stay
  the same, so an edit of a `.bzl` file with many loads costs less.
- **`sky plugin install --path`** warns if the plugin takes over 2 seconds to report
  its version. It left the version out silently.
- **skytest** compiles a library once per run, not once for each test file that
  loads it.
- **`skytest --coverage`** gets faster with more workers (`-j`), not slower.
- **`skyfmt -engine=cst`** no longer refuses some files with `# keep sorted` at
  random.
- **`skytest --watch`** starts tests sooner after an edit of a helper that many
  tests load. In a large project, a new test in a directory that had no tests can
  take about 10 seconds to be noticed.
- In the editor, lint keeps the parsed loaded files from one edit to the next and
  parses them again only after they change. On the usual local disks of macOS and
  Linux it usually reads them again only then too, which makes an edit in a large
  workspace much cheaper.
- **skyls** no longer reads and parses the whole workspace at startup. In a large
  workspace, the first symbol search now does that work and takes longer.
- Files named `*_BUILD.bazel` are Bazel build files for all tools. **skycheck** no
  longer reports `glob` and native rules in them, and **skyfmt** finds them in
  directories and sorts their lists.

### Fixed

- **skylint:** project policy messages and check descriptions no longer emit
  terminal controls or CI command markers.
- **skydoc** refuses to overwrite its input with generated documentation, even
  when `-o` names a link to the same file.
- A **`config.sky`** or `sky.star` that starts with a byte order mark loads. Before, it
  was an error.
- **skytest** preserves mocks of nested functions held by file-scoped fixtures
  across tests.
- **`skydap`** debugs files that start with a byte order mark. Before, they did not start.
- **`skydap`** no longer mixes up a comprehension variable with a parameter or another
  variable of the same name. After the comprehension it showed the wrong value, and
  before it, no value. This also affected conditions and logpoints. The variables of a
  comprehension are now in the list of locals only while it runs.
- **`skycheck`** prints errors and warnings at the same position in the same order in each run.
- **skylint** honors an explicit JSON `--config` when listing or explaining rules.
  The listings no longer include project rules that a lint run would skip.
- **`skylint`, `skycheck` and `skyfmt`** report an error if `--exclude` gets a path such
  as `tools/vendor`, which they ignored silently. `vendor/` now works like `vendor`.
- **skycheck** reports a load of a private name such as `_f` once, not twice.
- **`skycheck`, `skyls` and `skydoc`** accept `...` as a value in `.bzl` and `.bxl` files
  of Buck2, as in `Names = tuple[str, ...]`. It was a parse error.
- **`skyfmt`** formats files that have both such a `...` and a `not`. Some were refused.
- **`skycheck` and `skyls`** accept repeated labels in `exports_files`. For a loaded
  name, which can be a macro that accepts them, they report a warning, not an error.
- **`skycheck` and `skyls`** no longer report a false `frozen-global-mutation` for a
  function that a helper runs inside `rule()` or a similar call.
- **`skycheck` and `skyls`** no longer warn that an extension file loads a dev
  dependency if `MODULE.bazel` uses the extension only as a dev dependency.
- **skydap** compares `assert.snapshot` values with the same baselines as
  `skytest` and creates missing baselines when debugging a test.
- **skydap:** "Debug Test" honours the `skip` and `xfail` marks in `__test_meta__`.
- **skydap:** "Debug Test" follows the language rules of `skytest`, so a test that changes
  a global list fails in both, and no longer runs loaded functions as tests.
- **skyls** completes the variables and nested functions of the function you are
  in, and the variables of comprehensions.
- **`skycheck` and `skyls`** no longer report rule attributes and provider fields as
  unknown if a helper or a second name adds them to the dict or list.
- **skyrepl:** `load()` runs a file again after you change it, without a restart.
  Ctrl-C at the prompt no longer cancels the next command.
- **skytest:** what a file-scoped fixture sets on a mock now lasts for all tests. It was
  lost after the first test that used the fixture. Calls that the fixture makes to the
  mock count in each of these tests, and `mock.wrap` gives the same mock after
  `mock.reset()`.
- **`skycheck` and `skyls`** check the loads of files with a string such as
  `"\303\251"`, and of files that load them. They skipped these files silently.
- **`sky.toml` and `config.sky`** with a `*` in the `load` of a `[[lint.ban]]` are an
  error for every command that reads them. Such a ban matched nothing.
- **skylint** lints a very long expression or `elif` chain, as generated files
  can have, in time that grows with its length and no longer with the square of
  it.
- **`skycheck` and `skyls`** no longer report a false `provider-unknown-field` error if
  a function returns a dict with providers as keys, or if the dict is a global or
  comes from `load()`.
- **`skyfmt` and the other tools that read files as `buildifier` does** report a
  syntax error for a type annotation with an invalid number, such as `x: 01`. Before,
  `skyfmt` accepted it and wrote `x: 0o1`.

## v0.1.0-rc.3 (2026-12-28)

[Download](https://github.com/albertocavalcante/sky/releases/tag/v0.1.0-rc.3) ·
[All changes](https://github.com/albertocavalcante/sky/compare/v0.1.0-rc.2...v0.1.0-rc.3)

### Added

- **Debug Starlark** scripts and tests with breakpoints, stepping and variables, in
  VS Code or any editor that speaks the Debug Adapter Protocol. The new
  [`skydap`](https://albertocavalcante.github.io/sky/tools/skydap/), also `sky dap`,
  can connect an editor to Buck2's own debugger too.

- **skycheck and skyls** check `load()` statements across Bazel files. They report a
  file or name that does not exist, a load that `visibility()` does not allow and files
  that load each other in a circle. With Bzlmod, they also report some wrong uses of
  `repo_name` and `dev_dependency` repositories.

- **skycheck** finds more Bazel errors before you build, such as a rule that reads an
  attribute it does not declare, a wrong provider field or a repeated dictionary key.

- **skyls** shows help on hover for the keywords `def`, `if`, `for`,
  `return`, `break`, `continue`, `pass` and `load`.

- **VS Code** can find workspace tests on request. Expand a file in
  Test Explorer to see its tests without opening an editor.

- **VS Code** shows statement coverage for selected tests in the editor and
  the Test Coverage view.

- **skytest** includes the failing test line and default `assert.eq` values
  in JSON when available. VS Code links the failure and shows the difference.

- **VS Code** lets you right-click the gutter icon to debug a test without
  parameters. Sky now shows only the gutter icons by default. Set
  `sky-starlark.test.codeLens` to `true` to restore the inline actions.

- **sky check and sky lint** highlight Starlark syntax in colored `--format=rich`
  excerpts. Use `--no-color` to keep the same source and markers in plain text.

- **skylint and skyls** can warn when a list comprehension visits more than
  one million pairs. Enable `cartesian-expansion` by name to see the count.

- **sky cov** opens the first file with missed lines in HTML reports. Use
  `sky test -coverage -coverage-source` to see the code beside each count.

- **skydap --listen** serves one client over a loopback address such as
  `127.0.0.1:4711`. Add `--persist` to keep serving clients, one at a time. Other
  addresses need `--allow-remote-unsafe`, because connections have no password.

- **skycheck** reports missing arguments, unexpected keywords and extra positional
  arguments in calls to known functions, even in code that never runs.

### Fixed

- **sky fmt -w** no longer overwrites a change saved while it formats the file, or
  brings back a file deleted in that time. It reports the file and exits with status 2.

- **sky fmt** and **sky lint** read a backslash at the end of a line in files
  with Windows line endings (`\r\n`), instead of failing with a parse error.

- **sky fmt** now checks the values in `.bzl` and BUCK calls, including calls
  with one argument, and refuses to format a file if one of them would change.
  Order and repeats do not count in lists that it may sort.

- **sky fmt** no longer writes `_000` over part of a name such as `€cast`, or
  drops part of a type. Both needed unusual text, such as a carriage return
  without a line feed. It now refuses those files if it cannot read them safely.

- **skyls** inlay hints show `range` for a `range()` result instead of
  `list[int]`.
- **sky fmt** no longer refuses `.bzl` and BUCK files whose calls pass several
  arguments with numbers or operators that it respells, such as `.5` or `--2`.

- **sky lint --fix** no longer joins lines, writes a file that does not parse, or
  gives up when several rules fix one statement. It checks each result, and skips
  a fix that would lose a statement or a comment.

- **VS Code** runs tests selected from the same file together, so file-scoped
  fixtures are shared just as they are on the command line.

- **sky test --watch** groups files that change together, such as in a branch
  switch or a format, instead of running the tests once for each file.

- **sky test** no longer pauses at the end of a run with a `path::test_name`
  selector that covers many files.

- **skycheck and skyls** spend less time suggesting corrections in large files
  with many undefined names.

- **sky check** no longer suggests an undefined name as a spelling
  correction, even if a different function defines it.

- **sky check** marks partial checks as incomplete and lists input failures in JSON.

- **sky fmt**, **sky lint** and **skyls** read `0x1e+5` as a sum. Before, `sky fmt`
  could delete the `+`, as in `0x1e+5.5`, or parentheses that the sum needs.

- **skyrepl** stops a file that `load()` is running when you press Ctrl-C. Load
  the file again to run it from the start.

- **sky help check** and **sky check --help** show the same examples and flags
  on stdout. A mistyped check flag gets a short hint on stderr.

- **Workspace diagnostics** no longer reuse outdated module dependencies or
  library symbols when a file changes during a background check.

- **skyls** updates errors about loaded files on your next edit after a
  `git checkout`, also in an editor that does not report changed files.

- **Go to Definition and signature help** find loaded symbols in closed
  libraries whose filenames match a project dialect definition.

- **sky lint --format=compact** keeps multiline findings and file errors on one line each.

- **Dialect detection** respects a change to `sky.toml` even when an
  earlier project search finishes after the editor reports the change.

- **Markdown** in skydoc output, editor hovers and the documentation now
  labels Starlark examples as Starlark so readers get the right highlighting.

- **sky plugin install** deletes its partial file when you press Ctrl-C. It also deletes
  partial files left more than an hour ago by an install that was killed.

- **sky plugin** saves its plugin and marketplace lists, and plugins installed from a URL,
  to disk before putting them in place. If a list is empty or damaged, the error names the
  file and says how to recover. `sky plugin inspect` no longer rewrites an unchanged list.

- **skycheck** no longer reports valid Bazel strings with octal escapes such as `\303`,
  or the names that `lucicfg` provides to `.star` files that start with its `#!` line.

- **skytest -watch** runs test files that you add while it is running. With `-bail` and
  `-j`, it no longer skips files before the first one that fails.

- **sky fmt** keeps a comment inside brackets with the element it belongs to.

- **skytest** runs the other files when one has a syntax or load error. Its JSON
  report includes setup and teardown errors.

- **Rename** in the editor respects the parameters of a `lambda`. Go to Definition
  also works while the file has a syntax error.

- **The editor:** with `dialects/copybara.pyi`, follows a `load()` path that leaves out
  `.bara.sky`. Copy the file again if you have your own copy.

- **skydoc** escapes HTML on the opening line of a code block in a docstring.

- **sky test --watch** preserves scrollback and sends status to stderr. Run JSON,
  JUnit and Markdown reports without watch mode.

- **Run Test** in the VS Code extension runs the selected Starlark test with
  `skytest` again.

### Changed

- **sky fmt, sky lint and sky check** skip template files such as `*.tmpl.bzl` and
  `*.template.star` when they search a directory. Name a file to include it.

- **skycheck** reports `assert` used as a name in Bazel files. It is a reserved word.

- **VS Code** shares test discovery between CodeLens and the gutter, and
  refreshes test positions after a burst of edits.

- **VS Code** shows a play button beside tests in open Starlark test files.
  Run a single test and see the result beside its line number.

- **Bazel field completion** shows documented fields set on a directly
  constructed provider instance in the same `.bzl` file.

- **Go to Symbol in Editor** lists named Bazel and Buck2 targets alongside
  functions and variables in source order.

- **Completion** suggests the fields shared by both structs when an
  `if` and `else` assign them to the same local variable.

- **sky check --format=rich** underlines source ranges and shows both locations
  of a repeated dictionary key.

- **sky check --json** includes known end positions, related keys and spelling
  suggestions for review.

- **Completion** suggests fields of the selected struct after a literal
  list index such as `cups[0].` in Bazel and Buck2 files.

- **Completion** suggests string keys inside quoted dictionary lookups
  such as `prices["mi"]` and keeps the surrounding quotes.

- **sky lint --format=rich** highlights the source of each finding and tells
  you how to preview available fixes.

- **Completion** suggests methods on variables assigned a string, list or
  dictionary literal in Bazel, Buck2 and plain Starlark files.

- **Go to Definition** takes you from a field use such as `tea.flavor`
  to the keyword that declares it in a directly assigned `struct`.

- **Completion** suggests the named fields of a directly assigned
  `struct` in Bazel and Buck2 files that provide the constructor.

- **Hover** keeps showing help for a function in the current file while
  you finish a call or fix a syntax error elsewhere in the file.

- **Completion** offers public names inside `load()` symbol strings.
  Choosing a name preserves aliases and quotes and uses unsaved edits in
  the loaded file.

- **Completion** suggests unused keyword arguments for local and directly
  imported functions, including aliases. Editing an argument name keeps
  its existing value.

- **Signature help** follows functions imported with `load()`, including
  aliases. Parameter hints update as you edit the defining file, before
  you save it.

- **The editor** recognizes Bazel pins `7.0.0`, `8.6.0`, `9.0.1`, `9.3.3`
  and `9.4.0`. For example, completion on `8.6.0` offers `flag_alias` in
  `MODULE.bazel` and omits `attr.label_list_dict` in extensions.

- **Go to Definition** in VS Code opens a read-only reference for Buck2
  core functions such as `len`, `range` and `sorted`.

- **Go to Definition** opens a public declaration in the Buck2 prelude
  when the current file has no local binding or explicit import for it.

- **Go to Definition** follows Buck2 target labels such as `lib//sub:thing`
  to the matching call in the destination cell’s build file.

- **`skyquery`** resolves `:defs.bzl` beside the importing `BUCK`, `.bxl` or
  Buck2-owned `.bzl` file, even with a Bazel build file higher up. A nested
  Bazel project's `.bzl` files also stop looking for packages at its root.

- **The editor** shows hover and signature help for `bytes`, `len` and other
  core functions in Buck2 `.bzl` files, as it already did in `BUCK` and `.bxl` files.
- **`skytest`:** writes the coverage report and snapshots outside the repository again
  when the config or a link says so. Only v0.1.0-rc.2 refused that.
- **`config.sky` and `sky.star`:** a key with a dot, such as `"coverage.fail_under"`, is
  an error. It was ignored, so a coverage gate could be off without a message. Use nested
  dictionaries.

### Better

- **`skydap` test mode** reads stubs, preludes and local repository mappings
  from the same project configuration as `skytest` when you set `useTestConfig`
  to `true`.

- **`skydap` test mode** can load ordered `preludes` before a test. You can
  also set breakpoints in the helpers they define.

- **Debug Test in VS Code** uses the same configured stubs, preludes and local
  repository mappings as **Run Test** in trusted local workspaces.

- **`skydap` test mode** accepts an ordered list of `stubs` files. You can
  stop inside a loaded helper that needs the same host names as `skytest -stubs`.

- **skyls** completes public attributes of Bazel rules declared in the same
  `.bzl` file. Choosing a keyword keeps an existing equals sign and value.

- **Go to Definition** and document links follow Buck2 loads across
  [local cells](https://albertocavalcante.github.io/sky/lsp/#buck2-cell-loads),
  including aliases defined by the importing cell.

- **Go to Definition** on the path in a `load()` statement opens the local
  file at its first line, even while that file has syntax errors.
- **The editor** reads a project's saved `.bazelversion` to adjust hints for
  `flag_alias`, `bazel_dep(repo_name = …)` and `attr.label_list_dict` on
  [selected releases](https://albertocavalcante.github.io/sky/lsp/#bazel-version-hints).
  Hover over `bazel_dep` to see whether the release accepts `repo_name = None`
  by default or support is still unverified.
- **Dialect selection** is easier to check in mixed projects. Hover over a
  builtin in a `.bzl` or `BUILD` file to see why Sky chose Bazel or Buck2.
  The JSON reports of `skycheck` and `skylint` now include `kind` and `ownership`.
- **The editor** shows parameter lists and hover help for Bazel functions
  such as `rule` in `.bzl` files and `bazel_dep` in `MODULE.bazel`. Type
  `attr.` in a Bazel extension to see the available attribute constructors.
- **Go to Definition** can follow a loaded symbol while the editor is still
  indexing the workspace, without asking you to retry an unchanged file.
- **The editor:** shows the signatures of Tilt functions as Tilt accepts them, when you use
  `dialects/tilt.pyi`. For example, `local_resource` does not need `cmd`, and `os.unsetenv`
  takes only `key`. Copy the file again if you have your own copy.
- **`skytest`:** runs the tests of a directory also if a subdirectory that it does not
  search cannot be read, such as a hidden one, or any without `-r`.
- **`skytest`:** runs the other files also if it cannot read one test file, and shows that
  file as a failed test in every report. It still exits with 2 if nothing else failed.
- **`skytest`:** `mock.calls` shows the right arguments for a mock that is the `key` of
  `min` or `max`. It showed the last one for every call.
- **`skycheck`:** reports the findings of the other files also if it cannot read one. It
  still exits with 1, and `--json` output is valid then.
- **`skyquery`:** `+`, `-` and `^` recognise the same `load` in a result of `allloads`
  and one of `loads`, or in two results of `allloads`. An operator now lists such a load
  once, not once for each file that `allloads` started from.
- **`skyquery --output=json`:** the results of `allloads` have `module` and `symbols`, as
  those of `loads` do.
- **`skycheck --json`:** prints a report with 0 files if there is no file to check. It
  printed nothing, which is not valid JSON.
- **The editor:** signature help no longer takes the last word of a comment before a `(` for
  the name of the called function.
- **The editor:** signature help marks the right parameter of a function that a dialect
  file describes with `/`.
- **The editor:** completing the name of a function before an existing `(` no longer adds a
  second pair of parentheses.
- **The editor:** a `load` of a Tilt extension, such as `ext://restart_process`, no longer
  gets a link to a file that does not exist.
- **The editor:** `load(":defs.bzl", ...)` in a Buck2 file opens the file beside it, not one
  in a directory above that has a `BUILD` file.
- **The editor:** does not rename to `assert` in Bazel and Buck2 files, which cannot have
  that name.
- **The editor:** colours the type of a result, such as the `int` in `def f() -> int:`,
  the names in a type with brackets, such as `list[int]`, and a type alias, such as
  `type A = list[int]`, the type parameters of a `def` and the comments inside a type. A
  trailing comma in a type, such as `list[int,]`, no longer leaves the file without
  colours for names. It shows `set`, `chr` and `ord` as built-in functions. A core name
  that the host does not have, such as `bytes` in a Bazel file, is no longer shown as
  built in.
- **The editor:** stops looking for quick fixes when the editor cancels the request.
- **The editor:** quick fixes and problems no longer take much longer for a file with
  thousands of them. The time now grows with the size of the file, not with its square.
- **The editor:** type hints no longer need gigabytes of memory for a short line with
  nested, repeated tuples, such as `(((1,) * 1000,) * 1000,) * 1000`.
- **`skylint`:** does up to five times less work on repositories where many files load
  the same `.bzl` files. It takes about 15 MB more memory for that; `--load-cache` sets
  how much.
- **`skycheck` and the editor:** an unused name marked with `# @unused` or
  `# buildifier: disable=unused-variable` is no longer reported.
- **`skycheck` and the editor:** know all the names that Buck2 gives to its files,
  such as `regex`, `exec_group` and `bxl`, and `proto_common_do_not_use` and
  `py_internal` in Bazel files. They were reported as undefined.
- **`skylint` and `skyls`** no longer report `items` as unused in
  `[items for items in items]`. The first iterable reads the outer variable.
- **`skyfmt -engine=cst`:** sorts a list with `# keep sorted` in every Bazel and Buck2
  file, and removes repeated strings from it, as the default engine does.
- **`skyfmt -engine=cst`:** removes repeated strings from lists such as `deps` and
  `srcs` in `BUILD`, `WORKSPACE` and `MODULE.bazel` files. It also sorts six more
  attributes, such as `data` and `configs`, and puts `implementation_deps` next to
  `deps`, as the default engine does.
- **`skyfmt -engine=cst`** shortens labels such as `//pkg/lib:lib` to `//pkg/lib` and
  sorts lists in `select()` branches, sums and nested calls for sortable attributes
  in `BUILD`, `WORKSPACE` and `MODULE.bazel` files.
- **`skyfmt -engine=cst`** uses triple double quotes for strings and docstrings in
  Bazel and Buck2 files unless the value contains a double quote.
- **`skyfmt -engine=cst`:** no longer mixes line endings in a file with `\r\n` and a
  string over more than one line.
- **`skyfmt -engine=cst`:** puts a blank line above a comment between two statements also
  if the first one has a comment at its end, as the default engine does. That is for
  `BUILD`, `WORKSPACE`, `MODULE.bazel`, `.bzl` and Buck2 files.
- **`skyfmt -engine=cst`:** adds the comma behind the last argument of a call, a `load` or
  a `def` if the closing bracket is on its own line, also after `*args` and `**kwargs`, as
  the default engine does. That is new in `BUILD`, `.bzl`, `BUCK` and all other files.
- **`skyfmt -engine=cst`:** gives plain Starlark files, such as `.star` files, a `Tiltfile`
  and `*.bara.sky`, the layout of the default engine: spaces, indentation, line breaks and
  blank lines. Nothing moves. Files that are indented with tabs keep their layout, except
  for blank lines and the last comma in brackets.
- **`skyfmt -engine=cst`:** gives `MODULE.bazel` files the layout of the default engine:
  spaces, indentation, line breaks and blank lines. Files that are indented with tabs keep
  their layout.
- **`skyfmt -engine=cst`:** gives `.bzl` and `.bxl` files the layout of the default engine:
  spaces, indentation, line breaks and blank lines. `BUCK` files get it, too, but there
  the default engine also puts each argument on its own line. A call of more than 79
  columns is no longer split in all these files. Files that are indented with tabs keep
  their layout.
- **`skyfmt -engine=cst`:** gives `BUILD` and `WORKSPACE` files the layout of the default
  engine: spaces, indentation, line breaks and blank lines. A call of more than 79 columns
  is no longer split because of its length. Files that are indented with tabs keep their
  layout. A comment after `+` no longer changes the indentation of the lists around it.
- **`skyfmt -engine=cst`** keeps single quotes around a string containing an escaped
  double quote in Bazel and Buck2 files.
- **`skyfmt -engine=cst`** combines adjacent single-line loads from the same module in
  `WORKSPACE` when their bindings are distinct and the lines have no comments.
- **`skyfmt -engine=cst`:** puts names without an alias first in a `load`, and sorts the
  others by their alias, as the default engine does.
- **`skyfmt -engine=cst`:** sorts `load` statements like the default engine also if they
  have comments between them, relative labels or upper case letters. A comment directly
  below a `load` moves with it. A comment with `disable=out-of-order-load` switches the
  sorting off in that file.
- **`skyfmt -engine=cst`:** no longer takes seconds or minutes for generated files with
  thousands of unsorted calls or new blank lines.
- **The editor:** shows one message, not two, for a global that is set twice or a name
  that is loaded twice.
- **Releases:** every archive is run on its own system (Linux, macOS and Windows)
  before it is published.
- **Check who built a file:** releases have a signed statement from GitHub, starting
  with this one. See the
  [installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/#check-who-built-a-file).

## v0.1.0-rc.2 (2026-12-23)

[Download](https://github.com/albertocavalcante/sky/releases/tag/v0.1.0-rc.2) ·
[All changes](https://github.com/albertocavalcante/sky/compare/v0.1.0-rc.1...v0.1.0-rc.2)

### Changed

- **Archives replace the bare binaries.** Every download now has the licences of
  Sky and of the code inside it. `sky-<os>-<arch>` is one program with every tool,
  and `sky-tools-<os>-<arch>` has one program for each tool.
- **Plugin SDK:** needs Go 1.27 or later.

### New

- **`skycov` and `sky-ci`** are in the release.
- **Buck2:** its files are formatted and checked with their own rules, including
  type annotations and f-strings.
- **Your own dialect:** describe the names of a Starlark host in a
  [dialect file](https://albertocavalcante.github.io/sky/reference/dialect-files/),
  for `skycheck`, `skylint` and the editor.
- **`skycheck`:** reports syntax that Bazel rejects, and lets you set the severity
  of messages.
- **`skytest`:** loads files by label, and has stubs for host names in loaded
  files.
- **SARIF reports** from `skycheck` and `skylint`, for code scanning.

### Better

- **`skylint --fix` and `skyfmt`:** many fixes that keep comments and the meaning
  of a file.
- **`skylint`** does much less work on Bazel files. It now uses less CPU than
  buildifier in our measurements.
- **`skyls`:** many fixes to completion, hover, rename and go to definition.
- **Plugins:** permissions for each run of a WASI plugin, safer installs, and
  fixes for Windows.

### Known limits

- The files are not signed.
- The Linux and Windows files were run only after the release was published. They
  passed.
- `skydoc`
  [shows no docs for rules and providers](https://github.com/albertocavalcante/sky/issues/517).

## Older releases

- [v0.1.0-rc.1](https://github.com/albertocavalcante/sky/releases/tag/v0.1.0-rc.1)
  (2026-02-06): more of `skytest` (fixtures, parameters, markers, snapshots, mocks,
  watch and parallel runs) and of the language server.
- [v0.1.0-rc.0](https://github.com/albertocavalcante/sky/releases/tag/v0.1.0-rc.0)
  (2026-02-04): the first pre-release.
