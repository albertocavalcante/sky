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
require_example docs/website/src/content/docs/tools/sky.mdx 'sky ls'
require_example docs/website/src/content/docs/tools/sky.mdx 'sky dap --version'
require_example docs/website/src/content/docs/tools/skydap.mdx 'skydap --version'
require_example docs/website/src/content/docs/lsp/index.mdx 'skyls --version'
require_example docs/website/src/content/docs/tools/skytest.mdx 'skytest -r -watch -affected-only tests/'
require_example docs/website/src/content/docs/tools/sky.mdx 'sky fmt file.star'
require_example docs/website/src/content/docs/tools/sky.mdx 'sky lint file.star'
require_example docs/website/src/content/docs/tools/sky.mdx 'sky check file.star'
require_example docs/website/src/content/docs/tools/sky.mdx 'sky doc file.star'
require_example docs/website/src/content/docs/tools/sky.mdx 'sky test -json tests/ | sky ci'
require_example docs/website/src/content/docs/tools/sky.mdx 'sky plugin install my-plugin'
require_example docs/website/src/content/docs/tools/sky.mdx 'sky plugin list'
require_example docs/website/src/content/docs/tools/sky.mdx 'sky plugin search formatter'
require_example docs/website/src/content/docs/plugins/publishing.mdx 'sky plugin marketplace add my-org https://plugins.example.com/index.json'
# The pre-release warning must be visible before the install instructions.
warning='> Sky is **pre-release**. Commands, flags and output can still change.'
if [[ $(sed -n '3,4p' "$repo/README.md") != $'> [!WARNING]\n'"$warning" ]]; then
  echo "Keep the pre-release warning directly below the README title." >&2
  exit 1
fi
grep -Fxq 'brew install albertocavalcante/tap/sky' "$repo/README.md"
grep -Fxq 'brew install albertocavalcante/tap/sky' "$repo/docs/website/src/content/docs/getting-started/installation.mdx"
grep -Fxq 'sky check image.star' "$repo/README.md"
grep -Fxq "sky repl -e '[x * x for x in range(5)]'" "$repo/README.md"
preload="repl -preload image.star -e \"image_ref('team/api', 'v2')\""
grep -Fxq "sky $preload" "$repo/README.md"
require_example .github/scripts/test-release.sh ".\\sky.exe $preload"
require_example README.md 'sky check app.star'
require_example README.md 'sky check --dialect=./deploy.pyi app.star'
require_example README.md "sky query 'loadedby(\"//lib:image.bzl\")'"
require_example README.md "sky query --output=location 'calls(image_tag, //...)'"
grep -Fxq 'sky test -v -coverage -coverprofile cov.json .' "$repo/README.md"
grep -Fxq 'sky cov cov.json' "$repo/README.md"
grep -Fxq 'sky check app/defs.bzl' "$repo/README.md"
require_example README.md 'sky lint --fix --diff image.star'
require_example README.md 'sky fmt -d image.star'
require_example README.md 'sky doc -format json image.star'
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
require_example docs/website/src/content/docs/tools/skyrepl.mdx "skyrepl -e 'json.encode({\"a\": 1, \"b\": 2})'"
require_example docs/website/src/content/docs/tools/skyrepl.mdx '"{\"a\":1,\"b\":2}"'
require_example docs/website/src/content/docs/tools/skyrepl.mdx 'math.fabs(x)'
require_example docs/website/src/content/docs/tools/skyrepl.mdx 'skyrepl -preload "lib.star,helpers.star"'
require_example docs/website/src/content/docs/tools/skyfmt.mdx 'cat BUILD.bazel | skyfmt > BUILD.bazel.formatted'
require_example docs/website/src/content/docs/tools/skyfmt.mdx '--check -d'
require_example docs/website/src/content/docs/tools/skyfmt.mdx 'cat script.star | skyfmt -type=default'
require_example docs/website/src/content/docs/tools/skylint.mdx 'skylint --fix --diff .'
require_example docs/website/src/content/docs/tools/skylint.mdx 'skylint --fix .'
require_example docs/website/src/content/docs/tools/skylint.mdx 'skylint --format=json .'
require_example docs/website/src/content/docs/tools/skylint.mdx 'skylint --format=github .'
require_example docs/website/src/content/docs/tools/skylint.mdx 'skylint --format=sarif --sarif-root=. src/ > findings.sarif'
require_example docs/website/src/content/docs/tools/skytest.mdx 'skytest -u'
require_example docs/website/src/content/docs/tools/skytest.mdx '-allow-empty'
require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery --output=location 'defs(//...)' | while IFS= read -r line; do"
require_example docs/website/src/content/docs/tools/skycheck.mdx "skycheck --json *.star | jq '.errors'"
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
grep -Fxq 'skytest' "$repo/docs/website/src/content/docs/getting-started/quick-start.mdx"

