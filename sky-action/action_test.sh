#!/usr/bin/env bash
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin"
cat >"$tmp/bin/skytest" <<'STUB'
#!/usr/bin/env bash
printf '<%s>\n' "$@" >"$TEST_ARGS"
printf '{}\n'
STUB
cat >"$tmp/bin/sky-ci" <<'STUB'
#!/usr/bin/env bash
cat >/dev/null
printf '<%s>\n' "$@" >"$CI_ARGS"
STUB
chmod +x "$tmp/bin/skytest" "$tmp/bin/sky-ci"
export PATH="$tmp/bin:$PATH" TEST_ARGS="$tmp/test-args" CI_ARGS="$tmp/ci-args"
export INPUT_RECURSIVE=true INPUT_FAIL_FAST=false INPUT_COVERAGE=false INPUT_COVERAGE_THRESHOLD=''
export INPUT_ANNOTATIONS=true INPUT_SUMMARY=true INPUT_PATH="some path;\$(bad)"
awk '/^    - name: Run tests$/ { step=1 } step && /^      run: \|$/ { run=1; next } run && /^branding:/ { exit } run { sub(/^        /, ""); print }' "$here/action.yml" >"$tmp/run.sh"
[[ -s "$tmp/run.sh" ]]
awk -v "want=    default: ''" '/^  timeout:$/ { in_timeout=1; next } in_timeout && /^    default:/ { if ($0 != want) exit 1; found=1; exit } END { if (!found) exit 1 }' "$here/action.yml"
INPUT_TIMEOUT='' bash "$tmp/run.sh"
if grep -q '^<-timeout=' "$TEST_ARGS"; then
  echo 'empty timeout overrides config' >&2
  exit 1
fi
grep -Fxq "<some path;\$(bad)>" "$TEST_ARGS"
INPUT_TIMEOUT='2m' bash "$tmp/run.sh"
grep -Fxq '<-timeout=2m>' "$TEST_ARGS"
echo 'action flags passed'
