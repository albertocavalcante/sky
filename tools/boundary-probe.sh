#!/usr/bin/env bash
# Checks with a real Bazel which code fails to load and which code loads.
# skycheck is for code that fails, skylint for code that could be better.
#
# BAZEL selects the program: BAZEL=/path/to/bazel tools/boundary-probe.sh
# It needs Bazel 7 or later, and the network for Bazel's own modules.
set -euo pipefail
bazel=$(command -v "${BAZEL:-bazel}")
[[ $bazel == /* ]] || bazel=$PWD/$bazel

tmp=$(mktemp -d)
cleanup() {
  chmod -R u+w "$tmp"
  rm -rf "$tmp"
}
trap cleanup EXIT
mkdir -p "$tmp/work" "$tmp/output"
cd "$tmp/work"
printf 'module(name = "boundary_probe")\n' >MODULE.bazel

# Bazelisk chooses the version by directory, so ask in the one of the query.
version=$("$bazel" --version </dev/null)
version=${version#bazel }
major=${version%%.*}
if [[ ! $major =~ ^[0-9]+$ || $major -lt 7 ]]; then
  echo "boundary probe requires Bazel 7 or later, got: $version" >&2
  exit 1
fi

names=()
since=()
messages=()

# add NAME SINCE MESSAGE BZL [BUILD]
# SINCE is the first major version from 7 on that rejects the code, or "never".
# MESSAGE is a part of Bazel's error.
add() {
  names+=("$1")
  since+=("$2")
  messages+=("$3")
  mkdir "$1"
  printf '%s\n' "$4" >"$1/defs.bzl"
  # Bazel prints this last target only if it has read the whole file.
  printf '%s\nfilegroup(name = "loaded")\n' "${5:-$call_run}" >"$1/BUILD.bazel"
}

noop='def run():
    pass'
call_run='load(":defs.bzl", "run")
run()'

# Code that fails.
add undefined_name 7 "name 'nope' is not defined" "def never_called():
    return nope
$noop"
add global_set_twice 7 "'A' redeclared at top level" "A = 1
A = 2
$noop"
add missing_argument 7 'missing 1 required positional argument: name' 'def greet(name):
    return name
def run():
    greet()'
add string_plus_list 7 'unsupported binary operation: string + list' 'def run():
    return "cups: " + ["tea"]'
add string_loop 7 "type 'string' is not iterable" 'def run():
    for _ in "abc":
        pass'
add dict_plus_dict 7 'unsupported binary operation: dict + dict' 'def run():
    return {"a": 1} + {"b": 2}'
add depset_loop 7 "type 'depset' is not iterable" 'def run():
    for _ in depset(["a"]):
        pass'
add depset_plus_depset 7 'unsupported binary operation: depset + depset' 'def run():
    return depset(["a"]) + depset(["b"])'
add depset_or_depset 7 'unsupported binary operation: depset | depset' 'def run():
    return depset(["a"]) | depset(["b"])'
add in_depset 7 'unsupported binary operation: string in depset' 'def run():
    return "a" in depset(["a"])'
add cfg_data 7 'cfg must be' "X = attr.label(cfg = \"data\")
$noop"
add cfg_empty 7 'cfg must be' "X = attr.label(cfg = \"\")
$noop"
add cfg_of_label_list_dict 9 'cfg must be' "X = attr.label_list_dict(cfg = \"data\") if hasattr(attr, \"label_list_dict\") else None
$noop"
add cfg_host never '' "X = attr.label(cfg = \"host\")
$noop"
add unset_on_one_path 7 "local variable 'late' is referenced before assignment" 'def run(flag = False):
    if flag:
        late = 1
    return late'
add same_target_name 7 'conflicts with existing filegroup rule' "$noop" 'filegroup(name = "a")
filegroup(name = "a")'
add native_cc_library 9 'This rule has been removed from Bazel' "$noop" 'cc_library(name = "a")'
add native_sh_binary 9 "name 'sh_binary' is not defined" "$noop" 'sh_binary(name = "a", srcs = ["a.sh"])'
add native_py_library 9 "name 'py_library' is not defined" "$noop" 'py_library(name = "a")'

# Code that loads, although it could be better.
add unused_variable never '' 'def run():
    unused = 1'
add type_compared_with_list never '' 'def run():
    return type([]) == list'
add fail_msg never '' 'def run(stop = False):
    if stop:
        fail(msg = "stop")'
add division never '' 'def run():
    return 3 / 2'
add build_global_set_twice never '' "$noop" 'x = 1
x = 2'

log=$tmp/log
targets=$tmp/targets
status=0
"$bazel" --batch --ignore_all_rc_files --output_user_root="$tmp/output" --host_jvm_args=-Xmx768m query --keep_going \
  --noshow_progress --color=no //... >"$targets" 2>"$log" </dev/null || status=$?

# The part of the log about one package. Each error starts with "ERROR:".
errors_of() {
  awk -v dir="/$1/" -v label="//$1:" -v quoted="'$1'" '
    function flush() {
      if (index(block, dir) || index(block, label) || index(block, quoted)) printf "%s", block
      block = ""
    }
    /^(ERROR|WARNING|INFO|DEBUG|Loading):?/ { flush() }
    { block = block $0 "\n" }
    END { flush() }
  ' "$log" | grep -v '^\(WARNING\|INFO\|DEBUG\|Loading\)' || true
}

failed=0
# 3 means that some packages have errors and Bazel finished the others.
if [[ $status -ne 3 ]]; then
  echo "bazel query: want exit status 3, got $status" >&2
  failed=1
fi
for i in "${!names[@]}"; do
  name=${names[$i]}
  errors=$(errors_of "$name")
  if [[ ${since[$i]} != never && $major -ge ${since[$i]} ]]; then
    if [[ $errors != *"${messages[$i]}"* ]]; then
      echo "$name: want a failure with \"${messages[$i]}\", got:" >&2
      printf '%s\n' "${errors:-no error}" >&2
      failed=1
    fi
  elif [[ -n $errors ]]; then
    echo "$name: should load, got:" >&2
    printf '%s\n' "$errors" >&2
    failed=1
  elif ! grep -Fxq "//$name:loaded" "$targets"; then
    echo "$name: should load, but Bazel did not list its targets" >&2
    failed=1
  fi
done
if [[ $failed -ne 0 ]]; then
  echo 'Log of bazel query:' >&2
  cat "$log" >&2
  echo "Bazel $version boundary probe failed" >&2
  exit 1
fi
echo "Bazel $version boundary probe passed: ${#names[@]} cases"