require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov coverage.json'
require_example docs/website/src/content/docs/tools/sky-ci.mdx 'skytest -json -coverage -coverprofile coverage.json -r tests/ |'
require_example docs/website/src/content/docs/tools/sky-ci.mdx 'sky-ci -coverage-file coverage.json -coverage-threshold 80'

require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery --output=count 'files(//...)'"
require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery --keep_going 'defs(//...)'"
require_example docs/website/src/content/docs/tools/skyquery.mdx "skyquery --workspace=/path/to/project 'defs(//...)'"
require_example docs/website/src/content/docs/tools/skyrepl.mdx 'skyrepl -showenv script.star'
require_example docs/website/src/content/docs/tools/skyrepl.mdx 'skyrepl -preload lib.star script.star'
require_example docs/website/src/content/docs/tools/skydoc.mdx 'skydoc -private lib.star'
require_example docs/website/src/content/docs/tools/skydoc.mdx 'skydoc -title "My Library" lib.star'
require_example docs/website/src/content/docs/tools/skydoc.mdx 'skydoc -toc=false lib.star'
require_example docs/website/src/content/docs/tools/skytest.mdx 'skytest -junit tests/ > results.xml'
require_example docs/website/src/content/docs/tools/skytest.mdx 'skytest -duration .'
require_example docs/website/src/content/docs/tools/skytest.mdx 'skytest -prefix="check_" .'
require_example docs/website/src/content/docs/tools/skytest.mdx 'skytest -k parse tests/'
require_example docs/website/src/content/docs/tools/skytest.mdx "skytest -m 'not slow' tests/"
require_example docs/website/src/content/docs/tools/skytest.mdx 'skytest -r -j 4 tests/'
require_example docs/website/src/content/docs/tools/skytest.mdx "skytest -markdown . >> \$GITHUB_STEP_SUMMARY"
require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov -v coverage.json'
require_example docs/website/src/content/docs/tools/skycov.mdx 'skycov -demo'

# Keep the launcher and standalone programs on PATH for integration examples.
(cd "$repo" && GOBIN="$task_tmp/bin" go install -p=1 ./cmd/sky ./cmd/skyfmt ./cmd/skylint ./cmd/skycheck ./cmd/skydoc ./cmd/skyquery ./cmd/skytest ./cmd/skycov ./cmd/sky-ci ./cmd/skyrepl ./cmd/skyls ./cmd/skydap)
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

# Send an ASCII JSON-RPC lifecycle through the documented wrapper.
lsp_frame() {
  local body=$1
  LC_ALL=C printf 'Content-Length: %d\r\n\r\n%s' "${#body}" "$body"
}
{
  lsp_frame '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}'
  lsp_frame '{"jsonrpc":"2.0","method":"initialized","params":{}}'
  lsp_frame '{"jsonrpc":"2.0","id":2,"method":"shutdown"}'
  lsp_frame '{"jsonrpc":"2.0","method":"exit"}'
} >"$task_tmp/lsp.in"
expect_exit 0 sky ls <"$task_tmp/lsp.in"
grep -Fq '"hoverProvider":true' "$task_tmp/stdout"
grep -Fq '"completionProvider":' "$task_tmp/stdout"
grep -Fq '"id":2,"result":null' "$task_tmp/stdout"
expect_exit 0 skyls --version
grep -Fq 'skyls' "$task_tmp/stdout"

{
  lsp_frame '{"seq":1,"type":"request","command":"initialize","arguments":{"adapterID":"docs-smoke"}}'
  lsp_frame '{"seq":2,"type":"request","command":"disconnect","arguments":{}}'
} >"$task_tmp/dap.in"
expect_exit 0 sky dap <"$task_tmp/dap.in"
grep -Fq '"supportsConditionalBreakpoints":true' "$task_tmp/stdout"
grep -Fq '"supportsFunctionBreakpoints":true' "$task_tmp/stdout"
grep -Fq '"supportsExceptionInfoRequest":true' "$task_tmp/stdout"
grep -Fq '"supportsLoadedSourcesRequest":true' "$task_tmp/stdout"
grep -Fq '"request_seq":2,"success":true,"command":"disconnect"' "$task_tmp/stdout"
expect_exit 0 sky dap --version
grep -Fq 'skydap' "$task_tmp/stdout"
expect_exit 0 skydap --version
grep -Fq 'skydap' "$task_tmp/stdout"

