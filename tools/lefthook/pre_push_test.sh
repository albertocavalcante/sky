#!/usr/bin/env bash
# Exercise the actual pre-push hook in an isolated repository with recording tools.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# Git hooks can inherit the outer worktree's Git environment. Do not let
# the disposable fixture use the outer index, refs, or object directory.
while IFS= read -r variable; do
  unset "$variable"
done < <(git rev-parse --local-env-vars)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1
unset SKY_BAZEL_WRAPPER
export HOOK_LOG="$tmp/log"
mkdir -p "$tmp/bin"
for tool in go bazel bun; do
  cat >"$tmp/bin/$tool" <<'TOOL'
#!/bin/sh
printf '%s %s\n' "${0##*/}" "$*" >>"$HOOK_LOG"
[ -z "${GIT_DIR:-}" ] || printf 'GIT_DIR leaked to %s\n' "${0##*/}" >>"$HOOK_LOG"
TOOL
  chmod +x "$tmp/bin/$tool"
done
cat >"$tmp/bin/wrapper" <<'WRAPPER'
#!/bin/sh
printf 'wrapper %s\n' "$*" >>"$HOOK_LOG"
[ "$1" = -- ] || exit 1
shift
exec "$@"
WRAPPER
chmod +x "$tmp/bin/wrapper"
export PATH="$tmp/bin:$PATH"

repo="$tmp/repo"
git init -q -b main "$repo"
git init -q --bare -b main "$tmp/remote.git"
cd "$repo"
git config user.name Fixture
git config user.email fixture@example.com
git remote add upstream "$tmp/remote.git"
cp "$here/lefthook.yml" .
mkdir -p docs/website/node_modules internal/pkg tools/lefthook/pre-push
cp "$here/tools/lefthook/pre-push/check.sh" tools/lefthook/pre-push/
cat >tools/lefthook/pre_push_test.sh <<'STUB'
#!/bin/sh
printf 'hook regression\n' >>"$HOOK_LOG"
STUB
printf 'package pkg\n' >internal/pkg/source.go
printf 'module example.com/fixture\n' >go.mod
touch go.sum
printf 'base\n' >docs/website/README.md
git add lefthook.yml tools/lefthook/pre-push/check.sh tools/lefthook/pre_push_test.sh internal/pkg/source.go docs/website/README.md go.mod go.sum
git commit -qm 'test: initial fixture'
git push -qu upstream main
lefthook install >/dev/null

assert_push() {
  local name=$1 expected=$2 actual
  shift 2
  git add "$@"
  git commit -qm "test: $name"
  : >"$HOOK_LOG"
  if ! push_output=$(git push -qu upstream HEAD 2>&1); then
    printf '%s\n' "$push_output" >&2
    exit 1
  fi
  actual=$(sort "$HOOK_LOG")
  if [[ "$actual" != "$expected" ]]; then
    printf 'FAIL %s\nexpected:\n%s\nactual:\n%s\n' "$name" "$expected" "$actual" >&2
    exit 1
  fi
}

printf 'docs\n' >>docs/website/README.md
assert_push docs $'bun run build\nbun run check' docs/website/README.md
printf '\n// code\n' >>internal/pkg/source.go
gofmt -w internal/pkg/source.go
assert_push code $'bazel build //...\ngo test -race ./...' internal/pkg/source.go
export SKY_BAZEL_WRAPPER="$tmp/bin/wrapper"
printf '\n// wrapped\n' >>internal/pkg/source.go
gofmt -w internal/pkg/source.go
assert_push wrapper $'bazel build //...\ngo test -race ./...\nwrapper -- bazel build //...' internal/pkg/source.go
unset SKY_BAZEL_WRAPPER
mkdir -p .github/workflows
printf 'name: fixture\n' >.github/workflows/ci.yml
assert_push workflow '' .github/workflows/ci.yml

git switch -qc docs-update
printf 'new branch docs\n' >>docs/website/README.md
assert_push new-branch-docs $'bun run build\nbun run check' docs/website/README.md
rmdir docs/website/node_modules
printf 'without dependencies\n' >>docs/website/README.md
assert_push no-doc-deps '' docs/website/README.md
[[ $push_output == *'Docs build deferred to CI'* ]] || {
  echo 'FAIL: missing docs deferral message' >&2
  exit 1
}

rm internal/pkg/source.go
assert_push deleted-code $'bazel build //...\ngo test -race ./...' internal/pkg/source.go
printf '# hook change\n' >>lefthook.yml
assert_push hook 'hook regression' lefthook.yml

mkdir -p docs/website/node_modules
: >"$HOOK_LOG"
# Git sets GIT_DIR for hooks run from a linked worktree. Checks must not see it.
GIT_DIR="$repo/.git" lefthook run pre-push </dev/null
expected=$'bazel build //...\nbun run build\nbun run check\ngo test -race ./...\nhook regression'
[[ $(sort "$HOOK_LOG") == "$expected" ]] || {
  echo 'FAIL: manual run' >&2
  exit 1
}

git switch -q main
: >"$HOOK_LOG"
git push -q upstream --delete docs-update
[[ ! -s "$HOOK_LOG" ]] || {
  echo 'FAIL: branch deletion' >&2
  exit 1
}
mkdir -p docs/website/node_modules
: >"$HOOK_LOG"
git push -q upstream main
[[ ! -s "$HOOK_LOG" ]] || {
  echo 'FAIL: already-up-to-date push' >&2
  exit 1
}
printf 'PASS: path-scoped pre-push hooks\n'
