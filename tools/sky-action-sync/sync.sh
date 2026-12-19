#!/usr/bin/env bash
# Publish one directory of this repository as the root of another repository,
# with its history. .github/workflows/sky-action-sync.yml uses it to mirror
# sky-action/ into github.com/albertocavalcante/sky-action.
#
# Mapping (deterministic: every run recomputes the same commit IDs):
#   - Walk the first-parent history of the source ref, oldest first.
#   - Every commit that changes the prefix directory becomes one commit whose
#     tree is <commit>:<prefix>, on top of the previous mirrored commit.
#   - The author line is copied byte for byte, and the message is copied. The
#     committer is Eukia[bot] with the source commit's committer date. A final
#     line "Source-Commit: <label>@<full sha>" links each commit to its origin;
#     it joins the message's last paragraph when that is already a trailer
#     block.
#
# Publishing never rewrites the destination branch:
#   - branch missing (empty repository): create it
#   - branch at the mirrored head: nothing to do
#   - branch behind (an ancestor): fast-forward push
#   - branch ahead: nothing to do only when its tip is exactly the mirror of a
#     newer first-parent source commit that this clone has (an older run that
#     finished after a newer one); otherwise an error
#   - anything else (diverged): an error for a human to resolve
#
# Usage:
#   sync.sh [--dry-run] --prefix DIR --dest URL [--branch NAME]
#           [--source-ref REF] [--source-label OWNER/REPO]
#
# Run it from the root of a full (non-shallow) clone of the source repository.
# Needs bash >= 4.4 and git >= 2.31.
#
# Environment:
#   SKY_ACTION_SYNC_TOKEN  token for an https:// destination; not needed for a
#                          local path or file:// URL. It is removed from the
#                          environment before any command runs. Git receives it
#                          only as an HTTP header in GIT_CONFIG_* environment
#                          variables scoped to the destination URL: never in
#                          argv, a remote URL, a credential store, a trace or
#                          the log.
set -euo pipefail
set +x

# Take the token out of the environment first, so no child process inherits it.
token="${SKY_ACTION_SYNC_TOKEN:-}"
unset SKY_ACTION_SYNC_TOKEN
# Git tracing (GIT_TRACE, GIT_TRACE2_EVENT with config parameters, curl
# tracing) can write request headers to a file or stderr.
unset "${!GIT_TRACE@}" GIT_CURL_VERBOSE
# Byte-oriented text processing, English messages.
export LC_ALL=C

readonly COMMITTER_NAME='Eukia[bot]'
readonly COMMITTER_EMAIL='eukia[bot]@users.noreply.github.com'
readonly EMPTY_TREE='4b825dc642cb6eb9a060e54bf8d69288fbee4904'

die() {
  if [ "${GITHUB_ACTIONS:-}" = true ]; then
    echo "::error::$*"
  fi
  echo "error: $*" >&2
  exit 1
}

usage() {
  sed -n 's/^#   sync.sh/sync.sh/p; s/^#           \[/        [/p' "$0" >&2
  exit 2
}

if [ "${BASH_VERSINFO[0]}" -lt 4 ] ||
  { [ "${BASH_VERSINFO[0]}" -eq 4 ] && [ "${BASH_VERSINFO[1]}" -lt 4 ]; }; then
  die "bash >= 4.4 is required (found $BASH_VERSION)"
fi
git_version="$(git --version)" || die "git is not available"
[[ "$git_version" =~ ^git\ version\ ([0-9]+)\.([0-9]+) ]] || die "cannot parse '$git_version'"
if [ "${BASH_REMATCH[1]}" -lt 2 ] ||
  { [ "${BASH_REMATCH[1]}" -eq 2 ] && [ "${BASH_REMATCH[2]}" -lt 31 ]; }; then
  # GIT_CONFIG_COUNT/KEY/VALUE environment variables arrived in git 2.31.
  die "git >= 2.31 is required (found $git_version)"