# Extract only Starlark fixtures. Keep the shell commands in this script.
# Run the README with only the bundle on PATH. Use explicit paths for
# comparisons with the standalone tools.
mkdir readme
(cd "$repo" && go build -p=1 -tags=sky_full -o "$task_tmp/work/readme/sky" ./cmd/sky)
(
  cd readme
  export PATH="$PWD:/usr/bin:/bin"
  extract_block() {
    awk -v first="$1" -v language="${2:-starlark}" '
      $0 == "```" { copy = 0 }
      previous == ("```" language) && $0 == first { copy = 1 }
      copy { print }
      { previous = $0 }
    ' "$repo/README.md"
  }
  for name in image.star image_test.star; do
    extract_block "# $name" >"$name"
    [[ -s $name ]]
  done
  expect_exit 0 sky repl -e '[x * x for x in range(5)]'
  grep -Fxq '[0, 1, 4, 9, 16]' "$task_tmp/stdout"
  expect_exit 1 "$task_tmp/bin/skycheck" image.star
  finding=$(grep -F 'image.star:' "$task_tmp/stdout" "$task_tmp/stderr" -h)
  grep -Fxq -- "$finding" "$repo/README.md"
  expect_exit 1 sky check image.star
  grep -Fxq -- "$finding" "$task_tmp/stdout" "$task_tmp/stderr"
  sed 's/tga/tag/' image.star >fixed.star
  mv fixed.star image.star
  expect_exit 0 "$task_tmp/bin/skycheck" image.star
  expect_exit 0 sky check image.star
  expect_exit 0 sky repl -preload image.star -e "image_ref('team/api', 'v2')"
  grep -Fxq '"team/api:v2"' "$task_tmp/stdout"
  expect_exit 0 sky test -v -coverage -coverprofile cov.json .
  grep -Fq '1 passed, 0 failed' "$task_tmp/stdout"
  expect_exit 0 sky cov cov.json
  grep -Fq '85.7% (6/7 lines)' "$task_tmp/stdout"
  expect_exit 0 "$task_tmp/bin/skytest" -v -coverage -coverprofile cov.json .
  pass=$(grep -F 'PASS  ' "$task_tmp/stdout")
  grep -Fxq -- "$pass" "$repo/README.md"
  expect_exit 0 "$task_tmp/bin/skycov" cov.json
  total=$(grep -F 'Total:' "$task_tmp/stdout")
  grep -Fxq -- "$total" "$repo/README.md"
  expect_exit 0 sky cov -v cov.json
  missing=$(sed -n 's/^  Missing: //p' "$task_tmp/stdout")
  grep -Fq -- "line $missing, the \`fail\`" "$repo/README.md"
  grep -Eq '^image\.star[[:space:]]+75\.0% \(3/4 lines\)$' "$task_tmp/stdout"
  grep -Eq '^image_test\.star[[:space:]]+100\.0% \(3/3 lines\)$' "$task_tmp/stdout"

  # Compare the entire pipeline as text. Never execute shell from the README.
  extract_block 'set -o pipefail' bash >"$task_tmp/readme-pipeline"
  diff -u "$task_tmp/readme-pipeline" - <<'BASH'
set -o pipefail
sky test -json -coverage -coverprofile cov.json . |
  sky ci -coverage-file cov.json -coverage-threshold 90
BASH

  # Tests must succeed even when the coverage threshold fails.
  check_readme_gate() {
    local threshold=$1 expected=$2
    local -a statuses=(0 0)
    rm cov.json
    sky test -json -coverage -coverprofile cov.json . |
      sky ci -coverage-file cov.json -coverage-threshold "$threshold" >"$task_tmp/readme-ci.out" 2>"$task_tmp/readme-ci.err" ||
      statuses=("${PIPESTATUS[@]}")
    if [[ ${statuses[0]} -ne 0 || ${statuses[1]} -ne $expected ]]; then
      printf 'README threshold %s: sky test exited %s, sky ci exited %s (expected %s)\n' "$threshold" "${statuses[0]}" "${statuses[1]}" "$expected" >&2
      cat "$task_tmp/readme-ci.out" "$task_tmp/readme-ci.err" >&2
      exit 1
    fi
  }
  check_readme_gate 80 0
  check_readme_gate 90 1
  grep -Fq 'coverage 85.7% is below threshold 90.0%' "$task_tmp/readme-ci.err"
  grep -Eq '^Passed:[[:space:]]+1$' "$task_tmp/readme-ci.out"
  extract_block 'def test_empty_repo():' >>image_test.star
  grep -Fq 'def test_empty_repo():' image_test.star
  check_readme_gate 90 0
  grep -Eq '^Passed:[[:space:]]+2$' "$task_tmp/readme-ci.out"
  expect_exit 0 sky cov cov.json
  grep -Fq '100.0% (9/9 lines)' "$task_tmp/stdout"
  grep -Fq '100.0% (9/9 lines)' "$repo/README.md"

  # The host supplies deploy. Check the same script with and without its API.
  extract_block '# app.star' >app.star
  extract_block '# deploy.pyi' python >deploy.pyi
  expect_exit 1 sky check app.star
  finding=$(grep -F 'app.star:' "$task_tmp/stdout" "$task_tmp/stderr" -h)
  grep -Fxq -- "$finding" "$repo/README.md"
  expect_exit 0 sky check --dialect=./deploy.pyi app.star
  sed 's/deploy(/deply(/' app.star >typo.star
  expect_exit 1 sky check --dialect=./deploy.pyi typo.star
  grep -Fq 'did you mean deploy?' "$task_tmp/stdout" "$task_tmp/stderr"

  # Find the working caller, then rename only the definition.
  mkdir -p rename/lib rename/app
  extract_block '# lib/image.bzl' >rename/lib/image.bzl
  [[ -s rename/lib/image.bzl ]]
  : >rename/MODULE.bazel
  : >rename/lib/BUILD
  : >rename/app/BUILD
  extract_block 'load("//lib:image.bzl", "image_tag")' >rename/app/defs.bzl
  if [[ ! -s rename/app/defs.bzl ]]; then
    echo 'README is missing the image_tag caller example' >&2
    exit 1
  fi
  (
    cd rename
    expect_exit 0 sky check .
    grep -Fxq 'Checked 5 file(s), no issues found' "$task_tmp/stdout"
    expect_exit 0 sky query 'loadedby("//lib:image.bzl")'
    grep -Fxq 'app/defs.bzl' "$task_tmp/stdout"
    expect_exit 0 sky query --output=location 'calls(image_tag, //...)'
    grep -Fxq 'app/defs.bzl:2: image_tag' "$task_tmp/stdout"
    grep -Fxq 'app/defs.bzl:2: image_tag' "$repo/README.md"
    sed 's/image_tag/image_ref/g' lib/image.bzl >lib/renamed.bzl
    mv lib/renamed.bzl lib/image.bzl
    expect_exit 1 sky check app/defs.bzl
    [[ $(grep -Fc 'app/defs.bzl:' "$task_tmp/stdout") -eq 1 ]]
    finding=$(grep -F '[load-missing-symbol]' "$task_tmp/stdout")
    grep -Fxq -- "$finding" "$repo/README.md"
    for output in "$task_tmp/stdout" "$repo/README.md"; do
      grep -Fxq 'Found 1 error(s) and 0 warning(s) in 1 file(s)' "$output"
    done
    sed 's/image_tag/image_ref/g' app/defs.bzl >app/fixed.bzl
    mv app/fixed.bzl app/defs.bzl
    expect_exit 0 sky check .
    grep -Fxq 'Checked 5 file(s), no issues found' "$task_tmp/stdout"
  )
)
mv readme/sky "$task_tmp/sky-full"
rm -r readme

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
# Every rule in the documented tables exists; an unknown name is an error.
# shellcheck disable=SC2016 # literal Markdown backticks
documented_rules=$(sed -n '/^### Correctness Rules/,/^## Configuration/s/^| `\([a-z*-]*\)` |.*/\1/p' \
  "$repo/docs/website/src/content/docs/tools/skylint.mdx" | paste -sd, -)
