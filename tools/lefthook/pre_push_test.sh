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
unset SKY_HOOK_WRAPPER
export HOOK_LOG="$tmp/log"
mkdir -p "$tmp/bin"
# The binary itself: a version manager's shim would find the stub again.
REAL_GO=$(go env GOROOT)/bin/go
export REAL_GO
export GOWORK=off
for tool in bazel bun; do
  cat >"$tmp/bin/$tool" <<'TOOL'
#!/bin/sh
printf '%s %s\n' "${0##*/}" "$*" >>"$HOOK_LOG"
[ -z "${GIT_DIR:-}" ] || printf 'GIT_DIR leaked to %s\n' "${0##*/}" >>"$HOOK_LOG"
TOOL
  chmod +x "$tmp/bin/$tool"
done
# go lists the fixture for real, and only records what it would run.
cat >"$tmp/bin/go" <<'TOOL'
#!/bin/sh
[ "$1" != list ] || exec "$REAL_GO" "$@"
printf 'go %s\n' "$*" >>"$HOOK_LOG"
[ -z "${GIT_DIR:-}" ] || printf 'GIT_DIR leaked to go\n' >>"$HOOK_LOG"
TOOL
chmod +x "$tmp/bin/go"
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
mkdir -p docs/website/node_modules internal/pkg internal/user internal/tested internal/other tools/lefthook/pre-push
cp "$here/tools/lefthook/pre-push/check.sh" tools/lefthook/pre-push/
cp "$here/tools/lefthook/check-local-paths.sh" tools/lefthook/
cp "$here/tools/lefthook/check-no-emojis.sh" tools/lefthook/
printf '#!/bin/sh\n' >tools/lefthook/pre_commit_test.sh
printf '#!/bin/sh\n' >tools/lefthook/check_local_paths_test.sh
printf '#!/bin/sh\n' >tools/lefthook/check_no_emojis_test.sh
cat >tools/lefthook/pre_push_test.sh <<'STUB'
#!/bin/sh
printf 'hook regression\n' >>"$HOOK_LOG"
STUB
# user imports pkg, tested imports it only in a test, other does not.
printf 'package pkg\n' >internal/pkg/source.go
printf 'package user\n\nimport _ "example.com/fixture/internal/pkg"\n' >internal/user/user.go
printf 'package tested\n' >internal/tested/tested.go
printf 'package tested_test\n\nimport _ "example.com/fixture/internal/pkg"\n' >internal/tested/tested_test.go
printf 'package other\n' >internal/other/other.go
printf 'module example.com/fixture\n\ngo 1.22\n' >go.mod
touch go.sum
printf 'base\n' >docs/website/README.md
git add lefthook.yml tools internal docs/website/README.md go.mod go.sum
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
importers='go test example.com/fixture/internal/pkg example.com/fixture/internal/tested example.com/fixture/internal/user'
printf '\n// code\n' >>internal/pkg/source.go
assert_push code "$importers" internal/pkg/source.go
printf '\n// code\n' >>internal/other/other.go
assert_push one-package 'go test example.com/fixture/internal/other' internal/other/other.go
mkdir -p internal/other/testdata
printf 'x\n' >internal/other/testdata/input.txt
assert_push testdata 'go test example.com/fixture/internal/other' internal/other/testdata/input.txt
printf 'load()\n' >internal/other/BUILD.bazel
assert_push build-file '' internal/other/BUILD.bazel
mkdir -p dialects internal/other/testdata internal/own_test
printf 'x\n' >dialects/tilt.pyi
assert_push dialects 'go test ./...' dialects/tilt.pyi
printf 'x\n' >internal/other/testdata/rules.bzl
assert_push testdata-bzl 'go test example.com/fixture/internal/other' internal/other/testdata/rules.bzl
printf 'package own\n' >internal/own_test/own.go
assert_push suffix 'go test example.com/fixture/internal/own_test' internal/own_test/own.go
export SKY_HOOK_WRAPPER="$tmp/bin/wrapper"
printf '\n// wrapped\n' >>internal/other/other.go
assert_push wrapper $'go test example.com/fixture/internal/other\nwrapper -- go test example.com/fixture/internal/other' internal/other/other.go
unset SKY_HOOK_WRAPPER
printf '// more\n' >>go.mod
assert_push module 'go test ./...' go.mod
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

rm internal/other/other.go
assert_push deleted-code 'go test ./...' internal/other/other.go

# A package that others still import is gone: go list fails, and so does the push.
rm internal/pkg/source.go
git add internal/pkg/source.go
git commit -qm 'test: broken imports'
: >"$HOOK_LOG"
if git push -q upstream HEAD >/dev/null 2>&1; then
  echo 'FAIL: pushed with a package missing' >&2
  exit 1
fi
git reset -q --hard HEAD^
printf '# hook change\n' >>lefthook.yml
assert_push hook 'hook regression' lefthook.yml

mkdir -p docs/website/node_modules
: >"$HOOK_LOG"
# Git sets GIT_DIR for hooks run from a linked worktree. Checks must not see it.
GIT_DIR="$repo/.git" lefthook run pre-push </dev/null
expected=$'bun run build\nbun run check\ngo test ./...\nhook regression'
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
