#!/usr/bin/env bash
# Copyright 2026 Alberto Cavalcante.
# See LICENSE for licensing terms.
#
# Download the pinned buildifier release binary into DEST_DIR, verify its
# SHA-256 and print the verified binary's path. Fails closed: a missing
# platform, a failed download or a checksum mismatch removes the file and
# exits non-zero. An unverified binary is never left in place or executed.
#
# The version is that of the github.com/bazel-contrib/buildtools/v10 module in
# go.mod. Change both together.
# Checksums are the sha256 digests GitHub records for the official release
# assets of https://github.com/bazel-contrib/buildtools/releases/tag/v10.3.0
# (gh api repos/bazel-contrib/buildtools/releases/tags/v10.3.0).
#
# The harness's buildtools column shares this oracle's library, so a full match
# is expected there; it mainly detects version drift between go.mod's buildtools
# and this pin. The cst column is the real signal.
set -euo pipefail
umask 077

readonly version=v10.3.0

if [[ $# -ne 1 || -z $1 ]]; then
  echo "usage: fetch-buildifier.sh DEST_DIR" >&2
  exit 2
fi
dest=$1

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64)
    asset=buildifier-linux-amd64
    want=5593d3228f4b1d81a43d6f9672dccd9c09bb760352e5c990250475f03f541e0a
    ;;
  Linux-aarch64 | Linux-arm64)
    asset=buildifier-linux-arm64
    want=fd1aac1714bd0beb9a905b780151e305ec550f0acf2e039677015f06703dea25
    ;;
  Darwin-arm64)
    asset=buildifier-darwin-arm64
    want=acd6c073fe7fba522e01493d624bef9ce10fb9792fc49edf8447a8e17983b2ac
    ;;
  Darwin-x86_64)
    asset=buildifier-darwin-amd64
    want=3a1d2225c7f7c98a0056b854b6bb7dd284d26dc100f49ccdbbc3a68365fcf38c
    ;;
  *)
    echo "no pinned buildifier for $(uname -s)-$(uname -m)" >&2
    exit 1
    ;;
esac

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

mkdir -p -- "$dest"
final="$dest/$asset-$version"

# Reuse a cached binary only after re-verifying it.
if [[ -f $final && $(sha256_of "$final") == "$want" ]]; then
  echo "$final"
  exit 0
fi
rm -f -- "$final"

tmp=$(mktemp "$dest/.download.XXXXXX")
trap 'rm -f -- "$tmp"' EXIT
curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 \
  --retry 3 --connect-timeout 20 --max-time 300 \
  "https://github.com/bazel-contrib/buildtools/releases/download/$version/$asset" \
  --output "$tmp"
got=$(sha256_of "$tmp")
if [[ $got != "$want" ]]; then
  echo "checksum mismatch for $asset $version: got $got, want $want" >&2
  exit 1
fi
chmod 700 "$tmp"
mv -- "$tmp" "$final"
echo "$final"