fi

dry_run=false
prefix=''
dest=''
branch='main'
source_ref='HEAD'
source_label='albertocavalcante/sky'

while [ "$#" -gt 0 ]; do
  case "$1" in
    --dry-run) dry_run=true ;;
    --prefix | --dest | --branch | --source-ref | --source-label)
      [ "$#" -ge 2 ] || usage
      case "$1" in
        --prefix) prefix="$2" ;;
        --dest) dest="$2" ;;
        --branch) branch="$2" ;;
        --source-ref) source_ref="$2" ;;
        --source-label) source_label="$2" ;;
      esac
      shift
      ;;
    -h | --help) usage ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage
      ;;
  esac
  shift
done

[ -n "$prefix" ] && [ -n "$dest" ] || usage
# A plain relative directory: safe in pathspecs, cat-file input and output.
# Components cannot start with '.', which rules out . and .. as well.
if ! [[ "$prefix" =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$ ]]; then
  die "--prefix must be a relative directory like dir/sub: $prefix"
fi
for value in "$dest" "$source_ref"; do
  case "$value" in
    -*) die "--dest and --source-ref must not start with '-': $value" ;;
  esac
done
git check-ref-format --branch "$branch" >/dev/null 2>&1 || die "invalid --branch: $branch"
[[ "$source_label" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] ||
  die "--source-label must look like owner/repo: $source_label"

export GIT_TERMINAL_PROMPT=0

# add_git_config KEY VALUE: config for every git child through the
# environment, never through argv or a config file.
add_git_config() {
  local i="${GIT_CONFIG_COUNT:-0}"
  export "GIT_CONFIG_KEY_$i=$1" "GIT_CONFIG_VALUE_$i=$2"
  export GIT_CONFIG_COUNT=$((i + 1))
}

# Reading and writing commit objects must not depend on the caller's config.
add_git_config i18n.commitEncoding UTF-8
add_git_config i18n.logOutputEncoding UTF-8

case "$dest" in
  https://*)
    # No credential helper: nothing looked up, nothing stored.
    add_git_config credential.helper ''
    if [ -n "$token" ]; then
      # printf is a builtin, so the token reaches base64 on stdin, not argv.
      auth="$(printf 'x-access-token:%s' "$token" | base64 | tr -d '\n')"
      if [ "${GITHUB_ACTIONS:-}" = true ]; then
        # A workflow command: the runner consumes it and masks the value.
        echo "::add-mask::$auth"
      fi
      # Scoped to the destination URL: git sends it nowhere else.
      add_git_config "http.$dest.extraheader" "AUTHORIZATION: basic $auth"
      unset auth
    elif [ "$dry_run" = false ]; then
      die "SKY_ACTION_SYNC_TOKEN is required to publish to $dest"
    fi
    ;;
esac
unset token

[ "$(git rev-parse --is-shallow-repository)" = false ] ||
  die "the source clone is shallow; the mirror needs full history (fetch-depth: 0)"
source_commit="$(git rev-parse --verify --quiet "$source_ref^{commit}")" ||
  die "cannot resolve --source-ref $source_ref"
git cat-file -e "$source_commit:$prefix" 2>/dev/null ||
  die "$prefix does not exist at $source_commit; refusing to publish an empty tree"
[ "$(git cat-file -t "$source_commit:$prefix")" = tree ] ||
  die "$prefix is not a directory at $source_commit"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# is_trailer_block TEXT: every line is "Key: value" or a continuation line.
is_trailer_block() {
  ! grep -qvE '^([A-Za-z0-9][A-Za-z0-9-]*: .*|[[:space:]]+.*)$' <<<"$1"
}

# header_line FILE KEY: the first "KEY ..." line of a raw commit's header.
header_line() {
  awk -v key="$2" '/^$/ { exit } index($0, key " ") == 1 { print; exit }' "$1"
}

# map_history COMMIT: compute the mirror of COMMIT's first-parent history.
# Sets mapped (the mirrored head) and mapped_count. Writes commit objects only.
map_history() {
  local target="$1" commit kind tree previous_tree='' author committer date encoding
  local body last separator trailer
  mapped=''
  mapped_count=0
  # One line per first-parent commit: "<commit> tree <oid>", or
  # "<commit> <commit>:<prefix> missing".
  git rev-list --reverse --first-parent "$target" >"$work/commits" ||
    die "cannot list the history of $target"
  sed "s|\$|:$prefix|" "$work/commits" |
    git cat-file --batch-check='%(objecttype) %(objectname)' >"$work/trees" ||
    die "cannot read the $prefix trees of $target"
  paste -d ' ' "$work/commits" "$work/trees" >"$work/history"

  while read -r commit kind tree <&3; do
    if [ "$tree" = missing ]; then
      [ -n "$mapped" ] || continue # the directory does not exist yet
      tree="$EMPTY_TREE"           # the directory was deleted at this commit
    elif [ "$kind" != tree ]; then
      die "$prefix is a $kind, not a directory, at $commit"
    fi
    [ "$tree" != "$previous_tree" ] || continue

    git cat-file commit "$commit" >"$work/raw" || die "cannot read $commit"
    author="$(header_line "$work/raw" author)"
    committer="$(header_line "$work/raw" committer)"
    encoding="$(header_line "$work/raw" encoding)"
    date="${committer##*> }"
    [ -n "$author" ] && [[ "$date" =~ ^[0-9]+\ [+-][0-9]{4}$ ]] ||
      die "cannot read the author or committer date of $commit"

    # The raw message (everything after the first empty line of the object),
    # without trailing newlines, plus the trailer. Built here rather than with
    # git interpret-trailers, whose output can change between git versions.
    body="$(sed '1,/^$/d' "$work/raw")"
    trailer="Source-Commit: $source_label@$commit"
    if [ -z "$body" ]; then
      printf '%s\n' "$trailer" >"$work/message"
    else
      # Join an existing final trailer block (Co-authored-by: ...), else start one.
      last="${body##*$'\n\n'}"
      separator=$'\n\n'
      if [ "$last" != "$body" ] && is_trailer_block "$last"; then
        separator=$'\n'
      fi
      printf '%s%s%s\n' "$body" "$separator" "$trailer" >"$work/message"
    fi

    # Written as a raw object so the author line stays byte-exact: building
    # it from an identity would normalise names and refuse an empty one.
    {
      printf 'tree %s\n' "$tree"
      [ -z "$mapped" ] || printf 'parent %s\n' "$mapped"
      printf '%s\n' "$author"
      printf 'committer %s <%s> %s\n' "$COMMITTER_NAME" "$COMMITTER_EMAIL" "$date"
      [ -z "$encoding" ] || printf '%s\n' "$encoding"
      printf '\n'
      cat "$work/message"
    } >"$work/object"
    # hash-object checks the object (as fsck does) before writing it.
    mapped="$(git hash-object -t commit -w --stdin <"$work/object")" ||
      die "cannot write the mirror of $commit"
    previous_tree="$tree"
    mapped_count=$((mapped_count + 1))
  done 3<"$work/history" </dev/null

  [ -n "$mapped" ] || die "no commit of $target contains $prefix"
  [ "$(git rev-parse "$mapped^{tree}")" = "$(git rev-parse "$target:$prefix")" ] ||
    die "internal error: the mirror's tree differs from $target:$prefix"
}

# is_newer_mirror TIP: TIP is exactly the mirror of a source commit that this
# clone has and that is a first-parent descendant of source_commit.
is_newer_mirror() {
  local tip="$1" last newer
  last="$(git cat-file commit "$tip" | tail -n 1)" || return 1
  [[ "$last" =~ ^Source-Commit:\ ([^@]+)@([0-9a-f]{40})$ ]] || return 1
  [ "${BASH_REMATCH[1]}" = "$source_label" ] || return 1
  newer="${BASH_REMATCH[2]}"
  git cat-file -e "$newer^{commit}" 2>/dev/null || return 1
  # A file, not a pipe into grep -q: an early grep exit would fail the pipe.
  git rev-list --first-parent "$newer" >"$work/newer-history" || return 1
  [ "$newer" != "$source_commit" ] && grep -qx "$source_commit" "$work/newer-history" ||
    return 1
  map_history "$newer"
  [ "$mapped" = "$tip" ]
}

# 1. Map the source history to mirrored commits.
map_history "$source_commit"
head="$mapped"
count="$mapped_count"

# 2. Compare with the destination branch.
remote_ref="refs/heads/$branch"
listing="$(git ls-remote "$dest" "$remote_ref")" || die "cannot read $dest"
remote="$(awk -v ref="$remote_ref" '$2 == ref { print $1 }' <<<"$listing")"

if [ -z "$remote" ]; then
  plan=create
elif [ "$remote" = "$head" ]; then
  plan=up-to-date
else
  git fetch --quiet --no-tags --no-write-fetch-head "$dest" \
    "+$remote_ref:refs/sky-action-sync/destination" </dev/null ||
    die "cannot fetch $remote_ref from $dest"
  fetched="$(git rev-parse refs/sky-action-sync/destination)" ||
    die "cannot resolve the fetched destination"
  git update-ref -d refs/sky-action-sync/destination
  if git merge-base --is-ancestor "$fetched" "$head"; then
    plan=fast-forward
  elif git merge-base --is-ancestor "$head" "$fetched"; then
    if is_newer_mirror "$fetched"; then
      plan=destination-ahead
    else
      plan=unexpected
    fi
  else
    plan=diverged
  fi
fi

echo "source:      $source_label@$source_commit ($prefix)"
echo "mirrored:    $head ($count commits)"
echo "destination: $dest $remote_ref at ${remote:-<missing>}"
echo "plan:        $plan"

summary() {
  [ -n "${GITHUB_STEP_SUMMARY:-}" ] || return 0
  {
    echo "### Publish $prefix"
    echo
    echo "| Source commit | Mirrored head | Destination before | Result |"
    echo "| --- | --- | --- | --- |"
    echo "| \`$source_commit\` | \`$head\` | \`${remote:-missing}\` | $1 |"
  } >>"$GITHUB_STEP_SUMMARY"
}

case "$plan" in
  up-to-date | destination-ahead)
    summary "nothing to do ($plan)"
    echo "nothing to publish"
    exit 0
    ;;
  unexpected)
    summary "unexpected destination tip: not published"
    die "unexpected destination tip $fetched on $dest $remote_ref: it contains the mirror of $source_commit plus commits that are not the mirror of a newer source commit; refusing to continue. Inspect the destination and repair it by hand."
    ;;
  diverged)
    summary "diverged: not published"
    die "$dest $remote_ref ($fetched) is not part of the mirrored history of $source_commit; refusing to overwrite it. Compare both histories and repair the destination by hand."
    ;;
esac

if [ "$dry_run" = true ]; then
  summary "dry run: would $plan"
  echo "dry run: would push $head to $remote_ref ($plan)"
  exit 0
fi

# 3. Publish. A plain push: the server rejects anything but a fast-forward.
git push --quiet --no-verify "$dest" "$head:$remote_ref" </dev/null ||
  die "push to $dest $remote_ref was rejected"
after="$(git ls-remote "$dest" "$remote_ref" | awk -v ref="$remote_ref" '$2 == ref { print $1 }')" ||
  die "cannot read $dest after the push"
[ "$after" = "$head" ] || die "$dest $remote_ref is at ${after:-<missing>} after the push, expected $head"
summary "published ($plan)"
echo "published $head to $dest $remote_ref"
