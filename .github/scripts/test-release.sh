#!/usr/bin/env bash
# Copyright 2026 Alberto Cavalcante. See LICENSE for licensing terms.
# Usage: test-release.sh DIR PLATFORM VERSION
#
# Runs the release files in DIR (from package-release.sh) for PLATFORM, such as
# linux-amd64, on a machine of that platform:
#
#   - checksum, licences and version of both archives
#   - every tool on a small project, and a start and shutdown of the server
#   - the install commands of the installation guide, from a local web server
#
# On Windows, run both PowerShell editions from Git Bash in a scratch directory.
set -euo pipefail

[[ $# == 3 ]] || {
  echo "usage: $0 DIR PLATFORM VERSION" >&2
  exit 2
}
files=$(cd -- "$1" && pwd)
platform=$2
version=$3
guide=$(cd -- "$(dirname -- "$0")/../.." && pwd)/docs/website/src/content/docs/getting-started/installation.mdx

work=$(mktemp -d)
server_pid=
cleanup() {
  if [[ -n $server_pid ]]; then
    kill "$server_pid" 2>/dev/null || :
    wait "$server_pid" 2>/dev/null || :
  fi
  # A file that Windows still holds must not turn a passed test into a failure.
  rm -rf "$work" || :
}
trap cleanup EXIT

# Git Bash must not rewrite arguments such as defs(//...) into Windows paths.
export MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*'
# skytest and sky-ci must not write to the files of the CI job.
unset SKY_CONFIG GITHUB_ACTIONS GITHUB_OUTPUT GITHUB_STEP_SUMMARY

exe='' extension=tar.gz python=python3
[[ $platform != windows-* ]] || exe=.exe extension=zip python=python
sha256='sha256sum'
[[ $platform != darwin-* ]] || sha256='shasum -a 256'

# skydap shipped after v0.1.0-rc.2; keep pull_request archive checks against
# older published releases green while requiring skydap in every snapshot and
# subsequent release.
has_dap=1
case $version in
  v0.1.0-rc.1 | v0.1.0-rc.2) has_dap=0 ;;
esac

fail() {
  echo "FAILED: $*" >&2
  exit 1
}

# expect EXIT TEXT COMMAND... runs COMMAND: it must exit with EXIT and print TEXT
# (empty: any output).
expect() {
  local want=$1 text=$2 got=0
  shift 2
  "$@" >"$work/output" 2>&1 || got=$?
  if [[ $got != "$want" ]] || { [[ -n $text ]] && ! grep -Fq -- "$text" "$work/output"; }; then
    cat "$work/output" >&2
    fail "want exit $want and \"$text\", got exit $got: $*"
  fi
}

# tool NAME ARGS... runs a tool of the archive that is under test.
tool() {
  local name=$1
  shift
  case $archive in
    sky-tools-*)
      [[ $name != ci ]] || name=-ci
      "$bin/sky$name$exe" "$@"
      ;;
    *) "$bin/sky$exe" "$name" "$@" ;;
  esac
}

message() {
  printf 'Content-Length: %d\r\n\r\n%s' "${#1}" "$1"
}

