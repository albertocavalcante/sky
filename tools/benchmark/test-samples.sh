#!/bin/sh
set -eu
here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
cat >"$tmp/base" <<'DATA'
goos: linux
goarch: amd64
pkg: example/pkg
BenchmarkOne 10 100 ns/op 8 B/op 1 allocs/op
BenchmarkOne 10 100 ns/op 8 B/op 1 allocs/op
BenchmarkOne 10 100 ns/op 8 B/op 1 allocs/op
DATA
cp "$tmp/base" "$tmp/new"
check() { awk -v samples=3 -v threshold=1.3 -f "$here/check-samples.awk" "$tmp/base" "$tmp/new"; }
check >/dev/null
sed 's/100 ns\/op/131 ns\/op/' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed regression' >&2; exit 1
fi
sed '$d' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed incomplete sample' >&2; exit 1
fi
sed 's/8 B\/op/NaN B\/op/' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed malformed sample' >&2; exit 1
fi
sed 's/goarch: amd64/goarch: arm64/' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed architecture mismatch' >&2; exit 1
fi
sed 's/100 ns\/op/1e999 ns\/op/' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed numeric overflow' >&2; exit 1
fi
sed 's/BenchmarkOne/BenchmarkOther/' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed workload mismatch' >&2; exit 1
fi
mkdir -p "$tmp/left/internal/starlark/pkg/testdata" "$tmp/left/internal/types"
printf 'package p\nfunc BenchmarkX(b *testing.B) {}\n' >"$tmp/left/internal/starlark/pkg/bench_test.go"
printf 'fixture\n' >"$tmp/left/internal/starlark/pkg/testdata/input"
cp -R "$tmp/left" "$tmp/right"
bash "$here/workload-manifest.sh" "$tmp/left" >"$tmp/left.manifest"
bash "$here/workload-manifest.sh" "$tmp/right" >"$tmp/right.manifest"
cmp "$tmp/left.manifest" "$tmp/right.manifest"
printf 'changed\n' >"$tmp/right/internal/starlark/pkg/testdata/input"
bash "$here/workload-manifest.sh" "$tmp/right" >"$tmp/right.manifest"
if cmp -s "$tmp/left.manifest" "$tmp/right.manifest"; then
  echo 'missed changed workload fixture' >&2
  exit 1
fi
printf '%s\n' 'benchmark sample checks passed'
