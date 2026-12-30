# Sky - Starlark Toolchain
# Run `just --list` to see available recipes

# Default recipe - show help
default:
    @just --list

# ============================================================================
# Setup (run once after clone)
# ============================================================================

# One-time setup: install git hooks and verify tools
setup:
    @echo "Setting up development environment..."
    @command -v lefthook >/dev/null 2>&1 || { echo "Installing lefthook..."; go install github.com/evilmartians/lefthook@latest; }
    lefthook install
    @echo "Setup complete! Git hooks are now active."

# ============================================================================
# Development
# ============================================================================

# Build all CLI tools (via Bazel)
build:
    bazel build //cmd/...

# Run all tests (Bazel)
test:
    bazel test //...

# The race and Bazel checks of CI, on this machine; slow, and needs free disk
verify:
    ${SKY_HOOK_WRAPPER:+"$SKY_HOOK_WRAPPER" --} go test -race ./...
    ${SKY_HOOK_WRAPPER:+"$SKY_HOOK_WRAPPER" --} bazel build //...
    ${SKY_HOOK_WRAPPER:+"$SKY_HOOK_WRAPPER" --} bazel test //...

# Run all tests with Go (faster iteration)
test-go:
    go test ./...

# Run tests with gotestsum (better output)
test-sum:
    go tool -modfile=tools/testsum/go.mod gotestsum --format pkgname-and-test-fails -- ./...

# Run tests with gotestsum and race detector
test-sum-race:
    go tool -modfile=tools/testsum/go.mod gotestsum --format pkgname-and-test-fails -- -race ./...

# Run tests with gotestsum verbose output
test-sum-v:
    go tool -modfile=tools/testsum/go.mod gotestsum --format standard-verbose -- ./...

# Run linter (nogo via bazel build)
lint:
    bazel build //...

# Format all Go files
format:
    gofmt -w $(find . -name '*.go' -not -path './vendor/*' -not -path './bazel-*')

# Fail if a Go file is not formatted, without changing it
format-check:
    @files=$(gofmt -l $(find . -name '*.go' -not -path './vendor/*' -not -path './bazel-*')) || exit 1; \
        if [ -n "$files" ]; then printf 'Not formatted, run just format:\n%s\n' "$files" >&2; exit 1; fi

# Format all shell scripts
format-sh:
    shfmt -w -i 2 -ci $(find . -name '*.sh' -not -path './vendor/*' -not -path './bazel-*')

# Lint all shell scripts
lint-sh:
    shellcheck $(find . -name '*.sh' -not -path './vendor/*' -not -path './bazel-*')
    shfmt -d -i 2 -ci $(find . -name '*.sh' -not -path './vendor/*' -not -path './bazel-*')

# Build every CLI (linux/amd64, release flags) and print its size in bytes
size:
    tools/binary-size/binary-size.sh measure

# Fail if a binary grew past its budget in .binary-size.json
size-check:
    tools/binary-size/binary-size.sh check

# Rewrite .binary-size.json from a fresh measurement (explain it in the PR)
size-update:
    tools/binary-size/binary-size.sh update

# Test the GitHub Action install script (offline)
test-action-install:
    bash sky-action/install_test.sh

# Test action input forwarding without installing the tools
test-action-flags:
    bash sky-action/action_test.sh

# Test staged file handling and read-only tidy in the pre-commit hook
test-pre-commit:
    bash tools/lefthook/pre_commit_test.sh

# Update BUILD.bazel files via Gazelle
gazelle:
    bazel run //:gazelle

# Tidy go modules, and format their go.mod files if gomodfmt is installed
tidy:
    go mod tidy
    cd tools/nogo && go mod tidy
    cd tools/testsum && go mod tidy
    @if command -v gomodfmt >/dev/null; then gomodfmt -w go.mod tools/nogo/go.mod tools/testsum/go.mod; fi

# Check formatting, lint and run the tests, without reformatting anything
check: format-check lint-sh lint test

# ============================================================================
# Format engine compare (migration safety net for CST adoption)
# ============================================================================

