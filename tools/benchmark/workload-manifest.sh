#!/usr/bin/env bash
# Record each benchmark package's tests and fixture inputs.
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
for dir in "${!packages[@]}"; do
  package=${dir#"$root/"}
  if [[ $package == *[[:space:]]* ]]; then
    echo 'unsupported whitespace in benchmark package path' >&2
    exit 1
  fi
  find "$dir" -maxdepth 1 -type f -name '*_test.go' -print0 >"$tmp/list"
  while IFS= read -r -d '' file; do
    rel=${file#"$root/"}
    if [[ $rel == *$'\n'* || $rel == *$'\r'* ]]; then
      echo 'unsupported newline in benchmark input path' >&2
      exit 1
    fi
    sum=$(shasum -a 256 <"$file")
    printf '%s\t%s\t%s\n' "$package" "${sum%% *}" "$rel"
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
      printf '%s\t%s\t%s\n' "$package" "${sum%% *}" "$rel"
    done <"$tmp/list"
  fi
done | LC_ALL=C sort
