# Every manifest package must emit benchmark rows, and vice versa.
FILENAME == ARGV[1] {
  split($0, fields, "\t")
  wanted["github.com/albertocavalcante/sky/" fields[1]] = 1
  next
}
/^pkg: / { pkg = $2; next }
/^Benchmark/ && NF >= 8 { observed[pkg] = 1 }
/^--- SKIP: Benchmark/ { observed[pkg] = 1 }
END {
  for (pkg in wanted) if (!observed[pkg]) {
    print "missing candidate benchmark package: " pkg > "/dev/stderr"
    bad = 1
  }
  for (pkg in observed) if (!wanted[pkg]) {
    print "candidate benchmark package absent from manifest: " pkg > "/dev/stderr"
    bad = 1
  }
  exit bad ? 1 : 0
}
