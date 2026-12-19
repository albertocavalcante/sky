#!/usr/bin/env bash
# Offline tests for sync.sh against throwaway local repositories.
# Run: bash tools/sky-action-sync/sync_test.sh
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
sync_sh="$here/sync.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

failures=0
fail() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1
unset GIT_CONFIG_COUNT GITHUB_STEP_SUMMARY
export GITHUB_ACTIONS=false
# Default identity for fixture commits; commit_as overrides it per commit.
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com
export GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com

src="$tmp/src"
dest="$tmp/dest.git"
git init --quiet -b main "$src"
git init --quiet --bare -b main "$dest"

# commit_as NAME EMAIL DATE MESSAGE: commit staged changes in $src.
commit_as() {
  GIT_AUTHOR_NAME="$1" GIT_AUTHOR_EMAIL="$2" GIT_AUTHOR_DATE="$3" \
    GIT_COMMITTER_NAME=GitHub GIT_COMMITTER_EMAIL=noreply@github.com \
    GIT_COMMITTER_DATE="$3" git -C "$src" commit --quiet -m "$4"
}

# run_sync NAME [ARGS...]: runs sync.sh in $src; sets out and status.
run_sync() {
  local name="$1"
  shift
  status=0
  out="$(cd "$src" && bash "$sync_sh" --prefix sky-action --dest "$dest" "$@" 2>&1)" || status=$?
  printf '%s\n' "$out" >"$tmp/out-$name"
}

# raw_message REPO REV: the commit message bytes (minus trailing newlines).
raw_message() { git -C "$1" cat-file commit "$2" | sed '1,/^$/d'; }

dest_head() { git -C "$dest" rev-parse --verify --quiet refs/heads/main || true; }

# Tree of the destination head must equal <source rev>:sky-action.
assert_mirror() {
  local name="$1" rev="$2"
  if [ "$(git -C "$dest" rev-parse 'main^{tree}')" != "$(git -C "$src" rev-parse "$rev:sky-action")" ]; then
    fail "$name: destination tree differs from $rev:sky-action"
  fi
}

# History: an unrelated commit, then the directory appears.
echo root >"$src/README.md"
git -C "$src" add README.md
commit_as Alice alice@example.com '1700000000 +0000' 'chore: initial commit'
mkdir -p "$src/sky-action"
echo 'name: test' >"$src/sky-action/action.yml"
echo one >"$src/sky-action/install.sh"
echo old >"$src/sky-action/old.txt"
git -C "$src" add sky-action
commit_as Bob bob@example.com '1700000100 +0100' "feat(action): add the action (#7)

Body line.
---
Not a patch divider.

Co-authored-by: Carol <carol@example.com>"
echo more >>"$src/README.md"
git -C "$src" commit --quiet -am 'docs: unrelated change'

# 1. Dry run against the empty destination: reports create, pushes nothing.
run_sync dry-create --dry-run
if [ "$status" -ne 0 ]; then
  fail "dry-create: exit $status: $out"
elif ! grep -q 'plan:        create' <<<"$out"; then
  fail "dry-create: unexpected plan: $out"
elif [ -n "$(dest_head)" ]; then
  fail "dry-create: destination was written"
fi
dry_head="$(sed -n 's/^mirrored:    \([0-9a-f]*\) .*/\1/p' <<<"$out")"

# 2. First run creates main with one mirrored commit.
run_sync create
first="$(dest_head)"
if [ "$status" -ne 0 ]; then
  fail "create: exit $status: $out"
elif [ -z "$first" ]; then
  fail "create: destination main missing"
else
  assert_mirror create HEAD
  [ "$first" = "$dry_head" ] || fail "create: dry run predicted $dry_head, pushed $first"
  [ "$(git -C "$dest" rev-list --count main)" = 1 ] || fail "create: expected 1 commit"
  meta="$(git -C "$dest" log -1 --format='%an <%ae> %ad|%cn <%ce> %cd' --date=raw main)"
  [ "$meta" = 'Bob <bob@example.com> 1700000100 +0100|Eukia[bot] <eukia[bot]@users.noreply.github.com> 1700000100 +0100' ] ||
    fail "create: wrong metadata: $meta"
  bob="$(git -C "$src" rev-parse HEAD~1)"
  msg="$(git -C "$dest" log -1 --format=%B main)"
  grep -qx 'Not a patch divider.' <<<"$msg" || fail "create: message body lost: $msg"
  trailers="$(git -C "$dest" log -1 --format='%(trailers:only)' main)"
  grep -qx "Co-authored-by: Carol <carol@example.com>" <<<"$trailers" ||
    fail "create: co-author trailer lost: $trailers"
  grep -qx "Source-Commit: albertocavalcante/sky@$bob" <<<"$trailers" ||
    fail "create: Source-Commit trailer missing: $trailers"
  # Exact bytes: the trailer joins the existing trailer block.
  expected="feat(action): add the action (#7)

