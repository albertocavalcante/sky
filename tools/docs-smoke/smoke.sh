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
require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery 'defs(//...)'"
require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov coverage.json'
require_example docs/website/src/content/docs/tools/sky-ci.mdx 'skytest -json -coverage -coverprofile coverage.json -r tests/ |'
require_example docs/website/src/content/docs/tools/sky-ci.mdx 'sky-ci -coverage-file coverage.json -coverage-threshold 80'

# Install all exercised commands in a single Go invocation; no network access
# is needed after this step when dependencies are already available.
(cd "$repo" && GOBIN="$task_tmp/bin" go install -p=1 ./cmd/sky ./cmd/skyfmt ./cmd/skylint ./cmd/skycheck ./cmd/skydoc ./cmd/skyquery ./cmd/skytest ./cmd/skycov ./cmd/sky-ci)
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
expect_exit 0 skydoc -format json file.star
jq -e '.. | strings | select(. == "answer")' "$task_tmp/stdout" >/dev/null
expect_exit 0 skyfmt -w .
expect_exit 0 skyfmt --check .
printf 'x = 1' >unformatted.star
expect_exit 1 skyfmt --check .
rm unformatted.star
expect_exit 0 skyquery 'defs(//...)'
grep -Fq 'answer' "$task_tmp/stdout"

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

# Failure exit is part of the CLI contract, not a successful empty report.
mkdir failure
cat >failure/bad_test.star <<'STAR'
def test_bad():
    assert.eq(1, 2)
STAR
expect_exit 1 skytest failure/bad_test.star
grep -Fq 'FAIL' "$task_tmp/stdout"
printf 'Documented CLI smoke examples passed.\n'
