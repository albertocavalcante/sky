#!/usr/bin/env bash
# Publish one directory of this repository as the root of another repository,
# with its history. .github/workflows/sky-action-sync.yml uses it to mirror
# sky-action/ into github.com/albertocavalcante/sky-action.
#
# Mapping (deterministic: every run recomputes the same commit IDs):
#   - Walk the first-parent history of the source ref, oldest first.
#   - Every commit that changes the prefix directory becomes one commit whose
#     tree is <commit>:<prefix>, on top of the previous mirrored commit.
#   - Author name, email and date, and the message, are copied. The committer
#     is Eukia[bot] with the source commit's committer date. A final trailer
#     "Source-Commit: <label>@<full sha>" links each commit to its origin; it
#     joins the message's last paragraph when that is already a trailer block.
#
# Publishing never rewrites the destination branch:
#   - branch missing (empty repository): create it
#   - branch at the mirrored head: nothing to do
#   - branch behind (an ancestor): fast-forward push
#   - branch ahead (a newer source commit is already published): nothing to do
#   - anything else (diverged): stop with an error for a human to resolve
#
# Usage:
#   sync.sh [--dry-run] --prefix DIR --dest URL [--branch NAME]
#           [--source-ref REF] [--source-label OWNER/REPO]
#
# Run it from the root of a full (non-shallow) clone of the source repository.
#
# Environment:
#   SKY_ACTION_SYNC_TOKEN  token for an https:// destination; not needed for a
#                          local path or file:// URL. Git receives it only as an
#                          HTTP header in GIT_CONFIG_* environment variables
#                          scoped to the destination URL: never in argv, a
#                          remote URL, a credential store or the log.
set -euo pipefail
set +x

readonly COMMITTER_NAME='Eukia[bot]'
readonly COMMITTER_EMAIL='eukia[bot]@users.noreply.github.com'
readonly EMPTY_TREE='4b825dc642cb6eb9a060e54bf8d69288fbee4904'

die() {
  echo "error: $*" >&2
  exit 1
}

usage() {
  sed -n 's/^#   sync.sh/sync.sh/p; s/^#           \[/        [/p' "$0" >&2
  exit 2
}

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

# No prompts and no tracing that could log request headers.
unset GIT_TRACE GIT_TRACE_CURL GIT_TRACE_PACKET GIT_TRACE_SETUP GIT_CURL_VERBOSE
export GIT_TERMINAL_PROMPT=0

# add_git_config KEY VALUE: config for every git child through the
# environment (git >= 2.31), never through argv or a config file.
add_git_config() {
  local i="${GIT_CONFIG_COUNT:-0}"
  export "GIT_CONFIG_KEY_$i=$1" "GIT_CONFIG_VALUE_$i=$2"
  export GIT_CONFIG_COUNT=$((i + 1))
}

# Commit objects must not depend on the caller's git config.
add_git_config commit.gpgSign false
add_git_config i18n.commitEncoding UTF-8

case "$dest" in
  https://*)
    # No credential helper: nothing looked up, nothing stored.
    add_git_config credential.helper ''
    if [ -n "${SKY_ACTION_SYNC_TOKEN:-}" ]; then
      # printf is a builtin, so the token reaches base64 on stdin, not argv.
      auth="$(printf 'x-access-token:%s' "$SKY_ACTION_SYNC_TOKEN" | base64 | tr -d '\n')"
      if [ "${GITHUB_ACTIONS:-}" = true ]; then
        # A workflow command: the runner consumes it and masks the value.
        echo "::add-mask::$auth"
      fi
      add_git_config "http.$dest.extraheader" "AUTHORIZATION: basic $auth"
      unset auth
    elif [ "$dry_run" = false ]; then
      die "SKY_ACTION_SYNC_TOKEN is required to publish to $dest"
    fi
    ;;
esac
unset SKY_ACTION_SYNC_TOKEN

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

# 1. Map the source history to mirrored commits. One line per first-parent
#    commit: "<commit> tree <oid>", or "<commit> <commit>:<prefix> missing".
git rev-list --reverse --first-parent "$source_commit" >"$work/commits"
sed "s|\$|:$prefix|" "$work/commits" |
  git cat-file --batch-check='%(objecttype) %(objectname)' >"$work/trees"
paste -d ' ' "$work/commits" "$work/trees" >"$work/history"

# is_trailer_block TEXT: every line is "Key: value" or a continuation line.
is_trailer_block() {
  ! grep -qvE '^([A-Za-z0-9][A-Za-z0-9-]*: .*|[[:space:]]+.*)$' <<<"$1"
}

head=''
previous_tree=''
count=0
while read -r commit kind tree <&3; do
  if [ "$tree" = missing ]; then
    [ -n "$head" ] || continue # the directory does not exist yet
    tree="$EMPTY_TREE"         # the directory was deleted at this commit
  elif [ "$kind" != tree ]; then
    die "$prefix is a $kind, not a directory, at $commit"
  fi
  [ "$tree" != "$previous_tree" ] || continue

  meta=()
  mapfile -d '' -t meta < <(
    git show -s --no-show-signature --date=raw \
      --pretty='format:%an%x00%ae%x00%ad%x00%cd%x00' "$commit"
  )
  [ "${#meta[@]}" -eq 4 ] || die "cannot read the metadata of $commit"
  # The raw message (everything after the first empty line of the object),
  # without trailing newlines, plus the trailer. Built here rather than with
  # git interpret-trailers, whose output can change between git versions.
  body="$(git cat-file commit "$commit" | sed '1,/^$/d')"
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

  parent=()
  [ -z "$head" ] || parent=(-p "$head")
  head="$(
    GIT_AUTHOR_NAME="${meta[0]}" GIT_AUTHOR_EMAIL="${meta[1]}" \
      GIT_AUTHOR_DATE="${meta[2]}" GIT_COMMITTER_NAME="$COMMITTER_NAME" \
      GIT_COMMITTER_EMAIL="$COMMITTER_EMAIL" GIT_COMMITTER_DATE="${meta[3]}" \
      git commit-tree --no-gpg-sign "$tree" "${parent[@]}" -F "$work/message" </dev/null
  )"
  previous_tree="$tree"
  count=$((count + 1))
done 3<"$work/history" </dev/null

[ "$(git rev-parse "$head^{tree}")" = "$(git rev-parse "$source_commit:$prefix")" ] ||
  die "internal error: the mirrored head's tree differs from $source_commit:$prefix"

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
  fetched="$(git rev-parse refs/sky-action-sync/destination)"
  git update-ref -d refs/sky-action-sync/destination
  if git merge-base --is-ancestor "$fetched" "$head"; then
    plan=fast-forward
  elif git merge-base --is-ancestor "$head" "$fetched"; then
    plan=destination-ahead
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
  diverged)
    summary "diverged: not published"
    die "$dest $remote_ref ($remote) is not part of the mirrored history of $source_commit; refusing to overwrite it. Compare both histories and repair the destination by hand."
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
after="$(git ls-remote "$dest" "$remote_ref" | awk -v ref="$remote_ref" '$2 == ref { print $1 }')"
[ "$after" = "$head" ] || die "$dest $remote_ref is at ${after:-<missing>} after the push, expected $head"
summary "published ($plan)"
echo "published $head to $dest $remote_ref"
