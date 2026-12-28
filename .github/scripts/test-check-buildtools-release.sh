#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
checker="$script_dir/check-buildtools-release.sh"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

cat >"$tmp_dir/go.mod" <<'EOF'
module example.com/test

go 1.26

require (
	github.com/bazel-contrib/buildtools/v10 v10.3.0
)
EOF

# 1. Exact match succeeds.
bash "$checker" --go-mod "$tmp_dir/go.mod" --latest-tag v10.3.0 >/dev/null

# 2. Older upstream tag succeeds.
bash "$checker" --go-mod "$tmp_dir/go.mod" --latest-tag v10.2.9 >/dev/null

# 3. Newer patch/minor/major tags fail with exit 1.
for tag in v10.3.1 v10.4.0 v11.0.0; do
  set +e
  out="$(bash "$checker" --go-mod "$tmp_dir/go.mod" --latest-tag "$tag" 2>&1)"
  code=$?
  set -e
  if [[ "$code" -ne 1 ]]; then
    echo "FAIL: expected exit 1 for $tag, got $code ($out)" >&2
    exit 1
  fi
  if [[ "$out" != *"$tag"* ]]; then
    echo "FAIL: output did not mention $tag: $out" >&2
    exit 1
  fi
done

# 4. Missing pin fails with exit 2.
printf 'module example.com/empty\n' >"$tmp_dir/empty.mod"
set +e
bash "$checker" --go-mod "$tmp_dir/empty.mod" --latest-tag v10.3.0 >/dev/null 2>&1
code=$?
set -e
if [[ "$code" -ne 2 ]]; then
  echo "FAIL: expected exit 2 for missing pin, got $code" >&2
  exit 1
fi

# 5. Invalid release tags must not produce a successful comparison.
for tag in unexpected v10.3.0junk v10.3 v10.3.01; do
  code=0
  out="$(bash "$checker" --go-mod "$tmp_dir/go.mod" --latest-tag "$tag" 2>&1)" || code=$?
  if [[ "$code" -ne 2 || "$out" == *"up to date"* ]]; then
    echo "FAIL: invalid tag $tag returned $code ($out)" >&2
    exit 1
  fi
done

echo "PASS: check-buildtools-release.sh self-tests"
