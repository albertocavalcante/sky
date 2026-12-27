#!/usr/bin/env bash
set -euo pipefail

here=$(cd "$(dirname "$0")/../.." && pwd)
script="$here/tools/lefthook/check-local-paths.sh"

# 1. Verify today's working tree passes.
(cd "$here" && bash "$script" --tree)

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
while IFS= read -r variable; do unset "$variable"; done < <(git rev-parse --local-env-vars)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1

cd "$tmp"
git init -q
git config user.name "Test User"
git config user.email "test@example.com"

# Construct test paths without embedding literal machine paths in this file.
mac_home="/Users/""someone/project"
linux_home="/home/""someone/project"
vol_path="/Volumes/""Data/repo"
win_home="C:\\Users\\""someone\\project"

# Base commit containing an existing bad line (must NOT fail later commits that
# do not re-add it, because the check inspects added lines only).
printf 'legacy = "%s"\n' "$mac_home" >existing.txt
git add existing.txt
git commit -q -m "chore: seed baseline"

# 2. Placeholders stay allowed in staged files and commit messages.
cat >ok.txt <<'EOF'
mac = "/Users/me/project"
linux = "/home/user/workspace"
win = "C:\Users\me\repo"
EOF
git add ok.txt
bash "$script" --staged
printf 'test: verify /Users/me and /home/user\n' >msg.txt
bash "$script" --commit-msg msg.txt

# Editing another line in existing.txt must NOT trip on the untouched legacy line.
printf 'ok = "/home/user/a"\n' >>existing.txt
git add existing.txt
bash "$script" --staged
git commit -q -m "chore: allow placeholders and untouched legacy lines"

# 3. Real home directories and mounted volumes fail in staged diffs, naming file & line.
for bad in "$mac_home" "$linux_home" "$vol_path" "$win_home"; do
  printf 'line1\npath = "%s"\n' "$bad" >bad.txt
  git add bad.txt
  if out=$(bash "$script" --staged 2>&1); then
    echo "FAIL: expected --staged to reject $bad" >&2
    exit 1
  fi
  if ! grep -Fq "bad.txt:2:" <<<"$out"; then
    echo "FAIL: expected bad.txt:2: in output, got: $out" >&2
    exit 1
  fi
  git reset -q HEAD bad.txt
  rm -f bad.txt
done

# 4. Real home directory in a commit message fails, while comments (#) are ignored.
printf 'fix: load from %s\n' "$mac_home" >bad_msg.txt
if out=$(bash "$script" --commit-msg bad_msg.txt 2>&1); then
  echo "FAIL: expected --commit-msg to reject $mac_home" >&2
  exit 1
fi
if ! grep -Fq "bad_msg.txt:1:" <<<"$out"; then
  echo "FAIL: expected bad_msg.txt:1: in output, got: $out" >&2
  exit 1
fi
printf 'fix: clean subject\n# comment mentioning %s\n' "$mac_home" >comment_msg.txt
bash "$script" --commit-msg comment_msg.txt

# 5. Range mode catches both added lines and commit messages across commits.
base=$(git rev-parse HEAD)
printf 'clean = 1\n' >range_ok.txt
git add range_ok.txt
git commit -q -m "chore: mention $linux_home in message"
if bash "$script" --range "${base}..HEAD" 2>/dev/null; then
  echo "FAIL: expected --range to reject bad commit message" >&2
  exit 1
fi

echo "check-local-paths tests passed"
