#!/usr/bin/env bash
# Run a small, source-checked subset of the documented CLI examples.
set -euo pipefail

repo=$(cd "$(dirname "$0")/../.." && pwd -P)
task_tmp=$(mktemp -d "${TMPDIR:-/tmp}/sky-docs-smoke.XXXXXXXX")
trap 'rm -rf -- "$task_tmp"' EXIT
mkdir -p "$task_tmp/bin" "$task_tmp/work/tests"

# Fail when a tested example is removed or changed in its source page.
require_example() {
  if ! grep -Fq -- "$2" "$repo/$1"; then
    printf 'documented example missing from %s: %s\n' "$1" "$2" >&2
    exit 1
  fi
}
require_example README.md 'sky fmt file.star'
require_example README.md 'sky lint file.star'
require_example README.md 'sky check file.star'
require_example README.md 'sky doc file.star'
require_example README.md 'skyfmt -w file.star'
require_example README.md 'skylint file.star'
require_example README.md 'skycheck file.star'
require_example README.md 'skydoc -format json file.star'
require_example docs/website/src/content/docs/tools/skyfmt.mdx 'skyfmt -w .'
require_example docs/website/src/content/docs/tools/skyfmt.mdx 'skyfmt --check .'
require_example docs/website/src/content/docs/tools/skyfmt.mdx 'skyfmt -d lib.bzl'
require_example docs/website/src/content/docs/tools/skyfmt.mdx 'skyfmt -type=bzl script.star'
require_example docs/website/src/content/docs/tools/skycheck.mdx 'skycheck --json file.star'
require_example docs/website/src/content/docs/tools/skycheck.mdx 'skycheck --quiet file.star'
require_example docs/website/src/content/docs/tools/skycheck.mdx 'skycheck --format=sarif --sarif-root=. file.star > findings.sarif'
require_example docs/website/src/content/docs/tools/skycheck.mdx 'skycheck --predeclared=my_native_rule,company_library .'
require_example docs/website/src/content/docs/tools/skylint.mdx 'skylint --explain=load'
require_example docs/website/src/content/docs/tools/skylint.mdx 'skylint --list-rules'

require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery 'defs(//...)'"
require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery 'loads(//...)'"
require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery 'calls(cc_library, //...)'"
require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery 'filter(\"^test_\", defs(//...))'"
require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery --output=json 'defs(//...)'"
require_example docs/website/src/content/docs/tools/skyquery.mdx "jq '.results[] | select(.module | startswith(\"@\"))'"
require_example docs/website/src/content/docs/tools/skyquery.mdx "jq '.results[] | select((.docstring // \"\") == \"\") | .name'"
require_example docs/website/src/content/docs/tools/skyrepl.mdx "skyrepl -e '1 + 1'"
require_example docs/website/src/content/docs/tools/skyrepl.mdx "skyrepl -e 'math.pow(2, 10)'"
require_example docs/website/src/content/docs/tools/skyrepl.mdx 'math.fabs(x)'
require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery --output=location 'defs(//...)'"
require_example docs/website/src/content/docs/tools/skydoc.mdx 'skydoc lib.star'
require_example docs/website/src/content/docs/tools/skydoc.mdx 'skydoc -o docs/lib.md lib.star'
require_example docs/website/src/content/docs/tools/skydoc.mdx 'skydoc -format json lib.star'
require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov -format=json -o coverage-summary.json coverage.json'
require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov -format=cobertura -o coverage.xml coverage.json'
require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov -format=lcov -o coverage.lcov coverage.json'
require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov -format=html -o coverage.html coverage.json'
require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov -min=80 coverage.json'
require_example docs/website/src/content/docs/getting-started/quick-start.mdx 'skyfmt -check hello.star'
require_example docs/website/src/content/docs/getting-started/quick-start.mdx 'skylint hello.star'
require_example docs/website/src/content/docs/getting-started/quick-start.mdx 'skytest --prelude=hello.star hello_test.star'

require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov coverage.json'
require_example docs/website/src/content/docs/tools/sky-ci.mdx 'skytest -json -coverage -coverprofile coverage.json -r tests/ |'
require_example docs/website/src/content/docs/tools/sky-ci.mdx 'sky-ci -coverage-file coverage.json -coverage-threshold 80'

# Install all exercised commands in a single Go invocation; no network access
# is needed after this step when dependencies are already available.
(cd "$repo" && GOBIN="$task_tmp/bin" go install -p=1 ./cmd/sky ./cmd/skyfmt ./cmd/skylint ./cmd/skycheck ./cmd/skydoc ./cmd/skyquery ./cmd/skytest ./cmd/skycov ./cmd/sky-ci ./cmd/skyrepl)
export PATH="$task_tmp/bin:$PATH"
cd "$task_tmp/work"
# Prevent host-specific CI detection and user configuration from changing the
# example's output or writing to the job's own GitHub output files.
unset SKY_CONFIG GITHUB_ACTIONS GITHUB_OUTPUT GITHUB_STEP_SUMMARY GITLAB_CI CIRCLECI TF_BUILD JENKINS_URL
: >sky.toml
cat >file.star <<'STAR'
"""A clean example module."""

