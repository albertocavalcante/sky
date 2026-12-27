#!/usr/bin/env bash
# Read only a pinned Bazel distribution. Do not start a Bazel server.
set -euo pipefail
if [[ $# != 2 || -e $2 ]]; then
  echo "usage: $0 <Bazel 9.0.0 release binary> <new output directory>" >&2
  exit 2
fi
root=$(cd "$(dirname "$0")/../.." && pwd)
[[ $(cat "$root/.bazelversion") == 9.0.0 ]] || {
  echo "unexpected Bazel pin" >&2
  exit 1
}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp "$1" "$work/bazel"
digest=$(shasum -a 256 "$work/bazel")
# Bazel 9.0.0 darwin-arm64, linux-arm64 and linux-x86_64 respectively.
case ${digest%% *} in
  2c3cce548a4b6a97a2a5267712187b784b52714c4a2b0613e7386b15669d783c | \
    cab23c59d3d39c5e5382f12cd116b47445afdff9813516c18ae3ee8836b3037f | \
    c44a93f25398c68f904fa1d19b61d321de6c0d2f09dca375d7bc0dc9b9428403) ;;
  *)
    echo "unrecognized Bazel 9.0.0 distribution" >&2
    exit 1
    ;;
esac
unzip -p "$work/bazel" A-server.jar >"$work/A-server.jar"
java -Xmx256m -cp "$work/A-server.jar" "$root/tools/extract-bazel-builtins/BazelApi.java" "$work"
schema=internal/starlark/builtins/proto/builtins.proto
for kind in bazel_bzl bazel_module; do
  protoc -I "$root" --encode=sky.builtins.Builtins "$schema" <"$work/$kind.txt" >"$work/$kind.pb"
  test -s "$work/$kind.pb"
done
mkdir "$2"
cp "$work/bazel_bzl.pb" "$work/bazel_module.pb" "$2/"
