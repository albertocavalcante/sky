#!/usr/bin/env bash
# Copyright 2026 Alberto Cavalcante.
# See LICENSE for licensing terms.
#
# Installs D2 for the documentation build (astro-d2 shells out to `d2`).
# SHA-256 pins are the digests of the official release assets at
# https://github.com/terrastruct/d2/releases/tag/v0.10.1 and were verified by
# downloading each asset. Update the version and both digests together.
set -euo pipefail
umask 077

if [[ ${RUNNER_OS:-} != Linux ]]; then
  echo "verified D2 installer requires Linux" >&2
  exit 1
fi
sky_version=0.10.1
case "${RUNNER_ARCH:-}" in
  ARM64)
    sky_arch=arm64
    sky_sha=028c6712ea58c40a909b448f1bbfa9fead88a07f16480bee3f6ed6db53ce2c8e
    ;;
  X64)
    sky_arch=amd64
    sky_sha=4a1660ec19c85ff359e7345524f4707bd9884fd891daeea656f5ff8640956403
    ;;
  *)
    echo "unsupported runner architecture: ${RUNNER_ARCH:-unset}" >&2
    exit 1
    ;;
esac
: "${GITHUB_PATH:?GITHUB_PATH is required}"
: "${RUNNER_TEMP:?RUNNER_TEMP is required}"

sky_scratch=$(mktemp -d "$RUNNER_TEMP/sky-d2.XXXXXX")
trap 'rm -rf -- "$sky_scratch"' EXIT
sky_name="d2-v${sky_version}-linux-${sky_arch}"
curl --fail --silent --show-error --location \
  "https://github.com/terrastruct/d2/releases/download/v${sky_version}/${sky_name}.tar.gz" \
  --output "$sky_scratch/d2.tar.gz"
printf '%s  %s\n' "$sky_sha" "$sky_scratch/d2.tar.gz" | sha256sum --check --status
tar -xzf "$sky_scratch/d2.tar.gz" -C "$sky_scratch" "d2-v${sky_version}/bin/d2"

# Keep the binary after this script's scratch directory is removed.
sky_bin=$(mktemp -d "$RUNNER_TEMP/sky-d2-bin.XXXXXX")
install -m 755 "$sky_scratch/d2-v${sky_version}/bin/d2" "$sky_bin/d2"
printf '%s\n' "$sky_bin" >>"$GITHUB_PATH"
"$sky_bin/d2" --version
