#!/usr/bin/env bash
# Use Git's pre-push ref list: Lefthook's push_files omits deleted paths.
set -euo pipefail
remote=${1:-origin}
code=false
docs=false
hooks=false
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
      # Without a known base, conservatively run every check.
      code=true docs=true hooks=true
      continue
    fi
    git diff-tree -r --no-commit-id --no-renames --name-only -z "$base" "$local_oid" -- >"$paths"
    while IFS= read -r -d '' path; do
      case "$path" in
        docs/website/* | .github/workflows/docs.yml | .github/actions/setup-d2-verified/*) docs=true ;;
        lefthook.yml | tools/lefthook/*) hooks=true ;;
        docs/* | .github/* | CONTRIBUTING.md) ;;
        *) code=true ;;
      esac
    done <"$paths"
  done
else
  # A manual `lefthook run pre-push` has no Git hook arguments.
  code=true docs=true hooks=true
fi

# Git exports GIT_DIR and related variables to hooks. Tests that run git in a
# temporary directory would otherwise act on this repository.
while IFS= read -r name; do
  unset "$name"
done < <(git rev-parse --local-env-vars)

if "$hooks"; then
  bash tools/lefthook/pre_push_test.sh
fi
if "$code"; then
  go test -race ./...
  if [[ -n "${SKY_BAZEL_WRAPPER:-}" ]]; then
    "$SKY_BAZEL_WRAPPER" -- bazel build //...
  else
    bazel build //...
  fi
fi
if "$docs"; then
  if ! command -v bun >/dev/null || ! command -v d2 >/dev/null || [[ ! -d docs/website/node_modules ]]; then
    echo "Docs build deferred to CI: install bun, d2 and website dependencies to build locally."
  else
    (cd docs/website && bun run build)
  fi
fi
