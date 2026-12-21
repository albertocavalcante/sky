#!/usr/bin/env bash
# Fail closed when benchmark tests or their package fixtures change.
set -euo pipefail
root=${1:?workspace root required}
root=$(cd "$root" && pwd -P)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
declare -A packages=()
find "$root/internal/starlark" "$root/internal/types" -type f -name '*_test.go' -print0 >"$tmp/list"
while IFS= read -r -d '' file; do
  if grep -Eq '^func Benchmark[[:alnum:]_]*\(' "$file"; then
    packages["$(dirname "$file")"]=1
  fi
done <"$tmp/list"
if ((${#packages[@]} == 0)); then
  echo 'no benchmark packages found' >&2
  exit 1
fi
for dir in "${!packages[@]}"; do
  find "$dir" -maxdepth 1 -type f -name '*_test.go' -print0 >"$tmp/list"
  while IFS= read -r -d '' file; do
    rel=${file#"$root/"}
    if [[ $rel == *$'\n'* || $rel == *$'\r'* ]]; then
      echo 'unsupported newline in benchmark input path' >&2
      exit 1
    fi
    sum=$(shasum -a 256 <"$file")
    printf '%s %s\n' "${sum%% *}" "$rel"
  done <"$tmp/list"
  if [[ -d $dir/testdata ]]; then
    find "$dir/testdata" -type f -print0 >"$tmp/list"
    while IFS= read -r -d '' file; do
      rel=${file#"$root/"}
      if [[ $rel == *$'\n'* || $rel == *$'\r'* ]]; then
        echo 'unsupported newline in benchmark input path' >&2
        exit 1
      fi
      sum=$(shasum -a 256 <"$file")
      printf '%s %s\n' "${sum%% *}" "$rel"
    done <"$tmp/list"
  fi
done | LC_ALL=C sort
