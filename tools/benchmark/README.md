# Benchmark Tools

Tools for benchmarking starlark-go-x against upstream google/starlark-go.

## Quick Start

The local `run-comparison.sh` below is a legacy exploratory tool that uses
moving runtime references; it is not the immutable CI comparison.

```bash
# Run full comparison (default: 5 iterations)
./tools/benchmark/run-comparison.sh

# Run with more iterations for statistical confidence
./tools/benchmark/run-comparison.sh 10

# Results are saved to /tmp/benchmark-results/
```

## Scripts

### `run-comparison.sh`

Full A/B comparison workflow:

1. Clones/updates upstream google/starlark-go
2. Benchmarks upstream
3. Benchmarks starlark-go-x trunk
4. Compares with benchstat
5. Generates markdown report

**Environment variables:**

- `STARLARK_GO_X` - Path to starlark-go-x/trunk (auto-detected if not set)
- `RESULTS_DIR` - Output directory (default: `/tmp/benchmark-results`)

### `generate-benchmark-report.sh`

Generates a markdown report from raw benchmark files.

```bash
./tools/benchmark/generate-benchmark-report.sh \
    upstream.txt \
    starlark-go-x.txt \
    report.md
```

## Output Files

| File                  | Description                                         |
| --------------------- | --------------------------------------------------- |
| `upstream.txt`        | Raw `go test -bench` output from google/starlark-go |
| `starlark-go-x.txt`   | Raw `go test -bench` output from starlark-go-x      |
| `comparison.txt`      | benchstat comparison output                         |
| `benchmark-report.md` | Human-readable markdown report                      |

## GitHub Actions

The Benchmark workflow runs on changes under `internal/`,
module manifests, benchmark tools, relevant setup actions, or the workflow.
For same-repository pull requests it checks out the exact event base and head
commits and runs the Sky benchmark suite on one Linux x64 runner, using the
same Go version, CPU setting, sample count, and benchmark flags. Private
modules and build outputs stay in the job's isolated scratch directory; no
module or build cache is uploaded. Fork pull requests cannot use private
module credentials and the comparison job is skipped.

The validator requires matching package/benchmark names, metrics, architecture,
and complete numeric samples. A manifest selects packages whose test files and `testdata` match between the
commits. Changed, added and removed packages are reported separately. The
candidate's declared top-level benchmarks are listed with `go test -list` and
must produce complete samples, or an explicit skip makes the result inconclusive.
This cannot prove that every dynamic subbenchmark ran in a changed package;
matched packages are checked against the base's observed subbenchmark names.
If no packages match, the comparison is inconclusive. It fails if any candidate median ns/op is more
than 30% above the base median. The artifact includes raw samples, source
commits, Go environment, and module graphs. The manifest does not detect every possible external or generated workload input;
inspect those changes before interpreting a comparison. A busy hosted runner can give
noisy results, so this gate does not establish quiet-host overhead.

A manual `compare_upstream` run uses pinned upstream and fork commits and the
shared `BenchmarkProgram` workload. It checks the benchmark source and input
fixture byte-for-byte. The validator refuses to compare them if their benchmark names, metrics, or sample
counts differ. This legacy runtime comparison is distinct from the fork's
controlled three-runtime harness and does not establish hook or budget overhead.
Push and manual runs also collect a single Sky benchmark snapshot.

## Interpreting Results

### What to Look For

- **geomean delta** - Overall performance change (should be < 1%)
- **`~` symbol** - No statistically significant difference (good!)
- **p-value** - p > 0.05 means difference is likely noise

### Example Good Result

```
geomean    552.4n    560.3n    +1.44%  (p > 0.05, not significant)
```

This shows +1.44% overhead but it's **not statistically significant** - within noise margin.

### Red Flags

- Any benchmark without `~` showing > 5% regression
- Memory (B/op) or allocation increases
- Consistent regression across multiple runs