[[ $documented_rules == *unused-variable* ]]
expect_exit 0 skylint --disable="$documented_rules" file.star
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
# Exercise stdin formatting and ensure check+diff never writes.
mkdir format-stdin
(
  cd format-stdin
  printf 'x=1\n' >BUILD.bazel
  cp BUILD.bazel original
  # shellcheck disable=SC2002 # Exercise the pipeline shown in the documentation.
  cat BUILD.bazel | skyfmt >BUILD.bazel.formatted
  grep -Fxq 'x = 1' BUILD.bazel.formatted
  cp BUILD.bazel script.star
  # shellcheck disable=SC2002 # Exercise the pipeline shown in the documentation.
  cat script.star | skyfmt -type=default >"$task_tmp/stdin.out"
  grep -Fxq 'x = 1' "$task_tmp/stdin.out"
  expect_exit 1 skyfmt --check -d BUILD.bazel
  grep -Fq '+x = 1' "$task_tmp/stdout"
  cmp original BUILD.bazel
)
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
# Use a separate workspace to exercise partial parse errors and count output.
mkdir query-scope
printf 'def scoped():\n    pass\n' >query-scope/good.star
expect_exit 0 skyquery --workspace=query-scope --output=count 'files(//...)'
grep -Fxq '1' "$task_tmp/stdout"
expect_exit 0 skyquery --workspace=query-scope 'defs(//...)'
grep -Fq 'scoped' "$task_tmp/stdout"
printf 'def broken(:\n' >query-scope/bad.star
expect_exit 0 skyquery --workspace=query-scope --keep_going 'defs(//...)'
grep -Fq 'scoped' "$task_tmp/stdout"
grep -Fq 'warning' "$task_tmp/stderr"
expect_exit 1 skyquery --workspace=query-scope 'defs(//...)'

