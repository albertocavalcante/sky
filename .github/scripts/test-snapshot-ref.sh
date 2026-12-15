#!/usr/bin/env bash
# Copyright 2026 Alberto Cavalcante. See LICENSE for licensing terms.
# Fixture tests for resolve-snapshot.sh and check-snapshot-action-pins.sh.
# Must stay runnable under macOS /bin/bash 3.2 as well as modern bash.
set -euo pipefail

script_dir=$(cd -- "$(dirname -- "$0")" && pwd)
resolver=${RESOLVER:-$script_dir/resolve-snapshot.sh}
pin_checker=$script_dir/check-snapshot-action-pins.sh
fixture_dir=$(mktemp -d)
cleanup() {
  local rc=$?
  rm -rf "$fixture_dir"
  exit "$rc"
}
trap cleanup EXIT
repo=$fixture_dir/repo
mkdir "$repo"
git init -q -b main "$repo"
git -C "$repo" config user.name 'Snapshot fixture'
git -C "$repo" config user.email 'fixture@example.invalid'
commit() { git -C "$repo" -c core.hooksPath=/dev/null -c commit.gpgsign=false commit -qm "$1" --allow-empty; }
commit initial
ancestor=$(git -C "$repo" rev-parse HEAD)
commit trusted
trusted=$(git -C "$repo" rev-parse HEAD)
git -C "$repo" -c tag.gpgsign=false tag -a annotated -m fixture
annotation=$(git -C "$repo" rev-parse annotated)
tree=$(git -C "$repo" rev-parse "$trusted^{tree}")
blob=$(printf 'fixture' | git -C "$repo" hash-object -w --stdin)
git -C "$repo" checkout -qb untrusted
commit unreviewed
untrusted=$(git -C "$repo" rev-parse HEAD)
# Merge topology: "side" enters main only through the merge's second parent.
git -C "$repo" checkout -q main
git -C "$repo" checkout -qb side
commit side
side=$(git -C "$repo" rev-parse HEAD)
git -C "$repo" checkout -q main
commit mainline
mainline=$(git -C "$repo" rev-parse HEAD)
git -C "$repo" -c core.hooksPath=/dev/null -c commit.gpgsign=false merge -q --no-ff -m merge side
merged=$(git -C "$repo" rev-parse HEAD)
# Shallow clone of the merged history.
git clone -q --depth 1 "file://$repo" "$fixture_dir/shallow"
git -C "$repo" checkout -q --detach "$trusted"

invoke_in() {
  local dir=$1
  shift
  env GITHUB_REPOSITORY=albertocavalcante/sky GITHUB_EVENT_NAME=workflow_dispatch \
    GITHUB_REF=refs/heads/main GITHUB_REF_PROTECTED=true \
    GITHUB_WORKFLOW_REF=albertocavalcante/sky/.github/workflows/release.yml@refs/heads/main \
    GITHUB_SHA="$trusted" INPUT_REF=main "$@" "$resolver" "$dir"
}
invoke() { invoke_in "$repo" "$@"; }
accept() {
  local expected=$1
  shift
  local actual
  actual=$(invoke "$@")
  [[ "$actual" == "$expected" ]] || {
    echo "selected $actual, want $expected" >&2
    exit 1
  }
}
# reject <expected refusal text> [VAR=value ...]; the text must appear on stderr.
reject_in() {
  local dir=$1 want=$2
  shift 2
  if invoke_in "$dir" "$@" >"$fixture_dir/output" 2>"$fixture_dir/error"; then
    echo "unsafe snapshot input/context accepted: $*" >&2
    exit 1
  fi
  [[ ! -s "$fixture_dir/output" ]] || {
    echo 'rejection emitted a commit' >&2
    exit 1
  }
  grep -Fq -- "$want" "$fixture_dir/error" || {
    echo "rejected for the wrong reason: $* (want '$want', got: $(cat "$fixture_dir/error"))" >&2
    exit 1
  }
}
reject() { reject_in "$repo" "$@"; }

