#!/usr/bin/env bash
# Copyright 2026 Alberto Cavalcante. See LICENSE for licensing terms.
# Usage: package-release.sh SNAPSHOTS OUT
#
# Packs the snapshot of every platform, SNAPSHOTS/*-<os>-<arch>/, into OUT:
#
#   sky-<os>-<arch>        one program with every tool (sky_full, named sky)
#   sky-tools-<os>-<arch>  one program for each tool
#   checksums.txt
#
# Each archive has the licences. The binaries are data here: never run them.
set -euo pipefail

[[ $# == 2 ]] || {
  echo "usage: $0 SNAPSHOTS OUT" >&2
  exit 2
}
snapshots=$(cd -- "$1" && pwd)
mkdir -p "$2"
out=$(cd -- "$2" && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

# pack NAME packs the directory $stage/NAME.
pack() {
  cd "$stage"
  if [[ $1 == *-windows-* ]]; then
    zip -qr "$out/$1.zip" "$1"
  else
    tar -czf "$out/$1.tar.gz" "$1"
  fi
}

for platform in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64; do
  dirs=("$snapshots"/*-"$platform")
  [[ ${#dirs[@]} == 1 && -d ${dirs[0]} ]] || {
    echo "want one snapshot for $platform" >&2
    exit 1
  }
  cd "${dirs[0]}"
  sha256sum --quiet -c "checksums-$platform.txt"

  one=$stage/sky-$platform
  tools=$stage/sky-tools-$platform
  for dir in "$one" "$tools"; do
    mkdir "$dir"
    cp LICENSE ThirdPartyNotices.txt "$dir/"
  done
  suffix=
  [[ $platform != windows-* ]] || suffix=.exe
  for binary in *-"$platform$suffix"; do
    tool=${binary%"-$platform$suffix"}
    if [[ $tool == sky_full ]]; then
      install -m 0755 "$binary" "$one/sky$suffix"
    else
      install -m 0755 "$binary" "$tools/$tool$suffix"
    fi
  done
  [[ -f $one/sky$suffix && -f $tools/sky$suffix ]] || {
    echo "$platform lacks sky or sky_full" >&2
    exit 1
  }
  pack "sky-$platform"
  pack "sky-tools-$platform"
done

cd "$out"
sha256sum -- *.tar.gz *.zip >checksums.txt