def answer():
    """Return the answer."""
    return 42
STAR
cat >tests/math_test.star <<'STAR'
def test_add():
    assert.eq(2 + 2, 4)
STAR

expect_exit() {
  local expected=$1 actual=0
  shift
  "$@" >"$task_tmp/stdout" 2>"$task_tmp/stderr" || actual=$?
  if [[ $actual -ne $expected ]]; then
    printf 'expected exit %d, got %d: ' "$expected" "$actual" >&2
    printf '%q ' "$@" >&2
    printf '\n' >&2
    cat "$task_tmp/stdout" "$task_tmp/stderr" >&2
    exit 1
  fi
}

expect_exit 0 sky fmt file.star
grep -Fq 'def answer()' "$task_tmp/stdout"
expect_exit 0 sky lint file.star
expect_exit 0 sky check file.star
expect_exit 0 sky doc file.star
grep -Fq 'answer' "$task_tmp/stdout"
expect_exit 0 skyfmt -w file.star
expect_exit 0 skylint file.star
expect_exit 0 skycheck file.star
expect_exit 0 skycheck --json file.star
jq -e '.errors == 0 and .files == 1 and (.diagnostics | type == "array")' "$task_tmp/stdout" >/dev/null
expect_exit 0 skycheck --quiet file.star
expect_exit 0 skycheck --format=sarif --sarif-root=. file.star
jq -e '.version == "2.1.0" and (.runs | length == 1)' "$task_tmp/stdout" >/dev/null
expect_exit 0 skylint --explain=load
grep -Fq 'Rule: load' "$task_tmp/stdout"
expect_exit 0 skylint --list-rules
grep -Fq 'load' "$task_tmp/stdout"
cp file.star script.star
expect_exit 0 skyfmt -type=bzl script.star
printf 'x=1\n' >lib.bzl
expect_exit 0 skyfmt -d lib.bzl
grep -Fq -- '--- a/lib.bzl' "$task_tmp/stdout"
grep -Fq -- '+++ b/lib.bzl' "$task_tmp/stdout"
grep -Fq '+x = 1' "$task_tmp/stdout"
rm lib.bzl
mkdir predeclared
cat >predeclared/BUILD <<'STAR'
my_native_rule(name = "test")
company_library(name = "other")
STAR
(
  cd predeclared
  expect_exit 0 skycheck --predeclared=my_native_rule,company_library .
)
expect_exit 0 skydoc -format json file.star
jq -e '.. | strings | select(. == "answer")' "$task_tmp/stdout" >/dev/null
expect_exit 0 skyfmt -w .
expect_exit 0 skyfmt --check .
printf 'x = 1' >unformatted.star
expect_exit 1 skyfmt --check .
rm unformatted.star
expect_exit 0 skyquery 'defs(//...)'
grep -Fq 'answer' "$task_tmp/stdout"
expect_exit 0 skyquery --output=location 'defs(//...)'
grep -Eq '^file[.]star:[0-9]+: answer$' "$task_tmp/stdout"
cat >defs.bzl <<'STAR'
def rule_fn():
    pass
STAR
cat >query.bzl <<'STAR'
load(":defs.bzl", "rule_fn")
load("@rules//:defs.bzl", "other")
STAR
cat >BUILD <<'STAR'
cc_library(name = "lib")
STAR
expect_exit 0 skyquery 'loads(//...)'
grep -Fq ':defs.bzl' "$task_tmp/stdout"
expect_exit 0 skyquery 'calls(cc_library, //...)'
grep -Fq 'cc_library' "$task_tmp/stdout"
expect_exit 0 skyquery 'filter("^test_", defs(//...))'
grep -Fq 'test_add' "$task_tmp/stdout"
expect_exit 0 skyquery --output=json 'defs(//...)'
jq -e '.results | length > 0' "$task_tmp/stdout" >/dev/null
# Check the documented JSON dependency pipeline and its selected value.
skyquery --output=json 'loads(//...)' | jq '.results[] | select(.module | startswith("@"))' >"$task_tmp/external.json"
grep -Fq '@rules//:defs.bzl' "$task_tmp/external.json"
skyquery --output=json 'defs(//...)' | jq '.results[] | select((.docstring // "") == "") | .name' >"$task_tmp/undocumented.txt"
grep -Fq 'test_add' "$task_tmp/undocumented.txt"
expect_exit 0 skyrepl -e '1 + 1'
grep -Fxq '2' "$task_tmp/stdout"
expect_exit 0 skyrepl -e 'math.pow(2, 10)'
grep -Fxq '1024.0' "$task_tmp/stdout"
expect_exit 0 skyrepl -e 'math.fabs(-3)'
grep -Fxq '3.0' "$task_tmp/stdout"
cat >while.star <<'STAR'
def count():
    n = 0
    while n < 2:
        n += 1
    return n