expect_exit 0 skyrepl -e '1 + 1'
grep -Fxq '2' "$task_tmp/stdout"
expect_exit 0 skyrepl -e 'math.pow(2, 10)'
grep -Fxq '1024.0' "$task_tmp/stdout"
expect_exit 0 skyrepl -e 'json.encode({"a": 1, "b": 2})'
grep -Fxq '"{\"a\":1,\"b\":2}"' "$task_tmp/stdout"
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
expect_exit 0 skyrepl -preload lib.star -e 'answer()'
grep -Fxq '42' "$task_tmp/stdout"
cat >helpers.star <<'STAR'
def more():
    return 1
STAR
expect_exit 0 skyrepl -preload "lib.star,helpers.star" -e 'answer() + more()'
grep -Fxq '43' "$task_tmp/stdout"
expect_exit 0 skyrepl -showenv script.star
grep -Fq 'answer = ' "$task_tmp/stdout"
printf 'value = 2\nvalue + 1\n' | skyrepl >"$task_tmp/repl.out"
grep -Fxq '3' "$task_tmp/repl.out"
cat >>lib.star <<'STAR'

def _hidden():
    """An internal function."""
    pass
STAR
mkdir docs
expect_exit 0 skydoc lib.star
grep -Fq 'answer' "$task_tmp/stdout"
if grep -Fq '_hidden' "$task_tmp/stdout"; then exit 1; fi
expect_exit 0 skydoc -o docs/lib.md lib.star
grep -Fq 'answer' docs/lib.md
expect_exit 0 skydoc -format json lib.star
jq -e '.. | strings | select(. == "answer")' "$task_tmp/stdout" >/dev/null
expect_exit 0 skydoc -private lib.star
grep -Fq '_hidden' "$task_tmp/stdout"
expect_exit 0 skydoc -title "My Library" lib.star
grep -Fq 'My Library' "$task_tmp/stdout"
expect_exit 0 skydoc -toc=false lib.star
if grep -Fq '## Contents' "$task_tmp/stdout"; then
  echo 'skydoc -toc=false unexpectedly emitted a table of contents' >&2
  exit 1
fi

# This pipeline is copied from the sky-ci page; pipefail makes either exit
# visible. The passing test has measured coverage above the documented gate.
if ! skytest -json -coverage -coverprofile coverage.json -r tests/ |
  sky-ci -coverage-file coverage.json -coverage-threshold 80 >"$task_tmp/ci.out"; then
  echo 'documented skytest | sky-ci pipeline failed' >&2
  exit 1
fi
grep -Eq '^Passed:[[:space:]]+1$' "$task_tmp/ci.out"
sky test -json tests/ | sky ci >"$task_tmp/wrapper-ci.out"
grep -Eq '^Passed:[[:space:]]+1$' "$task_tmp/wrapper-ci.out"
jq -e '.files | length > 0' coverage.json >/dev/null
expect_exit 0 skycov -v coverage.json
grep -Fq 'Total:' "$task_tmp/stdout"
expect_exit 0 skycov -demo
grep -Fq 'Total:' "$task_tmp/stdout"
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

