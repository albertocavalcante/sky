#!/usr/bin/env bash
# binary-size.sh
#
# Builds every CLI under cmd/ for linux/amd64 with the release flags and
# compares the byte sizes and the linked modules with the checked-in budget
# (.binary-size.json).
#
# Usage:
#   tools/binary-size/binary-size.sh [measure|check|update] [options]
#
# Modes:
#   measure  Print a table of sizes (default).
#   check    Fail when a binary grew past the budget by more than
#            max(5%, 256 KiB). Shrinking past the same threshold only
#            prints a notice asking for a budget update. Also fail when a
#            binary links a module that the budget does not list, or no longer
#            links one that it does. Versions do not count.
#   update   Rewrite the budget file with the measured sizes and modules.
#
# Options:
#   --json FILE     Also write the measured sizes as JSON ({"binaries": {...}, "modules": {...}}).
#   --budget FILE   Budget file (default: .binary-size.json at the repo root).
#   --summary FILE  Append a Markdown table to FILE (check mode; defaults to
#                   $GITHUB_STEP_SUMMARY when that is set).
#   --keep-dir DIR  Keep the built binaries in DIR instead of deleting them
#                   after measurement.
#
# Environment:
#   SKY_SIZE_PERCENT      Growth threshold in percent (default: 5).
#   SKY_SIZE_MIN_BYTES    Minimum threshold in bytes (default: 262144).
#   SKY_SIZE_LOW_HEADROOM_PERCENT
#                         Warn when less than this percent of the allowance is
#                         left (default: 20).
#
# Build flags match .github/workflows/release.yml, minus the version -X
# flags, which do not change the size meaningfully. Use the Go version pinned
# in go.mod (GOTOOLCHAIN=go<version> locally); sizes differ across releases.

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
mode=measure
json_out=""
keep_dir=""
budget="$root/.binary-size.json"
summary="${GITHUB_STEP_SUMMARY:-}"
percent="${SKY_SIZE_PERCENT:-5}"
min_bytes="${SKY_SIZE_MIN_BYTES:-262144}"
low_room_percent="${SKY_SIZE_LOW_HEADROOM_PERCENT:-20}"

usage() {
  sed -n '2,/^$/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

if [ $# -gt 0 ]; then
  case "$1" in
    measure | check | update)
      mode=$1
      shift
      ;;
    -h | --help)
      usage
      exit 0
      ;;
  esac
fi

while [ $# -gt 0 ]; do
  case "$1" in
    --json)
      json_out=${2:?--json needs a file}
      shift 2
      ;;
    --budget)
      budget=${2:?--budget needs a file}
      shift 2
      ;;
    --summary)
      summary=${2:?--summary needs a file}
      shift 2
      ;;
    --keep-dir)
      keep_dir=${2:?--keep-dir needs a directory}
      shift 2
      ;;
    -h | --help)
      usage
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