test_tools() {
  mkdir "$work/project"
  cd "$work/project"
  printf '"""A small module."""\n\ndef double(x):\n    """Return x times two."""\n    return x * 2\n' >lib.star
  printf 'load("lib.star", "double")\n\ndef test_double():\n    assert.eq(double(2), 4)\n' >lib_test.star
  printf '"""Bad."""\n\nload("lib.star", "double")\n' >unused.star
  printf 'def f():\n    return missing_name\n' >undefined.star
  printf 'x=1\n' >format.star

  expect 1 'format.star' tool fmt -check format.star
  expect 0 '' tool fmt -w format.star
  [[ $(cat format.star) == 'x = 1' ]] || fail 'skyfmt -w did not format the file'
  expect 0 '' tool lint lib.star
  expect 2 '"double" is unused' tool lint unused.star
  expect 0 'no issues found' tool check lib.star
  expect 1 'undefined: missing_name' tool check undefined.star
  expect 0 'test_double' tool query 'defs(//...)'
  expect 0 'Return x times two.' tool doc lib.star
  expect 0 '12340' tool repl -e '20 * 617'
  expect 0 '1 passed, 0 failed' tool test -coverage -coverprofile cov.json lib_test.star
  expect 0 'Total: 100.0%' tool cov cov.json
  tool test -json lib_test.star >results.json || fail 'skytest -json'
  expect 0 'Passed:  1' tool ci <results.json

  {
    message '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}'
    message '{"jsonrpc":"2.0","method":"initialized","params":{}}'
    message '{"jsonrpc":"2.0","id":2,"method":"shutdown"}'
    message '{"jsonrpc":"2.0","method":"exit"}'
  } >server.in
  expect 0 '"hoverProvider":true' tool ls <server.in
  grep -Fq '"id":2,"result":null' "$work/output" || fail 'skyls did not answer shutdown'

  if [[ $has_dap == 1 ]]; then
    {
      message '{"seq":1,"type":"request","command":"initialize","arguments":{"adapterID":"test"}}'
      message '{"seq":2,"type":"request","command":"disconnect","arguments":{}}'
    } >dap.in
    expect 0 '"supportsConditionalBreakpoints":true' tool dap <dap.in
    grep -Fq '"request_seq":2,"success":true,"command":"disconnect"' "$work/output" || fail 'skydap did not answer disconnect'
  fi

  # Older published archives predate project rules. Exercise the policy
  # boundary on the candidate artifacts before they can become a draft.
  if [[ ${SKY_TEST_RELEASE_LINT:-} == true ]]; then
    printf 'genrule(name = "a")\ngo_test(name = "b")\n' >BUILD
    cat >sky.toml <<'EOF'
[[lint.ban]]
id = "team/no-genrule"
call = "genrule"
message = "Use a team rule."

[[lint.require]]
id = "team/test-size"
call = "go_test"
args = ["size"]
EOF
    expect 2 'team/no-genrule' tool lint --format=compact BUILD
    grep -Fq 'team/test-size' "$work/output" || fail 'missing required argument finding'

    cat >>sky.toml <<'EOF'

[[lint.check]]
id = "team/check"
file = "missing.star"
function = "check"
EOF
    expect 1 'lint.check is not supported in this build' tool lint BUILD
  fi

  cd "$work"
  rm -r "$work/project"
}

# commands LANGUAGE prints the first example of the guide in that language that
# downloads a release, changed to download from the local server.
commands() {
  awk -v fence="\`\`\`$1" '
    $0 == "```" { if (copy && text ~ /releases\/download/) { printf "%s", text; exit } copy = 0 }
    copy { text = text $0 "\n" }
    $0 == fence { copy = 1; text = "" }
  ' "$guide" | sed "s|https://github.com/[^\" ]*/releases/download/[^\" ]*|$server|" >"$work/commands"
  grep -Fq "$server" "$work/commands" || fail "no $1 example with a download in the guide"
  cat "$work/commands"
}

# Exercise the optional PATH step only after the trial worked by explicit path.
path_example() {
  awk -v fence="\`\`\`$1" '
    /^## / { section = ($0 == "## Keep Sky on PATH") }
    section && $0 == fence { copy = 1; next }
    copy && $0 == "```" { exit }
    copy { print }
  ' "$guide"
}

# installed ARCHIVE DIR checks what the commands of the guide put into DIR.
installed() {
  expect 0 "sky $version " "$2/sky$exe" version
  if [[ $1 == sky-tools-* ]]; then
    expect 0 "skyls $version " "$2/skyls$exe" -version
    [[ $has_dap == 0 ]] || expect 0 "skydap $version " "$2/skydap$exe" -version
  fi
}