# Exercise lint reports and fixes in a private Bazel fixture.
mkdir -p lint-scope/src
cat >lint-scope/src/fix.bzl <<'STAR'
load("//a:b.bzl", "x")

def f(a):
    return 1
STAR
(
  cd lint-scope
  cp src/fix.bzl "$task_tmp/lint-original"
  expect_exit 2 skylint --format=json .
  jq -e '.summary.total_findings > 0 and any(.files[].findings[]; .rule == "load")' "$task_tmp/stdout" >/dev/null
  expect_exit 2 skylint --format=github .
  grep -Fq '::warning' "$task_tmp/stdout"
  expect_exit 2 skylint --format=sarif --sarif-root=. src/
  cp "$task_tmp/stdout" findings.sarif
  jq -e '.version == "2.1.0" and (.runs[0].results | length > 0)' findings.sarif >/dev/null
  expect_exit 2 skylint --fix --diff .
  grep -Fq -- '-load(' "$task_tmp/stdout"
  cmp "$task_tmp/lint-original" src/fix.bzl
  expect_exit 2 skylint --fix .
  if grep -Fq 'load(' src/fix.bzl; then exit 1; fi
  cat >src/print.bzl <<'STAR'
def f():
    print("hello")
STAR
  expect_exit 2 skylint --disable=all --enable=print src/print.bzl
  grep -Fq 'print' "$task_tmp/stdout"
  expect_exit 0 skylint --enable=print --disable=all src/print.bzl
)

# A checker error remains machine-readable despite its nonzero exit.
mkdir checker-failure
printf 'def f():\n    return missing_name\n' >checker-failure/bad.star
expect_exit 1 skycheck --json checker-failure/bad.star
jq -e '.errors > 0 and any(.diagnostics[]; .code == "undefined")' "$task_tmp/stdout" >/dev/null

# Run the documented pipeline in a clean workspace, away from parse-error fixtures.
mkdir query-index
cp file.star query-index/file.star
(
  cd query-index
  skyquery --output=location 'defs(//...)' | while IFS= read -r line; do
    file=$(echo "$line" | cut -d: -f1)
    linenum=$(echo "$line" | cut -d: -f2)
    name=$(echo "$line" | cut -d: -f3 | tr -d ' ')
    echo "- [\`${name}\`](${file}#L${linenum})"
  done >"$task_tmp/function-index.md"
)
grep -Eq '^- \[.answer.\]\(file[.]star#L[0-9]+\)$' "$task_tmp/function-index.md"

# Keep selection, prefix, and parallel fixtures separate from the coverage suite.
mkdir -p selection/tests selection/prefix
cat >selection/tests/selection_test.star <<'STAR'
def test_parse_fast():
    assert.eq(1, 1)

def test_parse_slow():
    assert.eq(2, 2)

__test_meta__ = {"test_parse_slow": {"markers": ["slow"]}}
STAR
cat >selection/tests/other_test.star <<'STAR'
def test_other():
    assert.eq(3, 3)
STAR
cat >selection/prefix/prefix_test.star <<'STAR'
def check_example():
    assert.eq(1, 1)
STAR
(
  cd selection
  expect_exit 0 skytest -junit tests/
  grep -Fq '<testsuite' "$task_tmp/stdout"
  grep -Fq 'test_parse_fast' "$task_tmp/stdout"
  expect_exit 0 skytest -duration tests/
  grep -Eq 'test_parse_fast.*\(' "$task_tmp/stdout"
  grep -Fq 'test_parse_fast' "$task_tmp/stdout"
  expect_exit 0 skytest -k parse tests/
  grep -Fq 'test_parse_fast' "$task_tmp/stdout"
  if grep -Fq 'test_other' "$task_tmp/stdout"; then exit 1; fi
  expect_exit 0 skytest -m 'not slow' tests/
  grep -Fq 'test_parse_fast' "$task_tmp/stdout"
  if grep -Fq 'test_parse_slow' "$task_tmp/stdout"; then exit 1; fi
  expect_exit 0 skytest -r -j 4 tests/
  grep -Fq 'test_other' "$task_tmp/stdout"
  expect_exit 2 skytest -k no_such_test tests/
  expect_exit 0 skytest -allow-empty -k no_such_test tests/
  cat >conftest.star <<'STAR'
def fixture_number():
    return 42
STAR
  cat >tests/fixture_test.star <<'STAR'
def test_fixture(number):
    assert.eq(number, 42)
STAR
  expect_exit 0 skytest tests/fixture_test.star
  grep -Fq 'PASS  test_fixture' "$task_tmp/stdout"
  expect_exit 0 skytest -markdown tests/
  grep -Fq 'Test Results' "$task_tmp/stdout"
  cd prefix
  expect_exit 0 skytest -prefix="check_" .
  grep -Fq 'check_example' "$task_tmp/stdout"
)