# Run the buildtools-vs-cst formatter compare across sky's own Bazel files.
# Prints a summary to stderr (e.g. "76 agreed, 1 diverged"). Diffs go to
# stdout. Exits non-zero when any file diverges or errors; the summary lines
# are printed either way.
#
# Used by CI (.github/workflows/format-compare.yml) as the regression
# guard for the CST formatter migration. The differential test against
# buildifier on unformatted input is `just formatdiff`.
compare-corpus:
    @mkdir -p build/compare
    @go build -o build/compare/skyfmt-cmp ./cmd/skyfmt
    @find . \( -name "BUILD.bazel" -o -name "BUILD" -o -name "MODULE.bazel" -o -name "WORKSPACE*" -o -name "*.bzl" \) \
        -not -path "./node_modules/*" \
        -not -path "./.git/*" \
        -not -path "./bazel-*" \
        -not -path "./build/*" \
        -not -path "*/testdata/*" \
        -print0 > build/compare/corpus.nul
    @echo "Comparing $(tr -cd '\000' < build/compare/corpus.nul | wc -c | tr -d ' ') files..." >&2
    @status=0; \
        xargs -0 build/compare/skyfmt-cmp -engine=compare < build/compare/corpus.nul 1>build/compare/diffs.txt 2>&1 || status=$?; \
        sed -n '/^skyfmt compare:/p' build/compare/diffs.txt; \
        if [ "$status" -ne 0 ]; then head -n 200 build/compare/diffs.txt >&2; fi; \
        echo "Full diffs (if any) in build/compare/diffs.txt" >&2; \
        exit "$status"

# Differential test: compare skyfmt (-engine=buildtools and -engine=cst)
# against a pinned, checksum-verified buildifier on the corpus in
# internal/starlark/formatter/testdata/corpus, including unformatted input.
# Fails on any mismatch missing from corpus/allowlist.json and on stale
# allowlist entries. See docs/website/src/content/docs/tools/skyfmt.mdx.
formatdiff *args:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p build/formatdiff
    buildifier=$(tools/formatdiff/fetch-buildifier.sh build/formatdiff)
    go build -o build/formatdiff/skyfmt ./cmd/skyfmt
    go run ./tools/formatdiff -skyfmt build/formatdiff/skyfmt -buildifier "$buildifier" {{args}}

# Compare the Buck2 corpus with the pinned official starlark_fmt binary.
formatdiff-buck *args:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p build/formatdiff
    oracle=$(tools/formatdiff/fetch-starlark-fmt.sh build/formatdiff)
    go build -o build/formatdiff/skyfmt ./cmd/skyfmt
    go run ./tools/formatdiff -oracle starlark_fmt -skyfmt build/formatdiff/skyfmt -starlark-fmt "$oracle" {{args}}

# Re-pin output_sha256 for the allowlist entries of ONE corpus file, given as a
# path relative to the corpus root (for example bazel/build/select_messy.BUILD.txt).
# Run `just formatdiff` first and read that file's diff: re-pinning accepts the
# engine's current output for it, so also re-check the entry's reason and issue.
# A new entry is added to corpus/allowlist.json with "output_sha256": "pending".
formatdiff-update file:
    @just formatdiff -update-file={{file}}

# Re-pin EVERY allowlisted difference at once. This can hide a regression among
# intended changes; prefer `just formatdiff-update FILE` and review the diff of
# each file you re-pin.
formatdiff-update-all:
    @just formatdiff -update

# Record the output of skyfmt, skycheck and skylint for the sample projects in
# internal/samples again. Read the diff: it says what changes for users, and the PR
# has to explain each kind of change. CI only compares.
record-samples:
    go test ./internal/samples -count=1 -record

lspls := "github.com/albertocavalcante/lspls/cmd/lspls@f34fab4aaed9fc481ad5b465578f0a9ad7446da3"
lsp_ref := "release/protocol/3.17.6-next.14"

# Generate internal/protocol/protocol.go again, with the types it has now and those
# named, such as `just generate-protocol CodeLens`. Needs the network.
generate-protocol *types:
    go run {{lspls}} -v {{lsp_ref}} --proposed -o internal/protocol/protocol.go -t "$(printf '%s\n' {{types}} $(sed -n 's/^type \([A-Za-z_]*\).*/\1/p' internal/protocol/protocol.go | grep -v '^Or_') | paste -sd, -)"
    go generate ./internal/protocol

