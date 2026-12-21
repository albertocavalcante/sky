# Check every listed top-level benchmark has a sample or an explicit skip.
FILENAME == ARGV[1] {
  n = split($0, fields, "\t")
  if (n != 2 || fields[2] !~ /^Benchmark[[:alnum:]_]+$/) { bad = 1; next }
  declared[fields[1], fields[2]] = 1
  next
}
/^pkg: / { pkg = $2; next }
/^Benchmark/ && NF >= 8 {
  split($1, pieces, "/")
  name = pieces[1]
  sub(/-[0-9]+$/, "", name)
  observed[pkg, name] = 1
  next
}
/^--- SKIP: Benchmark/ {
  name = $3
  split(name, pieces, "/")
  name = pieces[1]
  sub(/-[0-9]+$/, "", name)
  skipped[pkg, name] = 1
}
END {
  for (key in observed) if (!declared[key]) {
    split(key, parts, SUBSEP)
    print "unlisted candidate benchmark: " parts[1] " " parts[2] > "/dev/stderr"
    bad = 1
  }
  for (key in skipped) {
    split(key, parts, SUBSEP)
    if (declared[key]) {
      print "inconclusive, explicitly skipped: " parts[1] " " parts[2] > "/dev/stderr"
      inconclusive = 1
    } else {
      print "unlisted skipped benchmark: " parts[1] " " parts[2] > "/dev/stderr"
      bad = 1
    }
  }
  for (key in declared) if (!observed[key] && !skipped[key]) {
    split(key, parts, SUBSEP)
    print "missing declared candidate benchmark: " parts[1] " " parts[2] > "/dev/stderr"
    bad = 1
  }
  if (bad) exit 1
  if (inconclusive) exit 3
}