# Exercise the documented watch lifecycle in a private workspace. Job control
# gives the child a separate process group and permits a real SIGINT.
mkdir -p watch-case/tests
(
  cd watch-case
  set -m
  cat >tests/watch_test.star <<'STAR'
def test_watch():
    assert.eq(1, 1)
STAR
  skytest -r -watch -affected-only tests/ >"$task_tmp/watch.out" 2>"$task_tmp/watch.err" &
  watch_pid=$!
  watch_running() { grep -Fxq "$watch_pid" <<<"$(jobs -pr)"; }
  # shellcheck disable=SC2329 # Called by the EXIT trap.
  cleanup_watch() {
    if watch_running; then
      kill -TERM %% 2>/dev/null || :
      for _ in {1..20}; do
        watch_running || break
        sleep 0.1
      done
      if watch_running; then kill -KILL %% 2>/dev/null || :; fi
    fi
    wait "$watch_pid" 2>/dev/null || :
  }
  trap cleanup_watch EXIT
  wait_for_watch() {
    local expected=$1 stream=$2
    for _ in {1..150}; do
      if grep -Fq "$expected" "$task_tmp/watch.$stream"; then return 0; fi
      if ! watch_running; then break; fi
      sleep 0.1
    done
    printf 'watch output missing: %s\n' "$expected" >&2
    cat "$task_tmp/watch.out" "$task_tmp/watch.err" >&2
    return 1
  }
  wait_for_watch 'Watch mode active' err
  wait_for_watch 'PASS  test_watch' out
  cat >tests/watch_test.star <<'STAR'
def test_watch():
    assert.eq(1, 2)
STAR
  wait_for_watch 'FAIL  test_watch' out
  if grep -Eq 'Watch mode active|File changed:' "$task_tmp/watch.out"; then
    echo 'watch status leaked into the test report' >&2
    exit 1
  fi
  kill -INT %%
  for _ in {1..150}; do
    watch_running || break
    sleep 0.1
  done
  if watch_running; then
    echo 'watch did not stop after SIGINT' >&2
    exit 1
  fi
  watch_status=0
  wait "$watch_pid" || watch_status=$?
  trap - EXIT
  if [[ $watch_status -ne 0 ]]; then
    printf 'watch exited %d after SIGINT\n' "$watch_status" >&2
    exit 1
  fi
)

# Snapshot creation, mismatch, and explicit update in an isolated directory.
mkdir snapshot-case
(
  cd snapshot-case
  cat >snapshot_test.star <<'STAR'
def test_value():
    assert.snapshot("original", "value")
STAR
  expect_exit 0 skytest -u
  expect_exit 0 skytest .
  cat >snapshot_test.star <<'STAR'
def test_value():
    assert.snapshot("changed", "value")
STAR
  expect_exit 1 skytest .
  grep -Fq 'FAIL  test_value' "$task_tmp/stdout"
  expect_exit 0 skytest -u
  expect_exit 0 skytest .
)

# Use a private local marketplace; never inspect or change the user's plugins.
export SKY_CONFIG_DIR="$task_tmp/plugin-config"
printf '#!/bin/sh\nprintf "plugin-ran\\n"\n' >"$task_tmp/plugin"
plugin_sha=$(shasum -a 256 "$task_tmp/plugin" | awk '{print $1}')
jq -n --arg path "$task_tmp/plugin" --arg sha "$plugin_sha" \
  '{name:"local",plugins:[{name:"my-plugin",version:"1.0",description:"formatter",url:$path,sha256:$sha}]}' >"$task_tmp/marketplace.json"
