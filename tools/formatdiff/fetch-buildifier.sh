#!/usr/bin/env bash
# Copyright 2026 Alberto Cavalcante.
# See LICENSE for licensing terms.
#
# Download the pinned buildifier release binary into DEST_DIR, verify its
# SHA-256 and print the verified binary's path. Fails closed: a missing
# platform, a failed download or a checksum mismatch removes the file and
# exits non-zero. An unverified binary is never left in place or executed.
#
# The version matches the github.com/bazelbuild/buildtools module in go.mod
# (a v8.2.1-era pseudo-version; v8.5.1 is the nearest v8.x release after it).
# Checksums are the sha256 digests GitHub records for the official release
# assets of https://github.com/bazelbuild/buildtools/releases/tag/v8.5.1
# (gh api repos/bazelbuild/buildtools/releases/tags/v8.5.1).
#
# The harness's buildtools column shares this oracle's library, so a full match
# is expected there; it mainly detects version drift between go.mod's buildtools
# and this pin. The cst column is the real signal.
set -euo pipefail
umask 077

readonly version=v8.5.1

if [[ $# -ne 1 || -z $1 ]]; then
  echo "usage: fetch-buildifier.sh DEST_DIR" >&2
  exit 2
fi
dest=$1

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64)
    asset=buildifier-linux-amd64
    want=887377fc64d23a850f4d18a077b5db05b19913f4b99b270d193f3c7334b5a9a7
    ;;
  Linux-aarch64 | Linux-arm64)
    asset=buildifier-linux-arm64
    want=947bf6700d708026b2057b09bea09abbc3cafc15d9ecea35bb3885c4b09ccd04
    ;;
  Darwin-arm64)
    asset=buildifier-darwin-arm64
    want=62836a9667fa0db309b0d91e840f0a3f2813a9c8ea3e44b9cd58187c90bc88ba
    ;;
  Darwin-x86_64)
    asset=buildifier-darwin-amd64
    want=31de189e1a3fe53aa9e8c8f74a0309c325274ad19793393919e1ca65163ca1a4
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
  "https://github.com/bazelbuild/buildtools/releases/download/$version/$asset" \
  --output "$tmp"
got=$(sha256_of "$tmp")
if [[ $got != "$want" ]]; then
  echo "checksum mismatch for $asset $version: got $got, want $want" >&2
  exit 1
fi
chmod 700 "$tmp"
mv -- "$tmp" "$final"
echo "$final"
