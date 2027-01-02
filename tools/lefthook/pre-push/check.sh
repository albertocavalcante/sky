#!/usr/bin/env bash
# Use Git's pre-push ref list: Lefthook's push_files omits deleted paths.
set -euo pipefail
# Quick local checks of what a push changes. CI runs the rest, with the race
# detector and Bazel; `just verify` runs those two here.
remote=${1:-origin}
all=false
docs=false
hooks=false
files=
paths=$(mktemp)
trap 'rm -f "$paths"' EXIT

if (($# >= 2)); then
  while read -r _local_ref local_oid _remote_ref remote_oid; do
    # A branch deletion sends no new tree to the remote.
    if [[ "$local_oid" =~ ^0+$ ]]; then
      continue
    fi
    base=$remote_oid
    if [[ "$remote_oid" =~ ^0+$ ]]; then
      # New branch: compare to the shared main history, if available.
      base=$(git merge-base "$local_oid" "refs/remotes/$remote/main" 2>/dev/null || true)
    fi
    if [[ -z "$base" ]] || ! git cat-file -e "$base^{tree}" 2>/dev/null; then
      # Without a known base, conservatively check everything.
      all=true docs=true hooks=true
      continue
    fi
    git diff-tree -r --no-commit-id --no-renames --name-only -z "$base" "$local_oid" -- >"$paths"
    while IFS= read -r -d '' path; do
      case "$path" in
        docs/website/* | .github/workflows/docs.yml) docs=true ;;
        lefthook.yml | tools/lefthook/*) hooks=true ;;
        # Tests read these, and no package owns them.
        go.mod | go.sum | dialects/* | examples/*) all=true ;;
        */testdata/*) files+=$path$'\n' ;;
        docs/* | .github/* | CONTRIBUTING.md) ;;
        BUILD.bazel | */BUILD.bazel | MODULE.bazel | MODULE.bazel.lock | *.bzl) ;;
        *) files+=$path$'\n' ;;
      esac
    done <"$paths"
  done
else
  # A manual `lefthook run pre-push` has no Git hook arguments.
  all=true docs=true hooks=true
fi

# Git exports GIT_DIR and related variables to hooks. Tests that run git in a
# temporary directory would otherwise act on this repository.
while IFS= read -r name; do
  unset "$name"
done < <(git rev-parse --local-env-vars)

# SKY_HOOK_WRAPPER queues heavy commands on a shared host, for example
# build-slot. It gets `--` and then the command.
run() {
  if [[ -n "${SKY_HOOK_WRAPPER:-}" ]]; then
    "$SKY_HOOK_WRAPPER" -- "$@"
  else
    "$@"
  fi
}

# A failure of go list stops the push; errexit does not reach into $(affected).
# affected prints the packages that hold the changed files, and every package
# that imports one of them, also in a test.
affected() {
  local packages changed='' path dir package
  # Each package's directory relative to the module, with a leading slash. Both
  # come from go list, so that a symlink on the way cannot make them differ.
  packages=$(go list -f '{{.Dir}}|{{.Module.Dir}}|{{.ImportPath}}' ./... |
    awk -F'|' '{ print substr($1, length($2) + 1) "|" $3 }') || return
  while IFS= read -r path; do
    [[ -n "$path" ]] || continue
    dir=/$path
    # A file belongs to the nearest package above it, as testdata does.
    while [[ -n "$dir" ]]; do
      dir=${dir%/*}
      package=$(awk -F'|' -v dir="$dir" '$1 == dir { print $2 }' <<<"$packages")
      # A source file outside of testdata belongs to its own directory only.
      [[ -z "$package" ]] || break
      [[ "$path" != *.go || "$path" == */testdata/* ]] || break
    done
    if [[ -n "$package" ]]; then
      changed+="$package "
    elif [[ "$path" == *.go ]]; then
      # A package is gone, so its importers are not known from here.
      echo ./...
      return
    fi
  done <<<"$files"
  [[ -n "$changed" ]] || return 0
  go list -test -f '{{.ImportPath}}|{{join .Deps " "}}' ./... |
    awk -F'|' -v changed="$changed" '
      BEGIN { n = split(changed, c, " "); for (i = 1; i <= n; i++) want[c[i]] = 1 }
      {
        name = $1
        sub(/ .*/, "", name)
        sub(/\.test$/, "", name)
        hit = name in want
        m = split($2, deps, " ")
        for (i = 1; i <= m && !hit; i++) hit = deps[i] in want
        # p_test is the external test of p, or a package of its own. The last
        # filter keeps the real ones.
        if (hit) { print name; sub(/_test$/, "", name); print name }
      }' |
    sort -u |
    awk -F'|' 'NR == FNR { real[$2] = 1; next } $0 in real' <(printf '%s\n' "$packages") -
}

if "$hooks"; then
  bash tools/lefthook/pre_commit_test.sh
  bash tools/lefthook/check_local_paths_test.sh
  bash tools/lefthook/check_no_emojis_test.sh
  bash tools/lefthook/pre_push_test.sh
fi
if "$all"; then
  run go test ./...
elif [[ -n "$files" ]]; then
  selected=$(affected)
  if [[ -n "$selected" ]]; then
    # Import paths have no spaces.
    # shellcheck disable=SC2086
    run go test $selected
  fi
fi
if "$docs"; then
  if ! command -v bun >/dev/null || [[ ! -d docs/website/node_modules ]]; then
    echo "Docs build deferred to CI: install bun and website dependencies to build locally."
  else
    (cd docs/website && bun run check && bun run build)
  fi
fi