expect_exit 0 sky plugin marketplace add local "$task_tmp/marketplace.json"
expect_exit 0 sky plugin search formatter
grep -Fq 'my-plugin' "$task_tmp/stdout"
expect_exit 0 sky plugin install my-plugin
expect_exit 0 sky plugin list
grep -Fq 'my-plugin' "$task_tmp/stdout"
expect_exit 0 sky my-plugin
grep -Fxq 'plugin-ran' "$task_tmp/stdout"
expect_exit 0 sky plugin remove my-plugin
expect_exit 0 sky plugin list
if grep -Fq 'my-plugin' "$task_tmp/stdout"; then exit 1; fi

# Both distributions should create the same project without running the tests.
expect_exit 0 sky new starter
PATH=/usr/bin:/bin expect_exit 0 "$task_tmp/sky-full" new bundled
(
  cd starter
  expect_exit 0 sky test
  grep -Fq '2 passed, 0 failed' "$task_tmp/stdout"
)
(
  cd bundled
  PATH=/usr/bin:/bin expect_exit 0 "$task_tmp/sky-full" test
  grep -Fq '2 passed, 0 failed' "$task_tmp/stdout"
)

# The quick-start fixtures are extracted from the page itself, not copies.
mkdir quick-start
cd quick-start
guides="$repo/docs/website/src/content/docs"
greeting_file() {
  awk -v title="title=\"$2\"" '
    $1 == "```starlark" && $2 == title { copy = 1; next }
    copy && $0 == "```" { exit }
    copy { print }
  ' "$guides/$1.mdx"
}
for name in hello.star hello_test.star; do
  greeting_file getting-started/quick-start "$name" >"./$name"
  test -s "$name"
  diff -u "$name" "../starter/$name"
  diff -u "$name" "../bundled/$name"
  greeting_file coverage/getting-started "$name" | diff -u "$name" -
done
for command in 'repl hello.star' 'fmt -check hello.star' 'lint hello.star' 'test'; do
  grep -Fxq "sky $command" "$guides/getting-started/quick-start.mdx"
done
expect_exit 0 sky repl hello.star
grep -Fxq 'Hello, Sky!' "$task_tmp/stdout"
expect_exit 0 sky fmt -check hello.star
expect_exit 0 sky lint hello.star
expect_exit 0 sky test
grep -Fq '2 passed, 0 failed' "$task_tmp/stdout"
# A change to the fallback breaks only the empty-name test; restoring it repairs it.
sed 's/Hello, World!/Hello, friend!/' hello.star >hello-broken.star
mv hello.star hello-original.star
mv hello-broken.star hello.star
expect_exit 1 sky test
grep -Fq 'PASS  test_greet' "$task_tmp/stdout"
grep -Fxq 'FAIL  test_greet_empty' "$task_tmp/stdout"
grep -Fq '1 passed, 1 failed, 2 total' "$task_tmp/stdout"
mv hello-original.star hello.star
expect_exit 0 sky test
grep -Fq '2 passed, 0 failed' "$task_tmp/stdout"
expect_exit 0 skyfmt -check hello.star
expect_exit 0 skylint hello.star
expect_exit 0 skytest
grep -Fq 'PASS  test_greet' "$task_tmp/stdout"
grep -Fq 'PASS  test_greet_empty' "$task_tmp/stdout"

# Reuse both Quick Start files to run one test, then both, with the bundle.
lesson=docs/website/src/content/docs/coverage/getting-started.mdx
grep -Fxq 'sky test -coverage -coverage-source -coverprofile before.json hello_test.star::test_greet' "$repo/$lesson"
grep -Fxq 'sky test -coverage -coverage-source -coverprofile after.json hello_test.star' "$repo/$lesson"
mv "$task_tmp/sky-full" ./sky
PATH=/usr/bin:/bin expect_exit 0 ./sky test -coverage -coverage-source -coverprofile before.json hello_test.star::test_greet
grep -Fq '1 passed, 0 failed' "$task_tmp/stdout"
PATH=/usr/bin:/bin expect_exit 0 ./sky cov -v before.json
grep -Fxq '  Missing: 6' "$task_tmp/stdout"
grep -Fxq '  Missing: 9' "$task_tmp/stdout"
grep -Fq '80.0% (8/10 lines)' "$task_tmp/stdout"
PATH=/usr/bin:/bin expect_exit 0 ./sky test -coverage -coverage-source -coverprofile after.json hello_test.star
grep -Fq '2 passed, 0 failed' "$task_tmp/stdout"
PATH=/usr/bin:/bin expect_exit 0 ./sky cov -v after.json
grep -Fq '100.0% (10/10 lines)' "$task_tmp/stdout"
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
