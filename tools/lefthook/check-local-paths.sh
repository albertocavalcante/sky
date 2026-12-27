#!/usr/bin/env bash
set -euo pipefail

# Rejects developer-local absolute paths (/Users/<name>, /home/<name>,
# /Volumes/<name>, and Windows drive:\Users\<name>) in added diff lines,
# commit messages, or tracked files. Common test placeholders (/Users/me,
# /home/user, C:\Users\me, etc.) stay allowed.

usage() {
  cat <<'EOF' >&2
usage: check-local-paths.sh (--staged | --commit-msg FILE | --range BASE..HEAD | --tree)
EOF
  exit 2
}

# scan_text reads lines formatted as "SOURCE\tLINE_NO\tTEXT" on stdin and prints
# a diagnostic for every line containing a disallowed local absolute path.
scan_text() {
  awk '
    function is_allowed_user(name,    low) {
      low = tolower(name)
      return (low == "me" || low == "user" || low == "username" || low == "example")
    }
    function check_line(src, lineno, line,    rest, m, seg, user, hit) {
      rest = line
      while (match(rest, /(^|[^A-Za-z0-9_.-])((\/Users\/|\/home\/|\/Volumes\/|[A-Za-z]:[\/\\]Users[\/\\])[A-Za-z0-9][A-Za-z0-9._-]*)/)) {
        seg = substr(rest, RSTART, RLENGTH)
        rest = substr(rest, RSTART + RLENGTH)
        # Drop any leading boundary delimiter captured by (^|[^A-Za-z0-9_.-]).
        if (seg !~ /^(\/Users\/|\/home\/|\/Volumes\/|[A-Za-z]:[\/\\]Users[\/\\])/) {
          seg = substr(seg, 2)
        }
        # Extract the user or volume name segment immediately following the prefix.
        user = seg
        if (seg ~ /^\/Volumes\//) {
          # Mounted volume names are always local machine paths.
          printf "%s:%s: local absolute path \"%s\" found; use a relative path, $HOME, or a placeholder such as /Users/me or /home/user\n", src, lineno, seg > "/dev/stderr"
          found = 1
          continue
        }
        sub(/^(\/Users\/|\/home\/|[A-Za-z]:[\/\\]Users[\/\\])/, "", user)
        if (is_allowed_user(user)) {
          continue
        }
        printf "%s:%s: local absolute path \"%s\" found; use a relative path, $HOME, or a placeholder such as /Users/me or /home/user\n", src, lineno, seg > "/dev/stderr"
        found = 1
      }
    }
    BEGIN { FS = "\t"; found = 0 }
    {
      src = $1
      lineno = $2
      sub(/^[^\t]*\t[^\t]*\t/, "")
      check_line(src, lineno, $0)
    }
    END { exit found }
  '
}

# scan_diff parses unified=0 git diff output on stdin and emits only added
# lines with their target file path and 1-based line number.
scan_diff() {
  awk '
    /^\+\+\+ b\// {
      file = substr($0, 7)
      next
    }
    /^\+\+\+ \/dev\/null/ {
      file = ""
      next
    }
    /^@@ / {
      if (match($0, /\+[0-9]+/)) {
        lineno = substr($0, RSTART + 1, RLENGTH - 1) + 0
      }
      next
    }
    /^\+/ && file != "" {
      printf "%s\t%d\t%s\n", file, lineno, substr($0, 2)
      lineno++
      next
    }
  ' | scan_text
}

check_commit_msg_file() {
  local msg_file=$1
  awk '
    /^#/ { next }
    { printf "%s\t%d\t%s\n", FILENAME, FNR, $0 }
  ' "$msg_file" | scan_text
}

check_range() {
  local range=$1
  local status=0
  if ! git diff --unified=0 --no-color --diff-filter=ACMR "$range" | scan_diff; then
    status=1
  fi
  # Check every commit message in the range.
  local commits commit msg_tmp
  commits=$(git rev-list "$range")
  if [ -n "$commits" ]; then
    msg_tmp=$(mktemp)
    trap 'rm -f "$msg_tmp"' RETURN
    while IFS= read -r commit; do
      [ -n "$commit" ] || continue
      git show -s --format=%B "$commit" >"$msg_tmp"
      if ! awk -v c="commit ${commit:0:12}" '{ printf "%s\t%d\t%s\n", c, NR, $0 }' "$msg_tmp" | scan_text; then
        status=1
      fi
    done <<<"$commits"
  fi
  return "$status"
}

check_tree() {
  git grep -nI -E '(/Users/|/home/|/Volumes/|[A-Za-z]:[/\\]Users[/\\])' |
    awk -F: '{
        file = $1
        line = $2
        sub(/^[^:]*:[^:]*:/, "")
        printf "%s\t%s\t%s\n", file, line, $0
      }' |
    scan_text
}

case "${1:-}" in
  --staged)
    [ "$#" -eq 1 ] || usage
    git diff --cached --unified=0 --no-color --diff-filter=ACMR | scan_diff
    ;;
  --commit-msg)
    [ "$#" -eq 2 ] || usage
    check_commit_msg_file "$2"
    ;;
  --range)
    [ "$#" -eq 2 ] || usage
    check_range "$2"
    ;;
  --tree)
    [ "$#" -eq 1 ] || usage
    check_tree
    ;;
  *)
    usage
    ;;
esac
