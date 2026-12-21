#!/bin/sh
set -eu
root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
workflow="$root/.github/workflows/benchmark.yml"
if grep -Eq 'candidate/(tools/benchmark|\.github/actions)/' "$workflow"; then
  echo 'benchmark harness must not come from the candidate checkout' >&2
  exit 1
fi
grep -Fq "ref: \${{ github.sha }}" "$workflow"
grep -Fq 'path: harness' "$workflow"
grep -Fq 'sh harness/tools/benchmark/test-samples.sh' "$workflow"
grep -Fq "test \"\$(git -C harness rev-parse HEAD)\" = \"\$HARNESS_SHA\"" "$workflow"
