#!/usr/bin/env bash
set -euo pipefail
here=$(cd "$(dirname "$0")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
while IFS= read -r variable; do unset "$variable"; done < <(git rev-parse --local-env-vars)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1
export HOOK_LOG="$tmp/log"
mkdir -p "$tmp/bin" "$tmp/repo"
for tool in gofmt go shellcheck shfmt; do
  cat >"$tmp/bin/$tool" <<'STUB'
#!/usr/bin/env bash
printf '%s' "$(basename "$0")" >>"$HOOK_LOG"
printf ' <%s>' "$@" >>"$HOOK_LOG"
printf '\n' >>"$HOOK_LOG"
STUB
  chmod +x "$tmp/bin/$tool"
done
export PATH="$tmp/bin:$PATH"
cd "$tmp/repo"
git init -q
cp "$here/lefthook.yml" .
mkdir -p tools/lefthook
cp "$here/tools/lefthook/check-local-paths.sh" tools/lefthook/check-local-paths.sh
cp "$here/tools/lefthook/check-no-emojis.sh" tools/lefthook/check-no-emojis.sh
go_file="space \$(touch INJECTED).go"
sh_file='shell ; touch INJECTED.sh'
touch "$go_file" "$sh_file"
git add -- "$go_file" "$sh_file"
lefthook run pre-commit --job gofmt --job shellcheck --job go-mod-tidy >/dev/null
grep -Fxq 'go <mod> <tidy> <-diff>' "$HOOK_LOG"
grep -Fxq "gofmt <-l> <--> <$go_file>" "$HOOK_LOG"
grep -Fxq "shellcheck <--> <$sh_file>" "$HOOK_LOG"
grep -Fxq "shfmt <-d> <-i> <2> <-ci> <--> <$sh_file>" "$HOOK_LOG"
test ! -e INJECTED
test ! -e INJECTED.sh
: >"$HOOK_LOG"
lefthook run pre-commit >/dev/null
# Building and testing belong to the push hook and to CI.
if grep -Eq '^go <(build|test|vet)>' "$HOOK_LOG"; then
  echo 'FAIL: pre-commit built or tested' >&2
  exit 1
fi
echo 'pre-commit staged paths passed'
