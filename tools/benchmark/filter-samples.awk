# Filter benchmark records to selected full Go package paths.
FILENAME == ARGV[1] { selected[$0] = 1; next }
/^(goos|goarch|cpu): / { print; next }
/^pkg: / { pkg = $2; if (pkg in selected) print; next }
/^Benchmark/ { if (pkg in selected) print }