# Remove the downloaded buildifier and the build outputs of `just formatdiff`.
formatdiff-clean:
    rm -rf build/formatdiff

# Install git hooks via lefthook
hooks:
    lefthook install

# Run pre-commit hooks manually
pre-commit:
    lefthook run pre-commit

# Build a specific tool (e.g., just tool skylint)
tool name:
    bazel build //cmd/{{name}}

# Run a specific tool (e.g., just run skylint -- --help)
run name *args:
    bazel run //cmd/{{name}} -- {{args}}

# Clean bazel cache
clean:
    bazel clean

# Deep clean (expunge bazel cache)
clean-all:
    bazel clean --expunge

# ============================================================================
# Distribution - Go Build (fast, no Bazel required)
# ============================================================================

# Output directory for binaries
dist_dir := "dist"

# Build sky (minimal) for current platform using Go
dist-sky:
    @mkdir -p {{dist_dir}}
    go build -o {{dist_dir}}/sky ./cmd/sky

# Build sky_full (embedded) for current platform using Go
dist-sky-full:
    @mkdir -p {{dist_dir}}
    go build -tags=sky_full -o {{dist_dir}}/sky_full ./cmd/sky

# Build skyls (LSP server) for current platform using Go
dist-skyls:
    @mkdir -p {{dist_dir}}
    go build -o {{dist_dir}}/skyls ./cmd/skyls

# Build skydap (DAP server) for current platform using Go
dist-skydap:
    @mkdir -p {{dist_dir}}
    go build -o {{dist_dir}}/skydap ./cmd/skydap

# Build sky_full for all supported platforms using Go
dist-all: _dist-go-linux-amd64 _dist-go-linux-arm64 _dist-go-darwin-arm64 _dist-go-windows-amd64
    @echo "Built all platforms in {{dist_dir}}/"
    @ls -lh {{dist_dir}}/

# Build minimal sky for all platforms using Go
dist-all-minimal: _dist-go-minimal-linux-amd64 _dist-go-minimal-linux-arm64 _dist-go-minimal-darwin-arm64 _dist-go-minimal-windows-amd64
    @echo "Built all minimal platforms in {{dist_dir}}/"
    @ls -lh {{dist_dir}}/

# Helper recipes for Go cross-compilation (full)
_dist-go-linux-amd64:
    @mkdir -p {{dist_dir}}
    GOOS=linux GOARCH=amd64 go build -tags=sky_full -o {{dist_dir}}/sky-linux-amd64 ./cmd/sky

_dist-go-linux-arm64:
    @mkdir -p {{dist_dir}}
    GOOS=linux GOARCH=arm64 go build -tags=sky_full -o {{dist_dir}}/sky-linux-arm64 ./cmd/sky

_dist-go-darwin-arm64:
    @mkdir -p {{dist_dir}}
    GOOS=darwin GOARCH=arm64 go build -tags=sky_full -o {{dist_dir}}/sky-darwin-arm64 ./cmd/sky

_dist-go-windows-amd64:
    @mkdir -p {{dist_dir}}
    GOOS=windows GOARCH=amd64 go build -tags=sky_full -o {{dist_dir}}/sky-windows-amd64.exe ./cmd/sky

# Helper recipes for Go cross-compilation (minimal)
_dist-go-minimal-linux-amd64:
    @mkdir -p {{dist_dir}}
    GOOS=linux GOARCH=amd64 go build -o {{dist_dir}}/sky-minimal-linux-amd64 ./cmd/sky

_dist-go-minimal-linux-arm64:
    @mkdir -p {{dist_dir}}
    GOOS=linux GOARCH=arm64 go build -o {{dist_dir}}/sky-minimal-linux-arm64 ./cmd/sky

_dist-go-minimal-darwin-arm64:
    @mkdir -p {{dist_dir}}
    GOOS=darwin GOARCH=arm64 go build -o {{dist_dir}}/sky-minimal-darwin-arm64 ./cmd/sky

