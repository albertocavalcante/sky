# Experimental executable lint checks

Release archives omit the experimental check runner. To try it from a trusted
source checkout, run `go build ./cmd/skylint`. The examples below assume you
are in that checkout and use `./skylint` to run the binary you just built.

## Checks written in Starlark

Source builds include executable checks by default. To build skylint without
the check runner, use `go build -tags=sky_no_lint_checks ./cmd/skylint`. For
the bundled command, use `go build -tags=sky_full,sky_no_lint_checks ./cmd/sky`.

Both builds still apply `[[lint.ban]]` and `[[lint.require]]`. If the selected
configuration declares `[[lint.check]]`, a build without the runner exits with
an error even when you pass `--plugins=false`. This build option only removes
the lint check runner. A Starlark configuration file still runs.

For a rule that a ban or a required argument cannot state, write a function:

```starlark
# tools/lint/acme.star
def test_tags(ctx, file):
    for call in file.calls("*_test"):
        if call.surely_lacks("tags"):
            ctx.report(call, "add tags, so that CI can select this test")
```

and declare it in `sky.toml`:

```toml
[[lint.check]]
id = "acme/test-tags"
file = "tools/lint/acme.star"
function = "test_tags"
severity = "error"
```

```bash
./skylint .
```

**A check is code of the project**, and skylint runs it. A check cannot read
files or reach the network, and each call has a budget of steps, but its memory
is not limited and one built-in call such as `all(range(1 << 62))` cannot be
interrupted. In a source build, `--plugins=false` skips the checks and reports
their count. This flag does not disable the execution of a `config.sky` or
`sky.star` configuration. Use a trusted checkout. The editor never runs checks.

If a check fails on a file, skylint reports the check and continues independent
rules. Sky discards the failed check’s findings and fixes. Other rules can
still report findings and suggest fixes. The run exits with an error and
withholds incomplete SARIF reports.

A check is a rule like any other: `enable`, `disable`, `--disable=acme/*`,
`[lint.rules."acme/test-tags"]` and `# skylint: disable=acme/test-tags` work.
`file` is relative to the directory of `sky.toml`. `load()` takes a path relative
to the loading file, and cannot leave the directory of `sky.toml`. `config.sky`
takes the same `check` list under `lint`. `doc` describes a check in
`--explain`, and all checks have the category `check`.

The function takes `ctx` and `file`, reports with `ctx.report(node, message)`
and returns nothing. A node is the file, a call, a value, a load, a symbol, a
function or a parameter.

| Value | Members |
|---|---|
| `file` | `path` (relative to `sky.toml`, or as given for a file outside), `kind`, `dialect`, `dialect_unsure`, `calls(pattern)`, `loads()`, `defs()` |
| call | `name`, `line`, `args` (positional), `arg(name)`, `surely_lacks(name)`, `has_star_args`, `has_star_kwargs` |
| value | `kind`, `value`, `items`, `name` |
| load | `module`, `symbols` |
| symbol | `name` (in the module), `local` (in this file) |
| function | `name`, `line`, `docstring`, `params`, `param(name)`, `varargs`, `kwargs`, `calls(pattern)` |
| parameter | `name`, `line`, `required`, `default`, `keyword_only` |

- `file.calls()` returns every call. With a pattern such as `"*_test"` or
  `"ctx.actions.*"` it returns the calls written with a matching name. A check
  also sees a function that the file defines under such a name.
- Nothing is evaluated. `kind` is `string`, `int`, `bool`, `none`, `list`,
  `tuple`, `dict`, `name`, `call` or `other`. `value` is `None` unless the
  expression is a string, an integer, `True` or `False`, and `items` is `None`
  unless it is a list or a tuple.
- `call.arg(name)` returns `None` if the call does not write that argument. Use
  `surely_lacks` to report a missing one: it is false when the call passes
  positional or unpacked arguments, which may include it.
- `load` is a reserved word, so name the variable of `file.loads()` differently.
- `file.defs()` returns the functions at the top of the file. `docstring` is
  `None` without one. `params` are the named parameters; `*args` and `**kwargs`
  are `varargs` and `kwargs`, or `None`, and `param(name)` returns `None` if no
  named parameter has the name. `required` means that a caller must pass the
  parameter. `default` is `None` without a default, and otherwise a value, so
  `x = None` has one of `kind` `"none"`. A function's `calls()` are all those
  written in its body, also inside functions and lambdas that it defines, but not
  in type annotations.
- A finding about a function marks `def name`, so a comment to suppress it goes
  on that line or above it.

A check cannot tell what a called name is, so a policy for macros says which
calls create targets:

```starlark
RULES = ["native.*", "cc_*", "go_*", "py_*"]

def _creates_targets(d):
    for pattern in RULES:
        for call in d.calls(pattern):
            if call.arg("name") != None or call.has_star_kwargs:
                return True
    return False

def public_macros(ctx, file):
    if file.kind != "bzl":
        return
    for d in file.defs():
        if not d.name.startswith("_") and _creates_targets(d) and d.docstring == None:
            ctx.report(d, "document the macro %s" % d.name)
```

### Suggest a fix

A check can suggest one change of the file with a finding:

```starlark
def test_size(ctx, file):
    for call in file.calls("*_test"):
        if call.surely_lacks("size"):
            ctx.report(
                call,
                "set size, so that CI can schedule this test",
                fix = ctx.edit.set_arg(call, "size", repr("small")),
            )
```

- `ctx.edit.set_arg(call, name, value)` sets a keyword argument. `value` is
  Starlark source, so write a string as `repr("small")`. It returns `None`, and
  there is no fix, if the call has positional arguments, `*args` or `**kwargs`
  and no keyword of that name, because one of them may give the value.
- `ctx.edit.replace(value, text)` writes one expression in place of a value: an
  argument, an item of a list or a tuple, or a default.

A value or text with a comment is an error. There is no fix for a file that has
a carriage return without a line feed, or if the fix would write over a comment.
Two fixes of one call are made one after the other, and if two checks want
different values, skylint reports that the fixes do not end and writes nothing.

skylint does not apply these with `--fix` alone. Add `--fix-checks`, after you
have read what the checks would change:

```bash
./skylint --fix --fix-checks --diff .   # show the changes
./skylint --fix --fix-checks .          # make them
```

skylint leaves out a change if the file would no longer parse, or would lose a
statement or a comment. It cannot tell if the change is right.

### Test a check

Write example files, and say on each line which rule must report there:

```starlark
# tools/lint/examples/BUILD
go_test(name = "a")  # want acme/test-tags "add tags"

go_test(name = "b", tags = ["unit"])
```

```bash
./skylint --test tools/lint/examples
```

In these files every comment that starts with `# want` is an expectation. It
names a rule and, optionally, a quoted regular expression that the
message must match. For more findings on a line, repeat the pair:
`# want acme/a "first" acme/b`. Write a pattern that has a backslash in
backquotes.

`--test` runs only the rules that the configuration defines: its checks, bans
and requirements. It fails on a finding with no comment on its line, on a
comment with no finding, and on a rule that no example expects anything of. A
line without a comment therefore says that nothing is reported there. Comments
that suppress a finding work as in any run. To test one rule, add
`--disable=all --enable=acme/test-tags`. The exit code is 0 when all match, 2
when they do not, and 1 when a file, a check or a comment is wrong.

The examples are Starlark files like any other, so leave their directory out of
a normal run with `--exclude`.