print(count())
STAR
expect_exit 0 skyrepl -recursion while.star
grep -Fxq '2' "$task_tmp/stdout"
# Run the setup/teardown example directly from the documentation page.
awk '/^### Setup and Teardown$/ { section=1; next } section && /^```starlark$/ { copy=1; next } copy && /^```$/ { exit } copy { print }' "$repo/docs/website/src/content/docs/tools/skytest.mdx" >hooks_test.star
test -s hooks_test.star
expect_exit 0 skytest hooks_test.star
grep -Fq 'PASS  test_query' "$task_tmp/stdout"
expect_exit 0 skytest tests/math_test.star
grep -Fq 'PASS  test_add' "$task_tmp/stdout"
expect_exit 0 skytest -json tests/math_test.star
jq -e '.passed == 1 and .failed == 0 and .files == 1 and (.duration_ms | type == "number") and .results[0].tests[0].name == "test_add" and (.results[0].tests[0].duration_ms | type == "number")' "$task_tmp/stdout" >/dev/null
cp file.star lib.star
mkdir docs
expect_exit 0 skydoc lib.star
grep -Fq 'answer' "$task_tmp/stdout"
expect_exit 0 skydoc -o docs/lib.md lib.star
grep -Fq 'answer' docs/lib.md
expect_exit 0 skydoc -format json lib.star
jq -e '.. | strings | select(. == "answer")' "$task_tmp/stdout" >/dev/null

# This pipeline is copied from the sky-ci page; pipefail makes either exit
# visible. The passing test has measured coverage above the documented gate.
if ! skytest -json -coverage -coverprofile coverage.json -r tests/ |
  sky-ci -coverage-file coverage.json -coverage-threshold 80 >"$task_tmp/ci.out"; then
  echo 'documented skytest | sky-ci pipeline failed' >&2
  exit 1
fi
grep -Eq '^Passed:[[:space:]]+1$' "$task_tmp/ci.out"
jq -e '.files | length > 0' coverage.json >/dev/null
expect_exit 0 skycov coverage.json
grep -Fq 'Total:' "$task_tmp/stdout"
expect_exit 0 skycov -format=json -o coverage-summary.json coverage.json
jq -e '.total_lines > 0 and .covered_lines > 0' coverage-summary.json >/dev/null
expect_exit 0 skycov -format=cobertura -o coverage.xml coverage.json
grep -Fq '<coverage' coverage.xml
expect_exit 0 skycov -format=lcov -o coverage.lcov coverage.json
grep -Fq 'SF:' coverage.lcov
expect_exit 0 skycov -format=html -o coverage.html coverage.json
grep -Fiq '<html' coverage.html
expect_exit 0 skycov -min=80 coverage.json
cp coverage.json complete-coverage.json
printf '%s\n' '{"files":{"x.star":{"lines":{"1":1,"2":0}}}}' >coverage.json
expect_exit 1 skycov -min=80 coverage.json
mv complete-coverage.json coverage.json

# The quick-start fixtures are extracted from the page itself, not copies.
mkdir quick-start
cd quick-start
awk '/^```starlark title="hello.star"$/ { copy=1; next } copy && /^```$/ { exit } copy { print }' "$repo/docs/website/src/content/docs/getting-started/quick-start.mdx" >hello.star
awk '/^```starlark title="hello_test.star"$/ { copy=1; next } copy && /^```$/ { exit } copy { print }' "$repo/docs/website/src/content/docs/getting-started/quick-start.mdx" >hello_test.star
test -s hello.star && test -s hello_test.star
expect_exit 0 skyfmt -check hello.star
expect_exit 0 skylint hello.star
expect_exit 0 skytest --prelude=hello.star hello_test.star
grep -Fq 'PASS  test_greet' "$task_tmp/stdout"
grep -Fq 'PASS  test_greet_empty' "$task_tmp/stdout"
cd ..

# Failure exit is part of the CLI contract, not a successful empty report.
mkdir failure
cat >failure/bad_test.star <<'STAR'
def test_bad():
    assert.eq(1, 2)
STAR
expect_exit 1 skytest failure/bad_test.star
grep -Fq 'FAIL' "$task_tmp/stdout"
printf 'Documented CLI smoke examples passed.\n'
