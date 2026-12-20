#!/usr/bin/env bash
# Regenerate or check the Go source used by plain Go builds.
set -euo pipefail

if [[ $# != 1 || ($1 != check && $1 != generate) ]]; then
  echo "Usage: $0 {check|generate}" >&2
  exit 2
fi

cd "$(dirname "$0")/../.."
proto=internal/starlark/builtins/proto/builtins.proto
generated=${proto%.proto}.pb.go
protoc_version=33.4    # Keep in sync with MODULE.bazel.
plugin_version=1.36.11 # Keep in sync with go.mod.

# Fail explicitly if a dependency bump changes the intended generator.
if ! grep -Fxq 'bazel_dep(name = "protobuf", version = "'"$protoc_version"'")' MODULE.bazel; then
  echo "Update protoc_version and release checksums in $0 to match MODULE.bazel" >&2
  exit 1
fi
if ! awk -v version="v$plugin_version" '$1 == "google.golang.org/protobuf" && $2 == version { found = 1 } END { exit !found }' go.mod; then
  echo "Update plugin_version and release checksums in $0 to match go.mod" >&2
  exit 1
fi

# Official release asset SHA-256 digests from the respective GitHub releases.
case "$(uname -s)/$(uname -m)" in
  Linux/aarch64 | Linux/arm64)
    protoc_asset=linux-aarch_64
    protoc_sha=15aa988f4a6090636525ec236a8e4b3aab41eef402751bd5bb2df6afd9b7b5a5
    plugin_asset=linux.arm64
    plugin_sha=8760755b06cbfe6e64478bbe16b60e518d89d059ccaf667df05398d19636cbad
    ;;
  Linux/x86_64)
    protoc_asset=linux-x86_64
    protoc_sha=c0040ea9aef08fdeb2c74ca609b18d5fdbfc44ea0042fcfbfb38860d35f7dd66
    plugin_asset=linux.amd64
    plugin_sha=6ad8f8fc11b96dc4deb176f7ee84af40e15d32e4608594bcc3534b7824a3dc71
    ;;
  Darwin/arm64)
    protoc_asset=osx-aarch_64
    protoc_sha=726297dcfed58592fd35620a5a6246ae020c39e88f3fd4cb1827df7bcf3dfcf1
    plugin_asset=darwin.arm64
    plugin_sha=31a1c65833213a925f6771dd84b749ac5b3f4de30be3694d8ec19e23fc44acbf
    ;;
  Darwin/x86_64)
    protoc_asset=osx-x86_64
    protoc_sha=a49bec10d039e902d3b43e49938c42526f90011467609864fa6386ac4014da58
    plugin_asset=darwin.amd64
    plugin_sha=e41b9fc3e6b80a943caee6736f8f764e1059fb6ff9ef4f423b62645a9abc8f9f
    ;;
  *)
    echo "Unsupported system: $(uname -s)/$(uname -m)" >&2
    exit 1
    ;;
esac

umask 077
scratch=$(mktemp -d "${SKY_CI_SCRATCH:-${TMPDIR:-/tmp}}/builtins-proto.XXXXXX")
trap 'rm -rf "$scratch"' EXIT

download() {
  local url=$1 sha=$2 destination=$3
  curl --fail --silent --show-error --location "$url" --output "$destination"
  if command -v sha256sum >/dev/null 2>&1; then
    printf '%s  %s\n' "$sha" "$destination" | sha256sum -c -
  else
    printf '%s  %s\n' "$sha" "$destination" | shasum -a 256 -c -
  fi
}

download "https://github.com/protocolbuffers/protobuf/releases/download/v$protoc_version/protoc-$protoc_version-$protoc_asset.zip" \
  "$protoc_sha" "$scratch/protoc.zip"
download "https://github.com/protocolbuffers/protobuf-go/releases/download/v$plugin_version/protoc-gen-go.v$plugin_version.$plugin_asset.tar.gz" \
  "$plugin_sha" "$scratch/plugin.tar.gz"

unzip -q "$scratch/protoc.zip" -d "$scratch/protoc"
tar -xzf "$scratch/plugin.tar.gz" -C "$scratch" protoc-gen-go
mkdir "$scratch/output"
"$scratch/protoc/bin/protoc" \
  --plugin="protoc-gen-go=$scratch/protoc-gen-go" \
  --go_out="$scratch/output" --go_opt=paths=source_relative "$proto"

if [[ $1 == generate ]]; then
  cp "$scratch/output/$generated" "$generated"
else
  # Only these two version comments may differ from older generated files.
  normalize() {
    sed '3,4 { /^\/\/ [[:blank:]]*protoc\(-gen-go\)\{0,1\}[[:blank:]]*v[0-9][0-9.]*$/d; }' "$1"
  }
  normalize "$generated" >"$scratch/checked-in.normalized"
  normalize "$scratch/output/$generated" >"$scratch/generated.normalized"
  if ! diff -u "$scratch/checked-in.normalized" "$scratch/generated.normalized"; then
    echo "Stale generated builtins protobuf. Run: bash .github/scripts/builtins-proto.sh generate" >&2
    exit 1
  fi
fi
