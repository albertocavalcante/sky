#!/usr/bin/env bash
# Run from a clean committed checkout on Linux with the pinned Bazel binary.
# Output only the two review artifacts; the caller applies them after review.
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "usage: $0 <new-artifact-directory>" >&2
  exit 2
fi
out=$1
if [[ -e $out ]]; then
  echo "artifact directory already exists: $out" >&2
  exit 2
fi
if [[ $(uname -s) != Linux ]]; then
  echo "Bazel binary verification currently supports Linux only" >&2
  exit 1
fi
case $(uname -m) in
  x86_64) expected=c44a93f25398c68f904fa1d19b61d321de6c0d2f09dca375d7bc0dc9b9428403 ;;
  aarch64) expected=cab23c59d3d39c5e5382f12cd116b47445afdff9813516c18ae3ee8836b3037f ;;
  *)
    echo "unsupported Linux architecture" >&2
    exit 1
    ;;
esac
bazel_bin=$(command -v bazel)
bazel_bin=$(cd "$(dirname "$bazel_bin")" && pwd -P)/$(basename "$bazel_bin")
actual=$(sha256sum "$bazel_bin")
if [[ ${actual%% *} != "$expected" ]]; then
  echo "Bazel binary does not match the pinned Bazel 9.0.0 release" >&2
  exit 1
fi
if [[ $("$bazel_bin" --version) != 'bazel 9.0.0' ]]; then
  echo "unexpected Bazel version" >&2
  exit 1
fi
root=$(git rev-parse --show-toplevel)
if [[ $(cat "$root/.bazelversion") != 9.0.0 ]]; then
  echo "unexpected repository Bazel pin" >&2
  exit 1
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/source"
git -C "$root" archive HEAD | tar -x -C "$work/source"
(
  cd "$work/source"
  "$bazel_bin" --batch --output_user_root="$work/bazel-cache" --host_jvm_args=-Xmx2g info build-language >"$work/build-language.pb"
  go run ./tools/extract-bazel-builtins -input "$work/build-language.pb" \
    -base internal/starlark/builtins/loader/data/proto/bazel_build.pb \
    -output internal/starlark/builtins/loader/data/proto
  (cd internal/starlark/dialects/predeclared && go generate)
)
mkdir "$out"
cp "$work/source/internal/starlark/builtins/loader/data/proto/bazel_build.pb" "$out/bazel_build.pb"
cp "$work/source/internal/starlark/dialects/predeclared/native_rules.go" "$out/native_rules.go"
