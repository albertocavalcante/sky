#!/usr/bin/env bash
# Meta Buck2 release 2026-12-15, tag commit 5dfdf1e344924cf034eeb3ef0352ad3ae6659022.
set -euo pipefail
umask 077
if [[ $# -ne 1 || -z $1 ]]; then
  echo 'usage: fetch-starlark-fmt.sh DEST_DIR' >&2
  exit 2
fi
case "$(uname -s)-$(uname -m)" in
  Linux-x86_64)
    target=x86_64-unknown-linux-gnu
    want=a7ad7477ca7f7e6b41e4c69da426e9055523961bf3f714a55b4799c48bee2125
    ;;
  Linux-aarch64 | Linux-arm64)
    target=aarch64-unknown-linux-gnu
    want=6aa5b94696b54f7df16f6905da9f06684ecbb044ef958eb18689536b58f76cbe
    ;;
  Darwin-arm64)
    target=aarch64-apple-darwin
    want=4116f62d9f14b49ebe2217a5a31ddb428e6cb981db5d9c833d4eda2fd71683aa
    ;;
  Darwin-x86_64)
    target=x86_64-apple-darwin
    want=e7e05b56decd9bbbdea79d2c26c792bfb9662f74302f7ad037d373cb8574bf2d
    ;;
  *)
    echo "no pinned starlark_fmt for $(uname -s)-$(uname -m)" >&2
    exit 1
    ;;
esac
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}
command -v zstd >/dev/null || {
  echo 'zstd is required' >&2
  exit 1
}
mkdir -p -- "$1"
dest=$1
archive="$dest/starlark_fmt-$target-2026-12-15.zst"
binary="$dest/starlark_fmt-$target-2026-12-15"
tmp=$(mktemp "$dest/.starlark-fmt.XXXXXX")
tmpbin=$(mktemp "$dest/.starlark-fmt-bin.XXXXXX")
trap 'rm -f -- "$tmp" "$tmpbin"' EXIT
if [[ ! -f $archive || $(sha256_of "$archive") != "$want" ]]; then
  curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 --retry 3 \
    "https://github.com/meta/buck2/releases/download/2026-12-15/starlark_fmt-$target.zst" --output "$tmp"
  if [[ $(sha256_of "$tmp") != "$want" ]]; then
    echo "checksum mismatch for starlark_fmt-$target" >&2
    exit 1
  fi
  mv -- "$tmp" "$archive"
fi
zstd -dqf -o "$tmpbin" -- "$archive"
chmod 700 "$tmpbin"
mv -- "$tmpbin" "$binary"
echo "$binary"
