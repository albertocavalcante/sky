#!/usr/bin/env bash
# Exercise two independent scratch lifecycles on the same runner. Only the
# job-owned output bases below are started or stopped.
set -euo pipefail

: "${SKY_CI_SCRATCH:?ci-scratch must run first}"
: "${SKY_CI_BIN:?ci-scratch must run first}"
bazel="$SKY_CI_BIN/bazel"
probe="$SKY_CI_SCRATCH/bazel-probe"
workspace="$probe/workspace"
mkdir -p "$workspace"
printf 'module(name = "scratch_lifecycle")\n' >"$workspace/MODULE.bazel"
printf 'filegroup(name = "probe", srcs = ["input.txt"])\n' >"$workspace/BUILD.bazel"
printf 'scratch lifecycle\n' >"$workspace/input.txt"

command -v jcmd >/dev/null || {
  echo 'jcmd is required to inspect the server temp property' >&2
  exit 1
}
first_pid=''
for phase in one two; do
  life="$probe/$phase"
  tmp="$life/tmp"
  output="$life/output"
  mkdir -p "$tmp"
  # If any command fails, the ci-scratch post action still owns this exact
  # output base and must stop it before reclaiming the scratch directory.
  (
    cd "$workspace"
    export TMPDIR="$tmp"
    "$bazel" --ignore_all_rc_files --output_base="$output" \
      --host_jvm_args=-Xmx2g --host_jvm_args="-Djava.io.tmpdir=$tmp" build --jobs=2 //:probe
    "$bazel" --ignore_all_rc_files --output_base="$output" \
      --host_jvm_args=-Xmx2g --host_jvm_args="-Djava.io.tmpdir=$tmp" query //:probe >/dev/null
  )
  pid=$(cat "$output/server/server.pid.txt")
  [[ "$pid" =~ ^[1-9][0-9]*$ ]] || {
    echo "invalid Bazel server PID for $phase" >&2
    exit 1
  }
  # Print only the selected property; never emit the server's full properties.
  actual=$(TMPDIR="$tmp" timeout 20s jcmd "$pid" VM.system_properties | awk -F= '$1 == "java.io.tmpdir" {print substr($0, index($0, "=") + 1)}')
  if [[ "$actual" != "$tmp" ]]; then
    printf 'unexpected java.io.tmpdir for %s: %s\n' "$phase" "$actual" >&2
    exit 1
  fi
  printf 'lifecycle=%s server_pid=%s java.io.tmpdir=%s\n' "$phase" "$pid" "$actual"
  if [[ "$phase" == two && "$pid" == "$first_pid" ]]; then
    echo 'second lifecycle reused the first server PID' >&2
    exit 1
  fi
  first_pid="$pid"
  (
    cd "$workspace"
    TMPDIR="$tmp" "$bazel" --ignore_all_rc_files --output_base="$output" \
      --host_jvm_args=-Xmx2g --host_jvm_args="-Djava.io.tmpdir=$tmp" shutdown
  )
  for ((attempt = 0; attempt < 100; attempt++)); do
    if ! kill -0 "$pid" 2>/dev/null; then
      break
    fi
    sleep 0.1
  done
  if kill -0 "$pid" 2>/dev/null; then
    echo "Bazel server $pid still exists after shutdown" >&2
    exit 1
  fi
  chmod -R u+w "$life"
  rm -rf "$life"
  if [[ -e "$life" ]]; then
    echo "scratch lifecycle $phase was not removed" >&2
    exit 1
  fi
done
echo 'Bazel scratch lifecycle probe passed on one runner'
