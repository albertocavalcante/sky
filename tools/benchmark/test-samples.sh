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
  echo 'missed regression' >&2
  exit 1
fi
sed '$d' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed incomplete sample' >&2
  exit 1
fi
sed 's/8 B\/op/NaN B\/op/' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed malformed sample' >&2
  exit 1
fi
sed 's/goarch: amd64/goarch: arm64/' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed architecture mismatch' >&2
  exit 1
fi
sed 's/100 ns\/op/1e999 ns\/op/' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed numeric overflow' >&2
  exit 1
fi
sed 's/BenchmarkOne/BenchmarkOther/' "$tmp/base" >"$tmp/new"
if check >/dev/null 2>&1; then
  echo 'missed workload mismatch' >&2
  exit 1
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

# Only unchanged packages are comparable; changed/new/deleted packages are reported.
cat >"$tmp/base.manifest" <<'DATA'
internal/starlark/changed	aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa	internal/starlark/changed/x_test.go
internal/starlark/deleted	aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa	internal/starlark/deleted/x_test.go
internal/starlark/same	aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa	internal/starlark/same/x_test.go
DATA
cat >"$tmp/new.manifest" <<'DATA'
internal/starlark/changed	bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb	internal/starlark/changed/x_test.go
internal/starlark/new	aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa	internal/starlark/new/x_test.go
internal/starlark/same	aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa	internal/starlark/same/x_test.go
DATA
awk -v report="$tmp/cohort-report" -f "$here/select-cohort.awk" "$tmp/base.manifest" "$tmp/new.manifest" >"$tmp/cohort"
[ "$(cat "$tmp/cohort")" = 'github.com/albertocavalcante/sky/internal/starlark/same' ]
for expected in 'changed internal/starlark/changed' 'base-only internal/starlark/deleted' 'candidate-only internal/starlark/new' 'matched internal/starlark/same'; do
  grep -Fx "$expected" "$tmp/cohort-report" >/dev/null
done

cat >"$tmp/mixed" <<'DATA'
goos: linux
goarch: amd64
pkg: github.com/albertocavalcante/sky/internal/starlark/same
BenchmarkSame 10 100 ns/op 8 B/op 1 allocs/op
BenchmarkSame 10 100 ns/op 8 B/op 1 allocs/op
BenchmarkSame 10 100 ns/op 8 B/op 1 allocs/op
pkg: github.com/albertocavalcante/sky/internal/starlark/new
BenchmarkNew 10 100 ns/op 8 B/op 1 allocs/op
BenchmarkNew 10 100 ns/op 8 B/op 1 allocs/op
BenchmarkNew 10 100 ns/op 8 B/op 1 allocs/op
DATA
awk -f "$here/filter-samples.awk" "$tmp/cohort" "$tmp/mixed" >"$tmp/filtered"
if grep -q BenchmarkNew "$tmp/filtered"; then
  echo 'failed to filter unmatched package' >&2
  exit 1
fi
awk -v samples=3 -v threshold=1.3 -f "$here/check-samples.awk" "$tmp/filtered" "$tmp/filtered" >/dev/null
sed '/BenchmarkSame/{x;/./{x;d;};x;h;}' "$tmp/filtered" >"$tmp/partial"
if awk -v samples=3 -v threshold=1.3 -f "$here/check-samples.awk" "$tmp/filtered" "$tmp/partial" >/dev/null 2>&1; then
  echo 'accepted partial matched samples' >&2
  exit 1
fi

sed 's/BenchmarkNew 10 100 ns\/op/BenchmarkNew 10 NaN ns\/op/' "$tmp/mixed" >"$tmp/bad-candidate"
if awk -v samples=3 -v threshold=0 -f "$here/check-samples.awk" "$tmp/bad-candidate" "$tmp/bad-candidate" >/dev/null 2>&1; then
  echo 'accepted malformed unmatched candidate samples' >&2
  exit 1
fi
: >"$tmp/empty.manifest"
awk -v report="$tmp/empty-report" -f "$here/select-cohort.awk" "$tmp/empty.manifest" "$tmp/new.manifest" >"$tmp/empty-cohort"
if [ -s "$tmp/empty-cohort" ]; then
  echo 'expected inconclusive empty cohort' >&2
  exit 1
fi

# A candidate package must produce benchmark rows even when excluded from comparison.
cp "$tmp/mixed" "$tmp/complete-candidate"
cat >>"$tmp/complete-candidate" <<'DATA'
pkg: github.com/albertocavalcante/sky/internal/starlark/changed
BenchmarkChanged 10 100 ns/op 8 B/op 1 allocs/op
DATA
awk -f "$here/check-package-coverage.awk" "$tmp/new.manifest" "$tmp/complete-candidate"
awk -f "$here/check-package-coverage.awk" "$tmp/new.manifest" "$tmp/mixed" >/dev/null 2>&1 && {
  echo 'accepted candidate missing a whole benchmark package' >&2
  exit 1
}

cat >"$tmp/declared" <<'DATA'
github.com/albertocavalcante/sky/internal/starlark/same	BenchmarkSame
github.com/albertocavalcante/sky/internal/starlark/new	BenchmarkNew
DATA
awk -f "$here/check-declarations.awk" "$tmp/declared" "$tmp/mixed"
printf '%s\n' 'github.com/albertocavalcante/sky/internal/starlark/new	BenchmarkAbsent' >>"$tmp/declared"
if awk -f "$here/check-declarations.awk" "$tmp/declared" "$tmp/mixed" >/dev/null 2>&1; then
  echo 'accepted missing top-level benchmark' >&2
  exit 1
fi

cp "$tmp/mixed" "$tmp/skipped"
printf '%s\n' '--- SKIP: BenchmarkAbsent (0.00s)' >>"$tmp/skipped"
if awk -f "$here/check-declarations.awk" "$tmp/declared" "$tmp/skipped" >/dev/null 2>&1; then
  echo 'skip must be inconclusive' >&2
  exit 1
else
  status=$?
  if [ "$status" -ne 3 ]; then
    echo "unexpected skip status $status" >&2
    exit 1
  fi
fi

# A skipped child is inconclusive even when a sibling has samples.
sed '$d' "$tmp/declared" >"$tmp/declared-complete"
awk '{print} /^BenchmarkSame/ && !seen++ {print "--- SKIP: BenchmarkSame/slow (0.00s)"}' "$tmp/mixed" >"$tmp/mixed-skip"
if awk -f "$here/check-declarations.awk" "$tmp/declared-complete" "$tmp/mixed-skip" >/dev/null 2>&1; then
  echo 'accepted skipped subbenchmark with sampled sibling' >&2
  exit 1
else
  status=$?
  if [ "$status" -ne 3 ]; then
    echo "unexpected mixed skip status $status" >&2
    exit 1
  fi
fi
printf '%s\n' 'benchmark sample checks passed'