test_guide() {
  local home=$work/home shell port urls
  urls=$(grep -o 'https://[^" ]*/releases/download/[^" ]*' "$guide" | sort -u)
  [[ $urls =~ ^https://github.com/albertocavalcante/sky/releases/download/[^/[:space:]]+$ ]] ||
    fail "the guide must download everything from one release: $urls"
  # Not `python -m http.server`: it looks up the name of the host first, which
  # took 35 seconds on an Intel Mac of GitHub.
  (cd "$files" && exec "$python" -u -c '
import http.server, socketserver
server = socketserver.ThreadingTCPServer(("127.0.0.1", 0), http.server.SimpleHTTPRequestHandler)
print("port", server.server_address[1])
server.serve_forever()
') >"$work/server" 2>&1 &
  server_pid=$!
  for _ in {1..100}; do
    port=$(sed -n 's/^port \([0-9]*\).*/\1/p' "$work/server")
    [[ -z $port ]] || break
    sleep 0.2
  done
  [[ -n $port ]] || fail 'the local web server did not start'
  server=http://127.0.0.1:$port
  echo 'ok: local web server'

  for archive in "sky-$platform" "sky-tools-$platform"; do
    if [[ $platform == windows-* ]]; then
      commands powershell >"$work/install.ps1"
      if [[ $archive == sky-tools-* ]]; then
        sed 's/"sky-windows-amd64"/"sky-tools-windows-amd64"/' "$work/commands" >"$work/install.ps1"
      fi
      # PowerShell 5.1 can strip embedded quotes from native arguments.
      {
        cat <<'PS'
@'
def image_ref(repo, tag):
    return "%s:%s" % (repo, tag)
'@ | Set-Content -Encoding ASCII image.star
.\sky.exe repl -preload image.star -e "image_ref('team/api', 'v2')"
if ($LASTEXITCODE -ne 0) { throw "Preloading image.star failed" }
PS
        path_example powershell
        cat <<'PS'
if ((Get-Command sky.exe).Source -ne (Resolve-Path .\sky.exe).Path) { throw "Wrong sky on PATH" }
PS
      } >>"$work/install.ps1"
      for shell in powershell pwsh; do
        rm -rf "$work/download"
        mkdir "$work/download"
        (cd "$work/download" && expect 0 '[0, 1, 4, 9, 16]' "$shell" -NoProfile -NonInteractive -ExecutionPolicy Bypass \
          -Command "\$ErrorActionPreference = 'Stop'; . ../install.ps1")
        grep -Fq '"team/api:v2"' "$work/output" || fail "wrong image reference in $shell"
        installed "$archive" "$work/download/sky-trial/$archive"
        echo "ok: $shell"
      done
    else
      commands bash >"$work/install.sh"
      if [[ $archive == sky-tools-* ]]; then
        sed 's/^ARCHIVE=sky-/ARCHIVE=sky-tools-/' "$work/commands" >"$work/install.sh"
      fi
      path_example bash >>"$work/install.sh"
      cat >>"$work/install.sh" <<'BASH'
test "$(command -v sky)" = "$PWD/sky"
BASH
      rm -rf "$work/download" "$home"
      mkdir "$work/download" "$home"
      (cd "$work/download" && HOME=$home expect 0 '[0, 1, 4, 9, 16]' bash -e ../install.sh)
      installed "$archive" "$work/download/sky-trial/$archive"
    fi
    echo "ok: tried $archive with the commands of the guide"
  done

  if [[ $platform == linux-amd64 ]]; then
    commands yaml | sed -n '/run: |/,$ s/^    //p' >"$work/ci.sh"
    rm -rf "$work/download" "$home"
    mkdir "$work/download" "$home"
    (cd "$work/download" && HOME=$home GITHUB_PATH=$work/path bash -e ../ci.sh) || fail 'the CI example'
    installed "sky-$platform" "$(cat "$work/path")"
    echo 'ok: the CI example of the guide'
  fi
}

# The logs are also a record of how the machines differ.
"$python" -c 'import os, platform; print("machine:", platform.platform(), platform.machine(), os.cpu_count(), "processors")'

for archive in "sky-$platform" "sky-tools-$platform"; do
  cd "$files"
  grep -F " $archive.$extension" checksums.txt | $sha256 -c - || fail "checksum of $archive"

  cd "$work"
  if [[ $extension == zip ]]; then
    # Git Bash has no unzip.
    (cd "$files" && "$python" -m zipfile -e "$archive.zip" "$(cygpath -w "$work")")
  else
    tar -xzf "$files/$archive.tar.gz"
  fi
  bin=$work/$archive
  [[ -s $bin/LICENSE && -s $bin/ThirdPartyNotices.txt ]] || fail "$archive lacks its licences"

  # A program that is new in the release needs a test here first.
  want='LICENSE ThirdPartyNotices.txt sky'
  if [[ $archive == sky-tools-* ]]; then
    if [[ $has_dap == 1 ]]; then
      want+=' sky-ci skycheck skycov skydap skydoc skyfmt skylint skyls skyquery skyrepl skytest'
    else
      want+=' sky-ci skycheck skycov skydoc skyfmt skylint skyls skyquery skyrepl skytest'
    fi
  fi
  got=$(cd "$bin" && for file in *; do echo "${file%"$exe"}"; done | LC_ALL=C sort | xargs)
  [[ $got == "$want" ]] || fail "$archive has: $got; want: $want"

  expect 0 "sky $version " "$bin/sky$exe" version
  if [[ $archive == sky-tools-* ]]; then
    # This sky has no tools inside: it starts the programs beside it.
    expect 0 'Formats Starlark files' "$bin/sky$exe" fmt --help
    mkdir "$work/alone"
    cp "$bin/sky$exe" "$work/alone/"
    if PATH=/usr/bin:/bin "$work/alone/sky$exe" fmt --help >"$work/output" 2>&1; then
      fail "$archive has the sky with every tool"
    fi
    # sky-ci has no version flag; test_tools runs it.
    tools=(fmt lint check query doc test repl ls cov)
    [[ $has_dap == 0 ]] || tools+=(dap)
    for name in "${tools[@]}"; do
      expect 0 "sky$name $version " "$bin/sky$name$exe" -version
    done
  fi
  test_tools
  echo "ok: $archive runs"
done
test_guide
echo "test-release: $platform $version ok"
