#!/usr/bin/env bash
# Copyright 2026 Alberto Cavalcante. See LICENSE for licensing terms.
# Fixture tests for package-release.sh.
set -euo pipefail

script=$(cd -- "$(dirname -- "$0")" && pwd)/package-release.sh
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
fail() {
  echo "$*" >&2
  exit 1
}

for platform in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64; do
  dir=$root/in/sky-v1-$platform
  mkdir -p "$dir"
  suffix=
  [[ $platform != windows-* ]] || suffix=.exe
  # Downloaded artifacts have no executable bit.
  for tool in sky sky_full skyfmt sky-ci; do echo "$tool $platform" >"$dir/$tool-$platform$suffix"; done
  echo licence >"$dir/LICENSE"
  echo notices >"$dir/ThirdPartyNotices.txt"
  (cd "$dir" && sha256sum ./* >"$root/sums" && mv "$root/sums" "checksums-$platform.txt")
done

"$script" "$root/in" "$root/out"
cd "$root/out"
[[ $(find . -type f | wc -l) -eq 11 ]] || fail "want 10 archives and checksums.txt: $(find . -type f)"
sha256sum --quiet -c checksums.txt
for archive in *.tar.gz; do tar -xzf "$archive"; done
for archive in *.zip; do unzip -q "$archive"; done

[[ $(cat sky-linux-amd64/sky) == 'sky_full linux-amd64' ]] || fail 'sky must be the full build'
[[ $(cat sky-windows-amd64/sky.exe) == 'sky_full windows-amd64' ]] || fail 'sky.exe must be the full build'
[[ $(cat sky-tools-darwin-arm64/sky) == 'sky darwin-arm64' ]] || fail 'sky-tools has the wrong sky'
[[ -x sky-linux-amd64/sky && -x sky-tools-linux-amd64/sky-ci ]] || fail 'programs must be executable'
[[ $(find sky-tools-linux-arm64 -type f | wc -l) -eq 5 ]] || fail 'sky-tools must have 3 programs and 2 licence files'
for dir in */; do
  [[ -f $dir/LICENSE && -f $dir/ThirdPartyNotices.txt ]] || fail "$dir lacks its licences"
done

echo changed >>"$root/in/sky-v1-linux-amd64/skyfmt-linux-amd64"
if "$script" "$root/in" "$root/changed" 2>/dev/null; then fail 'accepted a changed binary'; fi
rm -r "$root/in/sky-v1-linux-amd64"
if "$script" "$root/in" "$root/missing" 2>/dev/null; then fail 'accepted a missing platform'; fi
echo 'package-release: ok'