Body line.
---
Not a patch divider.

Co-authored-by: Carol <carol@example.com>
Source-Commit: albertocavalcante/sky@$bob"
  [ "$(raw_message "$dest" main)" = "$expected" ] ||
    fail "create: unexpected message: $(raw_message "$dest" main)"
fi

# 3. Re-run without source changes: no-op.
run_sync noop
if [ "$status" -ne 0 ] || ! grep -q 'plan:        up-to-date' <<<"$out"; then
  fail "noop: exit $status: $out"
elif [ "$(dest_head)" != "$first" ]; then
  fail "noop: destination moved"
fi

# 4. Edit, rename and delete inside the directory: fast-forward.
echo two >>"$src/sky-action/install.sh"
git -C "$src" mv sky-action/action.yml sky-action/action.yaml
git -C "$src" rm --quiet sky-action/old.txt
git -C "$src" add sky-action
commit_as Dan dan@example.com '1700000200 +0000' 'refactor(action): rename and delete'
run_sync incremental
second="$(dest_head)"
if [ "$status" -ne 0 ] || ! grep -q 'plan:        fast-forward' <<<"$out"; then
  fail "incremental: exit $status: $out"
else
  assert_mirror incremental HEAD
  [ "$(git -C "$dest" rev-parse main~1)" = "$first" ] || fail "incremental: not a fast-forward of $first"
  # A subject-only message gets the trailer in a new paragraph.
  expected="refactor(action): rename and delete

Source-Commit: albertocavalcante/sky@$(git -C "$src" rev-parse HEAD)"
  [ "$(raw_message "$dest" main)" = "$expected" ] ||
    fail "incremental: unexpected message: $(raw_message "$dest" main)"
  [ "$(git -C "$dest" ls-tree --name-only main | tr '\n' ' ')" = 'action.yaml install.sh ' ] ||
    fail "incremental: unexpected files: $(git -C "$dest" ls-tree --name-only main)"
fi

# 5. A commit outside the directory: no-op.
echo again >>"$src/README.md"
git -C "$src" commit --quiet -am 'docs: unrelated again'
run_sync outside
if [ "$status" -ne 0 ] || ! grep -q 'plan:        up-to-date' <<<"$out"; then
  fail "outside: exit $status: $out"
elif [ "$(dest_head)" != "$second" ]; then
  fail "outside: destination moved"
fi

# 6. An older source ref (a re-run of an old workflow run): nothing to do.
run_sync older --source-ref HEAD~2
if [ "$status" -ne 0 ] || ! grep -q 'plan:        destination-ahead' <<<"$out"; then
  fail "older: exit $status: $out"
elif [ "$(dest_head)" != "$second" ]; then
  fail "older: destination moved"
fi

# 7. Determinism: a fresh full clone computes the same mirrored head.
git clone --quiet "$src" "$tmp/clone"
status=0
out="$(cd "$tmp/clone" && bash "$sync_sh" --dry-run --prefix sky-action --dest "$dest" 2>&1)" || status=$?
if [ "$status" -ne 0 ] || ! grep -q "mirrored:    $second " <<<"$out"; then
  fail "determinism: exit $status: $out"
fi

# 8. A shallow clone is refused.
git clone --quiet --depth 1 "file://$src" "$tmp/shallow"
status=0
out="$(cd "$tmp/shallow" && bash "$sync_sh" --dry-run --prefix sky-action --dest "$dest" 2>&1)" || status=$?
if [ "$status" -eq 0 ] || ! grep -q 'shallow' <<<"$out"; then
  fail "shallow: expected refusal, got exit $status: $out"
fi

# 9. A destination that diverged is never overwritten.
git clone --quiet "$dest" "$tmp/foreign"
echo foreign >"$tmp/foreign/foreign.txt"
git -C "$tmp/foreign" add foreign.txt
GIT_AUTHOR_NAME=x GIT_AUTHOR_EMAIL=x@example.com GIT_COMMITTER_NAME=x GIT_COMMITTER_EMAIL=x@example.com \
  git -C "$tmp/foreign" commit --quiet -m foreign
git -C "$tmp/foreign" push --quiet origin HEAD:main
foreign="$(dest_head)"
echo three >>"$src/sky-action/install.sh"
git -C "$src" commit --quiet -am 'fix(action): third change'
run_sync diverged
if [ "$status" -eq 0 ] || ! grep -q 'refusing to overwrite' <<<"$out"; then
  fail "diverged: expected refusal, got exit $status: $out"
