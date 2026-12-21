# Validate paired Go benchmark output and optionally enforce an ns/op median ratio.
# Usage: awk -v samples=5 -v threshold=1.3 -f check-samples.awk BASE CANDIDATE
BEGIN {
  if (ARGC != 3 || samples < 1 || samples != int(samples) || threshold < 0) {
    print "expected two files, a positive sample count and a nonnegative threshold" > "/dev/stderr"
    exit 2
  }
}
FNR == 1 { pkg = ""; file++ }
/^(goos|goarch|cpu): / {
  field = $1; sub(/:$/, "", field)
  valueText = substr($0, index($0, ": ") + 2)
  if ((file SUBSEP field) in meta && meta[file, field] != valueText) bad = 1
  meta[file, field] = valueText
  next
}
/^pkg: / { pkg = $2; next }
/^Benchmark/ && NF == 1 { next } # go test -v benchmark heading
/^Benchmark/ {
  valid = pkg != "" && NF >= 8 && NF % 2 == 0 && $2 ~ /^[1-9][0-9]*$/ && $2 + 0 <= 1e9
  delete units
  for (i = 3; i <= NF; i += 2) {
    unit = $(i + 1)
    if ($i !~ /^[0-9]+([.][0-9]*)?([eE][+-]?[0-9]+)?$/ || $i + 0 > 1e300 ||
        unit !~ /^(ns\/op|MB\/s|B\/op|allocs\/op)$/ || units[unit]++) valid = 0
    if (unit == "ns/op") ns = $i + 0
  }
  if (!units["ns/op"] || !units["B/op"] || !units["allocs/op"] || ns <= 0) valid = 0
  if (!valid) {
    print "malformed benchmark row in " FILENAME ": " $0 > "/dev/stderr"
    bad = 1
    next
  }
  key = pkg SUBSEP $1
  unitSet = units["MB/s"] ? "with-throughput" : "without-throughput"
  if ((key in mode) && mode[key] != unitSet) { print "mismatched benchmark metrics: " pkg " " $1 > "/dev/stderr"; bad = 1 }
  mode[key] = unitSet
  names[key] = pkg " " $1
  n = ++count[file, key]
  value[file, key, n] = ns
}
END {
  if (file != 2) bad = 1
  for (field in required) delete required[field]
  required["goos"] = 1; required["goarch"] = 1
  for (field in required) if (!(1 SUBSEP field in meta) || meta[1, field] != meta[2, field]) {
    print "missing or mismatched " field > "/dev/stderr"; bad = 1
  }
  if (((1 SUBSEP "cpu") in meta || (2 SUBSEP "cpu") in meta) && meta[1, "cpu"] != meta[2, "cpu"]) { print "mismatched cpu" > "/dev/stderr"; bad = 1 }
  for (key in names) {
    total++
    if (count[1, key] != samples || count[2, key] != samples) {
      print "missing or mismatched samples: " names[key] > "/dev/stderr"
      bad = 1
      continue
    }
    for (f = 1; f <= 2; f++) {
      # Insertion sort, keeping each workload's independent samples.
      for (i = 2; i <= samples; i++) {
        x = value[f, key, i]
        j = i - 1
        while (j >= 1 && value[f, key, j] > x) {
          value[f, key, j + 1] = value[f, key, j]
          j--
        }
        value[f, key, j + 1] = x
      }
      middle = int((samples + 1) / 2)
      median[f] = value[f, key, middle]
      if (samples % 2 == 0) median[f] = (median[f] + value[f, key, middle + 1]) / 2
    }
    ratio = median[2] / median[1]
    printf "%s: %.2f -> %.2f ns/op (%.2fx)\n", names[key], median[1], median[2], ratio
    if (threshold > 0 && ratio > threshold) { print "regression exceeds threshold: " names[key] > "/dev/stderr"; bad = 1 }
  }
  if (!total) { print "no benchmark samples" > "/dev/stderr"; bad = 1 }
  exit bad ? 1 : 0
}
