#!/usr/bin/env bash
# Copyright 2026 Alberto Cavalcante. See LICENSE for licensing terms.
# Fail when release.yml pins a local action to a SHA older than the action's
# current source, so Snapshot cannot silently diverge from ci.yml.
# Usage: check-snapshot-action-pins.sh [workflow] [repo]
set -euo pipefail

workflow=${1:-.github/workflows/release.yml}
repo=${2:-.}
prefix='albertocavalcante/sky/'
pin_re="uses:[[:space:]]+${prefix}(\\.github/actions/[A-Za-z0-9._-]+)@([0-9a-f]{40})([[:space:]]|\$)"

pins=()
while IFS= read -r line; do
  if [[ $line =~ $pin_re ]]; then
    pins+=("${BASH_REMATCH[1]} ${BASH_REMATCH[2]}")
  fi
done <"$workflow"

if [[ ${#pins[@]} != 2 ]]; then
  echo "::error::expected exactly 2 pinned local actions in $workflow, found ${#pins[@]}" >&2
  exit 1
fi

status=0
for pin in "${pins[@]}"; do
  dir=${pin% *}
  sha=${pin#* }
  if ! git -C "$repo" merge-base --is-ancestor "$sha" HEAD; then
    echo "::error::$dir pin $sha is not an ancestor of HEAD" >&2
    status=1
    continue
  fi
  if ! git -C "$repo" diff --quiet "$sha" HEAD -- "$dir"; then
    echo "::error::$dir changed after pinned $sha; bump the pin in $workflow to a reviewed commit on main" >&2
    status=1
  fi
done
exit "$status"
