#!/usr/bin/env bash
# Copyright 2026 Alberto Cavalcante. See LICENSE for licensing terms.
# Fixture tests for resolve-snapshot.sh.
# Must stay runnable under macOS /bin/bash 3.2 as well as modern bash.
set -euo pipefail

script_dir=$(cd -- "$(dirname -- "$0")" && pwd)
resolver=${RESOLVER:-$script_dir/resolve-snapshot.sh}
fixture_dir=$(mktemp -d)
done_ok=0
cleanup() {
  local rc=$?
  # A fatal expansion error can exit 0 under bash 3.2; require the sentinel.
  [[ $rc != 0 || $done_ok == 1 ]] || rc=1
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
accept "$trusted" GITHUB_EVENT_NAME=schedule INPUT_REF=
reject 'protected main required' GITHUB_EVENT_NAME=schedule GITHUB_REF_PROTECTED=false
reject 'protected main required' GITHUB_EVENT_NAME=schedule GITHUB_REF=refs/heads/topic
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
[[ ! -e "$fixture_dir/should-not-exist" ]] || {
  echo 'shell syntax in INPUT_REF was executed' >&2
  exit 1
}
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
[[ $(git -C "$repo" rev-parse HEAD) == "$ancestor" ]] || {
  echo 'checkout did not land on the selected commit' >&2
  exit 1
}

# A graft file must not make an outside commit look like main history.
mkdir -p "$repo/.git/info"
git -C "$repo" checkout -q --detach "$trusted"
printf '%s %s\n' "$trusted" "$untrusted" >"$repo/.git/info/grafts"
reject 'outside captured main history' INPUT_REF="$untrusted"
rm -f "$repo/.git/info/grafts"
# Nor may a replace ref.
git -C "$repo" replace --graft "$trusted" "$untrusted"
reject 'outside captured main history' INPUT_REF="$untrusted"
git -C "$repo" replace -d "$trusted" >/dev/null

# Inherited git environment must not redirect or reconfigure the reads.
git -c advice.detachedHead=false clone -q "file://$repo" "$fixture_dir/other"
git -C "$fixture_dir/other" checkout -q --detach "$ancestor"
reject_in "$fixture_dir/other" 'checkout differs from captured main' GIT_DIR="$repo/.git"
accept "$trusted" GIT_CONFIG_COUNT=1
accept "$trusted" GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.bare GIT_CONFIG_VALUE_0=not-a-bool
accept "$trusted" GIT_CONFIG_PARAMETERS="'core.bare'='not-a-bool'"
done_ok=1
echo 'Snapshot trust/selection fixtures pass.'