elif [ "$(dest_head)" != "$foreign" ]; then
  fail "diverged: destination was rewritten"
fi
git -C "$dest" update-ref refs/heads/main "$second" "$foreign"

# 10. Removing the directory is refused rather than publishing an empty tree.
git -C "$src" rm --quiet -r sky-action
git -C "$src" commit --quiet -m 'chore: remove the action'
run_sync removed
if [ "$status" -eq 0 ] || ! grep -q 'refusing to publish an empty tree' <<<"$out"; then
  fail "removed: expected refusal, got exit $status: $out"
elif [ "$(dest_head)" != "$second" ]; then
  fail "removed: destination moved"
fi
git -C "$src" reset --quiet --hard HEAD~1

# 11. The token never reaches argv or output. A git shim on PATH records argv.
mkdir -p "$tmp/shim"
real_git="$(command -v git)"
cat >"$tmp/shim/git" <<SHIM
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"$tmp/argv.log"
exec "$real_git" "\$@"
SHIM
chmod +x "$tmp/shim/git"
token='ghs_testtoken0123456789'
encoded="$(printf 'x-access-token:%s' "$token" | base64 | tr -d '\n')"
status=0
out="$(cd "$src" && PATH="$tmp/shim:$PATH" SKY_ACTION_SYNC_TOKEN="$token" GITHUB_ACTIONS=true \
  bash "$sync_sh" --dry-run --prefix sky-action \
  --dest https://127.0.0.1:9/never/sky-action.git 2>&1)" || status=$?
if ! grep -q 'cannot read https://127.0.0.1:9/never/sky-action.git' <<<"$out"; then
  fail "token: expected an unreachable-destination error, got exit $status: $out"
fi
if grep -qF -e "$token" -e "$encoded" "$tmp/argv.log"; then
  fail "token: token appeared in git argv"
fi
if grep -F -e "$token" <<<"$out" >/dev/null; then
  fail "token: raw token printed"
fi
if [ "$(grep -cF -e "$encoded" <<<"$out")" != 1 ] || ! grep -qxF "::add-mask::$encoded" <<<"$out"; then
  fail "token: encoded token printed outside ::add-mask::"
fi

# 12. Publishing to https without a token fails before any network access.
status=0
out="$(cd "$src" && env -u SKY_ACTION_SYNC_TOKEN bash "$sync_sh" --prefix sky-action \
  --dest https://127.0.0.1:9/never/sky-action.git 2>&1)" || status=$?
if [ "$status" -eq 0 ] || ! grep -q 'SKY_ACTION_SYNC_TOKEN is required' <<<"$out"; then
  fail "no-token: expected refusal, got exit $status: $out"
fi

# 13. Bad arguments are rejected.
for bad in ../x /abs sky-action/ 'a b' .hidden -x; do
  status=0
  out="$(cd "$src" && bash "$sync_sh" --dry-run --prefix "$bad" --dest "$dest" 2>&1)" || status=$?
  if [ "$status" -eq 0 ]; then
    fail "bad prefix '$bad': accepted"
  fi
done

# 14. The destination moves between the check and the push (a race): the
#     plain push is rejected instead of overwriting it.
cat >"$tmp/shim/git" <<SHIM
#!/usr/bin/env bash
if [ "\$1" = push ]; then
  "$real_git" -C "$dest" update-ref refs/heads/main "$foreign"
fi
exec "$real_git" "\$@"
SHIM
run_sync_race() {
  status=0
  out="$(cd "$src" && PATH="$tmp/shim:$PATH" bash "$sync_sh" --prefix sky-action --dest "$dest" 2>&1)" || status=$?
}
run_sync_race
if [ "$status" -eq 0 ] || ! grep -q 'was rejected' <<<"$out"; then
  fail "race: expected a rejected push, got exit $status: $out"
elif [ "$(dest_head)" != "$foreign" ]; then
  fail "race: destination was overwritten"
fi
git -C "$dest" update-ref refs/heads/main "$second" "$foreign"

# 15. Without the race, the pending change publishes as a fast-forward.
run_sync third
if [ "$status" -ne 0 ] || ! grep -q 'plan:        fast-forward' <<<"$out"; then
  fail "third: exit $status: $out"
else
  assert_mirror third HEAD
  [ "$(git -C "$dest" rev-parse main~1)" = "$second" ] || fail "third: not a fast-forward of $second"
fi

if [ "$failures" -ne 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "ok"
