#!/usr/bin/env bash
set -euo pipefail

# Checks whether bazel-contrib/buildtools has a newer stable release than the
# version pinned in go.mod (including major version bumps like v10 -> v11 that
# Go module updates miss because the major version is part of the module path).

go_mod="go.mod"
latest_tag=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --go-mod)
      go_mod="$2"
      shift 2
      ;;
    --latest-tag)
      latest_tag="$2"
      shift 2
      ;;
    *)
      echo "usage: $0 [--go-mod PATH] [--latest-tag TAG]" >&2
      exit 2
      ;;
  esac
done

pinned_line="$(grep -E '^[[:space:]]*github\.com/bazel-contrib/buildtools(/v[0-9]+)?[[:space:]]+v[0-9]+\.[0-9]+\.[0-9]+' "$go_mod" | head -n 1 || true)"
if [[ -z "$pinned_line" ]]; then
  echo "error: could not find github.com/bazel-contrib/buildtools pin in $go_mod" >&2
  exit 2
fi

pinned_version="$(awk '{print $2}' <<<"$pinned_line")"

if [[ -z "$latest_tag" ]]; then
  curl_args=(--fail --silent --show-error --location -H "Accept: application/vnd.github+json")
  if [[ -n "${GH_TOKEN:-}" ]]; then
    curl_args+=(-H "Authorization: Bearer ${GH_TOKEN}")
  fi
  latest_json="$(curl "${curl_args[@]}" "https://api.github.com/repos/bazel-contrib/buildtools/releases/latest")"
  latest_tag="$(python3 -c 'import json, sys; print(json.load(sys.stdin)["tag_name"])' <<<"$latest_json")"
fi

normalize_semver() {
  local raw="${1#v}"
  if [[ ! "$raw" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
    echo "error: unsupported semver tag: $1" >&2
    return 2
  fi
  printf '%d %d %d\n' "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}"
}

pinned_parts="$(normalize_semver "$pinned_version")"
latest_parts="$(normalize_semver "$latest_tag")"
read -r p_maj p_min p_pat <<<"$pinned_parts"
read -r l_maj l_min l_pat <<<"$latest_parts"

newer=0
if ((l_maj > p_maj)) ||
  ((l_maj == p_maj && l_min > p_min)) ||
  ((l_maj == p_maj && l_min == p_min && l_pat > p_pat)); then
  newer=1
fi

if ((newer == 1)); then
  msg="New bazel-contrib/buildtools release available: pinned ${pinned_version} in ${go_mod}, latest is ${latest_tag} (https://github.com/bazel-contrib/buildtools/releases/tag/${latest_tag})"
  echo "$msg"
  if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
    {
      echo "### New buildtools release detected"
      echo ""
      echo "- Pinned in \`${go_mod}\`: \`${pinned_version}\`"
      echo "- Latest upstream release: [\`${latest_tag}\`](https://github.com/bazel-contrib/buildtools/releases/tag/${latest_tag})"
    } >>"$GITHUB_STEP_SUMMARY"
  fi
  exit 1
fi

echo "buildtools is up to date: pinned ${pinned_version}, latest ${latest_tag}"
if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
  echo "buildtools is up to date: pinned \`${pinned_version}\`, latest \`${latest_tag}\`." >>"$GITHUB_STEP_SUMMARY"
fi
