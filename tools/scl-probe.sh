#!/usr/bin/env bash
# Optional live oracle: run with the repository's verified Bazel 9.0.0 binary.
set -euo pipefail
bazel=$(command -v "${BAZEL:-bazel}")
[[ $bazel == /* ]] || bazel=$PWD/$bazel
if [[ $("$bazel" --version) != 'bazel 9.0.0' ]]; then
  echo 'scl probe requires Bazel 9.0.0' >&2
  exit 1
fi
tmp=$(mktemp -d)
cleanup() {
  chmod -R u+w "$tmp"
  rm -rf "$tmp"
}
trap cleanup EXIT
mkdir -p "$tmp/work" "$tmp/output"
cd "$tmp/work"
printf 'module(name = "scl_probe")\n' >MODULE.bazel
printf 'load(":defs.scl", "value")\nexports_files(["value.txt"])\n' >BUILD.bazel
touch value.txt
printf 'visibility("public")\nvalue = struct(a = 1)\n' >defs.scl
run_query() {
  "$bazel" --batch --output_user_root="$tmp/output" query --experimental_enable_scl_dialect --experimental_bzl_visibility //:value.txt
}
if ! run_query >"$tmp/valid.log" 2>&1; then
  cat "$tmp/valid.log" >&2
  echo 'valid .scl fixture failed' >&2
  exit 1
fi
for name in rule json visibilty; do
  printf 'value = %s\n' "$name" >defs.scl
  if run_query >"$tmp/invalid.log" 2>&1; then
    echo "unexpected success for undefined name $name" >&2
    exit 1
  fi
  if ! grep -Fq "name '$name' is not defined" "$tmp/invalid.log"; then
    cat "$tmp/invalid.log" >&2
    echo "failure did not identify undefined name $name" >&2
    exit 1
  fi
done
echo 'Bazel 9 .scl globals probe passed'