accept "$trusted"
accept "$trusted" INPUT_REF=
accept "$ancestor" INPUT_REF="$ancestor"
accept "$trusted" GITHUB_EVENT_NAME=push
reject 'wrong repository' GITHUB_REPOSITORY=someone/else
reject 'wrong event' GITHUB_EVENT_NAME=pull_request
reject 'protected main required' GITHUB_REF=refs/heads/untrusted
reject 'protected main required' GITHUB_REF_PROTECTED=false
reject 'trusted workflow required' GITHUB_WORKFLOW_REF=albertocavalcante/sky/.github/workflows/other.yml@refs/heads/main
reject 'invalid captured main SHA' GITHUB_SHA=main
reject 'captured main is not a commit' GITHUB_SHA="$annotation"
reject 'use main or a full' INPUT_REF=untrusted
reject 'use main or a full' INPUT_REF=annotated
reject 'use main or a full' INPUT_REF=HEAD
reject 'use main or a full' INPUT_REF="$trusted^"
reject 'use main or a full' INPUT_REF="$(printf '%s' "$trusted" | tr '[:lower:]' '[:upper:]')"
reject 'selected object is not a commit' INPUT_REF=0000000000000000000000000000000000000000
reject 'selected object is not a commit' INPUT_REF="$annotation"
reject 'selected object is not a commit' INPUT_REF="$tree"
reject 'selected object is not a commit' INPUT_REF="$blob"
reject 'outside captured main history' INPUT_REF="$untrusted"
# Malformed input: whitespace, line breaks, short and over-long SHAs.
reject 'use main or a full' INPUT_REF="$trusted"$'\n'
reject 'use main or a full' INPUT_REF="$trusted"$'\n'"$ancestor"
reject 'use main or a full' INPUT_REF="$trusted"$'\r'
reject 'use main or a full' INPUT_REF="$trusted "
reject 'use main or a full' INPUT_REF=" $trusted"
reject 'use main or a full' INPUT_REF="${trusted:0:12}"
reject 'use main or a full' INPUT_REF="${trusted}0"
# Deliberately test literal shell syntax as data, with an absolute sentinel.
reject 'use main or a full' INPUT_REF="\$(touch '$fixture_dir/should-not-exist')"
[[ ! -e "$fixture_dir/should-not-exist" ]]
# The checkout must be the captured SHA, and must have full history.
reject 'checkout differs from captured main' GITHUB_SHA="$ancestor"
reject_in "$fixture_dir/shallow" 'full history required' GITHUB_SHA="$merged"
# Merge topology: only the first-parent line is accepted.
git -C "$repo" checkout -q --detach "$merged"
accept "$merged" GITHUB_SHA="$merged"
accept "$merged" GITHUB_SHA="$merged" INPUT_REF="$merged"
accept "$mainline" GITHUB_SHA="$merged" INPUT_REF="$mainline"
accept "$trusted" GITHUB_SHA="$merged" INPUT_REF="$trusted"
reject 'first-parent mainline' GITHUB_SHA="$merged" INPUT_REF="$side"
git -C "$repo" checkout -q --detach "$trusted"
# Moving the main ref after the event must not change its captured selection.
git -C "$repo" update-ref refs/heads/main "$untrusted"
accept "$trusted"
# A later source checkout consumes the selected object, not the mutable branch.
selected=$(invoke INPUT_REF="$ancestor")
git -C "$repo" checkout -q --detach "$selected"
[[ $(git -C "$repo" rev-parse HEAD) == "$ancestor" ]]

# Pin-drift checker: a pinned local action must match its current source.
pins=$fixture_dir/pins
mkdir -p "$pins/.github/actions/a" "$pins/.github/actions/b" "$pins/.github/workflows"
git init -q -b main "$pins"
git -C "$pins" config user.name 'Snapshot fixture'
git -C "$pins" config user.email 'fixture@example.invalid'
echo one >"$pins/.github/actions/a/action.yml"
echo one >"$pins/.github/actions/b/action.yml"
git -C "$pins" add .
git -C "$pins" -c commit.gpgsign=false commit -qm actions
pinned=$(git -C "$pins" rev-parse HEAD)
write_workflow() {
  {
    echo 'jobs:'
    for pin in "$@"; do echo "  - uses: albertocavalcante/sky/.github/actions/$pin # no corresponding tag"; done
  } >"$pins/.github/workflows/release.yml"
}
check_pins() { "$pin_checker" "$pins/.github/workflows/release.yml" "$pins" >"$fixture_dir/output" 2>"$fixture_dir/error"; }
expect_pin_failure() {
  if check_pins; then
    echo "pin checker accepted: $1" >&2
    exit 1
  fi
  grep -Fq -- "$1" "$fixture_dir/error" || {
    echo "pin checker failed for the wrong reason (want '$1'): $(cat "$fixture_dir/error")" >&2
    exit 1
  }
}
write_workflow "a@$pinned" "b@$pinned"
check_pins
write_workflow "a@$pinned"
expect_pin_failure 'expected exactly 2 pinned'
write_workflow "a@$pinned" "b@$pinned" "b@$pinned"
expect_pin_failure 'expected exactly 2 pinned'
write_workflow "a@$pinned" "b@${untrusted}"
expect_pin_failure 'not an ancestor'
echo two >"$pins/.github/actions/b/action.yml"
git -C "$pins" -c commit.gpgsign=false commit -qam 'change b'
write_workflow "a@$pinned" "b@$pinned"
expect_pin_failure 'b changed after pinned'
echo 'Snapshot trust/selection fixtures pass.'