command -v jq >/dev/null || {
  echo "jq is required" >&2
  exit 2
}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# name:package:tags. sky_full is the release build of cmd/sky with the
# embedded tools.
targets=()
for dir in "$root"/cmd/*/; do
  name=$(basename "$dir")
  targets+=("$name:./cmd/$name:")
  if [ "$name" = sky ]; then
    targets+=("sky_full:./cmd/sky:sky_full")
  fi
done

go_version=$(cd "$root" && go env GOVERSION)

# Fail fast: validate the budget before spending time on the builds.
if [ "$mode" = check ]; then
  [ -f "$budget" ] || {
    echo "budget file not found: $budget (run: just size-update)" >&2
    exit 2
  }
  percent=$(jq -r '.threshold.percent // empty' "$budget" | grep . || echo "$percent")
  min_bytes=$(jq -r '.threshold.min_bytes // empty' "$budget" | grep . || echo "$min_bytes")
  budget_go=$(jq -r '.go_version // ""' "$budget")
  if [ -n "$budget_go" ] && [ "$budget_go" != "$go_version" ]; then
    echo "warning: budget recorded with $budget_go but this build used $go_version; sizes may differ" >&2
  fi
fi

sizes="$work/sizes.json"
modules="$work/modules.json"
echo '{}' >"$sizes"
echo '{}' >"$modules"
if [ -n "$keep_dir" ]; then
  mkdir -p "$keep_dir"
fi
for target in "${targets[@]}"; do
  IFS=: read -r name pkg tags <<<"$target"
  echo "building $name ($go_version linux/amd64)..." >&2
  (
    cd "$root"
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
      go build -trimpath ${tags:+-tags="$tags"} -ldflags="-s -w" \
      -o "$work/$name" "$pkg"
  )
  bytes=$(wc -c <"$work/$name" | tr -d '[:space:]')
  go version -m "$work/$name" |
    awk -F '\t' '
      $2 == "dep" { if (path) print path; path = $3 }
      $2 == "=>" { path = path " => " $3 }
      END { if (path) print path }' |
    jq -R . | jq -s 'sort' >"$work/linked.json"
  if [ -n "$keep_dir" ]; then
    mv "$work/$name" "$keep_dir/$name"
  else
    rm -f "$work/$name"
  fi
  jq -S --arg n "$name" --argjson b "$bytes" '.[$n] = $b' "$sizes" >"$sizes.tmp"
  mv "$sizes.tmp" "$sizes"
  jq -S --arg n "$name" --slurpfile m "$work/linked.json" '.[$n] = $m[0]' "$modules" >"$modules.tmp"
  mv "$modules.tmp" "$modules"
done

if [ -n "$json_out" ]; then
  jq --arg go "$go_version" --slurpfile m "$modules" \
    '{go_version: $go, binaries: ., modules: $m[0]}' "$sizes" >"$json_out"
fi

if [ "$mode" = update ]; then
  jq --arg go "$go_version" --argjson p "$percent" --argjson m "$min_bytes" \
    --slurpfile modules "$modules" \
    '{
      comment: "Per-binary size budget in bytes and the Go modules that each binary links (linux/amd64, CGO_ENABLED=0, -trimpath, -ldflags=\"-s -w\"). Regenerate with `just size-update` and explain the change in the PR.",
      go_version: $go,
      threshold: {percent: $p, min_bytes: $m},
      binaries: .,
      modules: $modules[0]
    }' "$sizes" >"$budget"
  echo "wrote $budget" >&2
  mode=measure
fi

human() {
  awk -v b="$1" 'BEGIN { printf "%.2f MiB", b / 1048576 }'
}

# Table rows: name, current, budget (or -), delta bytes, delta percent, status.
if [ "$mode" = measure ]; then
  printf '%-12s %12s %10s\n' BINARY BYTES SIZE
  jq -r 'to_entries[] | "\(.key) \(.value)"' "$sizes" | while read -r name bytes; do
    printf '%-12s %12s %10s\n' "$name" "$bytes" "$(human "$bytes")"
  done
  exit 0
fi

failed=0
shrunk=0
lowroom=0
rows=""
printf '%-12s %12s %12s %10s %8s %10s  %s\n' BINARY CURRENT BUDGET DELTA PERCENT HEADROOM STATUS
while read -r name bytes; do
  base=$(jq -r --arg n "$name" '.binaries[$n] // empty' "$budget")
  if [ -z "$base" ]; then
    status="NEW (not in budget)"
    failed=1
    delta=0
    pct="n/a"
    base="-"
    headroom="-"
  else
    delta=$((bytes - base))
    pct=$(awk -v d="$delta" -v b="$base" 'BEGIN { printf "%+.2f%%", 100 * d / b }')
    limit=$(awk -v b="$base" -v p="$percent" -v m="$min_bytes" \
      'BEGIN { t = b * p / 100; if (t < m) t = m; printf "%d", t }')
    headroom=$((limit - delta))
    if [ "$delta" -gt "$limit" ]; then
      status="FAIL (grew past +$limit B)"
      failed=1
    elif [ "$delta" -lt "-$limit" ]; then
      status="SHRUNK (update budget)"
      shrunk=1
    elif [ $((headroom * 100)) -lt $((limit * low_room_percent)) ]; then
      status="ok (LOW HEADROOM)"
      lowroom=1
      if [ -n "${GITHUB_ACTIONS:-}" ]; then
        echo "::warning title=Low binary size headroom::$name has $headroom B left of its $limit B allowance; the next growth may fail the check on main."
      fi
    else
      status="ok"
    fi
  fi
  printf '%-12s %12s %12s %+10d %8s %10s  %s\n' "$name" "$bytes" "$base" "$delta" "$pct" "$headroom" "$status"
  rows+="| \`$name\` | $bytes | $base | $(printf '%+d' "$delta") | $pct | $headroom | $status |"$'\n'
done < <(jq -r 'to_entries[] | "\(.key) \(.value)"' "$sizes")

# Budget entries whose binary no longer exists.
while read -r name; do
  if ! jq -e --arg n "$name" 'has($n)' "$sizes" >/dev/null; then
    echo "$name is in the budget but is no longer built (run: just size-update)" >&2
    rows+="| \`$name\` | - | - | - | - | - | REMOVED (update budget) |"$'\n'
    failed=1
  fi
done < <(jq -r '.binaries | keys[]' "$budget")

# Modules that a binary gained or lost: name, sign, module path.
module_changes=$(jq -rn --slurpfile now "$modules" --slurpfile budget "$budget" '
  $now[0] as $now | ($budget[0].modules // {}) as $old
  | $now | keys[] as $name
  | ((.[$name] - ($old[$name] // []))[] | "\($name)\t+\t\(.)"),
    ((($old[$name] // []) - .[$name])[] | "\($name)\t-\t\(.)")')
if [ -n "$module_changes" ]; then
  printf '\nLinked modules that differ from the budget:\n%s\n' "$(tr '\t' ' ' <<<"$module_changes")"
  failed=1
fi

if [ -n "$summary" ]; then
  {
    echo "## Binary size"
    echo
    echo "linux/amd64, \`CGO_ENABLED=0 -trimpath -ldflags=\"-s -w\"\`, $go_version. Threshold: max(${percent}%, ${min_bytes} B)."
    echo
    echo "| Binary | Current (B) | Budget (B) | Delta (B) | Delta | Headroom (B) | Status |"
    echo "| --- | ---: | ---: | ---: | ---: | ---: | --- |"
    printf '%s' "$rows"
    echo
    echo "Headroom is the growth still allowed before the check fails. Squash merges are not rebuilt together, so PRs that each pass can add up past the budget: \`LOW HEADROOM\` means under ${low_room_percent}% of the allowance is left; shrink the binary or re-baseline before merging more growth."
    echo
    if [ -n "$module_changes" ]; then
      echo "### Linked modules that differ from the budget"
      echo
      echo '```diff'
      awk -F '\t' '{ print $2 " " $1 ": " $3 }' <<<"$module_changes"
      echo '```'
      echo
    fi
  } >>"$summary"
fi

if [ "$failed" -ne 0 ]; then
  cat >&2 <<MSG

Binary size check failed.
Shrink the binary or drop the new module (see docs/binary-size.md), or update the
budget in this PR with a reason: run 'just size-update' and explain the growth or
the module in the PR description.
MSG
  exit 1
fi
if [ "$shrunk" -ne 0 ]; then
  echo "notice: a binary shrank past the threshold; run 'just size-update' to lock in the gain." >&2
  if [ -n "${GITHUB_ACTIONS:-}" ]; then
    echo "::notice::A binary shrank past the threshold; run 'just size-update' to lock in the gain."
  fi
fi
if [ "$lowroom" -ne 0 ]; then
  echo "warning: a binary has under ${low_room_percent}% of its growth allowance left; shrink it or re-baseline before more growth lands." >&2
fi
echo "Binary size check passed."
