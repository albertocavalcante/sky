# Select benchmark packages whose full manifests match; report all others.
BEGIN { FS = "\t"; if (ARGC != 3 || report == "") exit 2; printf "%s", "" > report }
{
  if (NF != 3 || $1 !~ /^internal\/(starlark|types)(\/[^[:space:]]+)*$/ || $2 !~ /^[0-9a-f]+$/ || length($2) != 64 || index($3, $1 "/") != 1) {
    print "malformed workload manifest: " $0 > "/dev/stderr"
    bad = 1
    next
  }
  f = FILENAME == ARGV[1] ? 1 : 2
  present[f, $1] = 1
  all[$1] = 1
  contents[f, $1] = contents[f, $1] $0 "\n"
}
END {
  if (bad) exit 1
  for (pkg in all) {
    if (!present[1, pkg]) status = "candidate-only"
    else if (!present[2, pkg]) status = "base-only"
    else if (contents[1, pkg] != contents[2, pkg]) status = "changed"
    else {
      status = "matched"
      print "github.com/albertocavalcante/sky/" pkg
    }
    print status " " pkg > report
  }
}