_dist-go-minimal-windows-amd64:
    @mkdir -p {{dist_dir}}
    GOOS=windows GOARCH=amd64 go build -o {{dist_dir}}/sky-minimal-windows-amd64.exe ./cmd/sky

# ============================================================================
# Distribution - Bazel Build (hermetic, cached)
# ============================================================================

# Build sky (minimal) using Bazel
bazel-sky:
    bazel build //cmd/sky:sky
    @mkdir -p {{dist_dir}}
    cp bazel-bin/cmd/sky/sky_/sky {{dist_dir}}/sky-bazel

# Build sky_full using Bazel
bazel-sky-full:
    bazel build //cmd/sky:sky_full
    @mkdir -p {{dist_dir}}
    cp bazel-bin/cmd/sky/sky_full_/sky_full {{dist_dir}}/sky_full-bazel

# Clean dist directory
clean-dist:
    rm -rf {{dist_dir}}

# ============================================================================
# Example Plugins
# ============================================================================

# Build hello-native example plugin
example-hello-native:
    cd examples/plugins/hello-native && go build -o plugin

# Build hello-wasm example plugin
example-hello-wasm:
    cd examples/plugins/hello-wasm && GOOS=wasip1 GOARCH=wasm go build -o plugin.wasm

# Build star-counter example plugin (requires go mod tidy first)
example-star-counter:
    cd examples/plugins/star-counter && go mod tidy && go build -o plugin

# Build custom-lint example plugin (requires go mod tidy first)
example-custom-lint:
    cd examples/plugins/custom-lint && go mod tidy && go build -o plugin

# Build all example plugins
examples: example-hello-native example-star-counter example-custom-lint
    @echo "Built all native example plugins"

# Test hello-native example
test-example-hello-native:
    cd examples/plugins/hello-native && go test ./...

# Test star-counter example
test-example-star-counter:
    cd examples/plugins/star-counter && go mod tidy && go test ./...

# Test custom-lint example
test-example-custom-lint:
    cd examples/plugins/custom-lint && go mod tidy && go test ./...

# Test all example plugins
test-examples: test-example-hello-native test-example-star-counter test-example-custom-lint
    @echo "All example plugin tests passed"

# ============================================================================
# Install (platform-specific)
# ============================================================================

# Default install directory per platform
install_dir_unix := env_var_or_default("SKY_INSTALL_DIR", env_var("HOME") / ".local" / "bin")
install_dir_windows := env_var_or_default("SKY_INSTALL_DIR", env_var_or_default("LOCALAPPDATA", "C:\\Users\\Default\\AppData\\Local") / "bin")

# Binary name: "sk" to avoid conflicts with common shell aliases (e.g., `alias sky='cd ~/dev/ws/sky'`)
bin_name := "sk"

# Install sky (full) to ~/.local/bin on macOS
[macos]
install:
    @echo "Building sky (full) for macOS..."
    @mkdir -p {{install_dir_unix}}
    go build -tags=sky_full -o {{install_dir_unix}}/{{bin_name}} ./cmd/sky
    @echo "Installed to {{install_dir_unix}}/{{bin_name}}"
    @echo "Make sure {{install_dir_unix}} is in your PATH"

# Install sky (full) to ~/.local/bin on Linux
[linux]
install:
    @echo "Building sky (full) for Linux..."
    @mkdir -p {{install_dir_unix}}
    go build -tags=sky_full -o {{install_dir_unix}}/{{bin_name}} ./cmd/sky
    @echo "Installed to {{install_dir_unix}}/{{bin_name}}"
    @echo "Make sure {{install_dir_unix}} is in your PATH"

# Install sky (full) to %LOCALAPPDATA%\bin on Windows
[windows]
install:
    @echo "Building sky (full) for Windows..."
    @if not exist "{{install_dir_windows}}" mkdir "{{install_dir_windows}}"
    go build -tags=sky_full -o {{install_dir_windows}}\{{bin_name}}.exe ./cmd/sky
    @echo "Installed to {{install_dir_windows}}\{{bin_name}}.exe"
    @echo "Make sure {{install_dir_windows}} is in your PATH"

# ============================================================================
# Release Management (uses tools/release)
# ============================================================================

# Show current snapshot version
version:
    @go run ./tools/release
