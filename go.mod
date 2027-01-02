module github.com/albertocavalcante/sky

go 1.27.0

toolchain go1.27.5

require (
	github.com/BurntSushi/toml v1.3.2
	github.com/albertocavalcante/bazel-cst-go v0.0.0-20270102082459-2fc2c54a74d7
	github.com/albertocavalcante/bazel-workspace-go v0.1.1-0.20261231034642-2c90603508a7
	github.com/albertocavalcante/buck2-cst-go v0.0.0-20261225164804-16a4d0a6f12b
	github.com/albertocavalcante/buck2-debug-go v0.0.0-20270101111819-61cb0d88287b
	github.com/albertocavalcante/dap-go v0.5.1-0.20270101193214-39de1815c3c1
	github.com/albertocavalcante/sarif-go v0.1.1-0.20261222232224-d6f265ea827a
	github.com/albertocavalcante/starlark-cst-go v0.0.0-20270102132704-973797aa9578
	github.com/albertocavalcante/starlark-format-go v0.0.0-20261223022344-051534fb2d88
	github.com/albertocavalcante/starlark-hir-go v0.0.0-20270102132719-b29d305ec9d2
	github.com/albertocavalcante/starlark-refactor-go v0.0.0-20270102074942-431fdbba783f
	github.com/bazel-contrib/buildtools/v10 v10.3.0
	github.com/chzyer/readline v1.5.1
	github.com/fsnotify/fsnotify v1.9.0
	github.com/gofrs/flock v0.13.0
	github.com/google/go-cmp v0.7.0
	github.com/google/go-dap v0.12.0
	github.com/kisielk/errcheck v1.9.0
	github.com/pmezard/go-difflib v1.0.0
	github.com/rivo/uniseg v0.4.7
	github.com/rogpeppe/go-internal v1.14.1
	github.com/tetratelabs/wazero v1.11.0
	github.com/timakin/bodyclose v0.0.0-20241222091800-1db5c5ca4d67
	github.com/yuin/goldmark v1.8.2
	go.starlark.net v0.0.0-20260102030733-3fee463870c9
	golang.org/x/sys v0.48.0
	golang.org/x/term v0.41.0
	golang.org/x/tools v0.50.0
	google.golang.org/protobuf v1.36.11
)

require (
	github.com/albertocavalcante/cst-go v0.5.1-0.20261222114816-3d46c8f1224d // indirect
	github.com/golang/protobuf v1.5.4 // indirect
	github.com/gostaticanalysis/analysisutil v0.7.1 // indirect
	github.com/gostaticanalysis/comment v1.4.2 // indirect
	golang.org/x/mod v0.41.0 // indirect
	golang.org/x/sync v0.23.0 // indirect
	golang.org/x/tools/go/packages/packagestest v0.1.1-deprecated // indirect
)

// The fork adds statement markers and execution/function hooks for skytest
// coverage and skydap debugging, DebugFrame.Local cell unwrapping, and
// TypesParseOnly syntax support used by skyls. Remove once upstream covers them.
replace go.starlark.net => github.com/albertocavalcante/starlark-go-x v0.0.0-20270102125920-4f6cc84840f2

// The fork takes linear time on long expression and elif chains. Remove this
// once upstream does.
replace github.com/bazel-contrib/buildtools/v10 v10.3.0 => github.com/albertocavalcante/buildtools/v10 v10.0.0-20261228194940-7924193d2f81

// CST library stack — versioned via Go pseudo-versions (v0.0.0-{ts}-{hash}).
// Libraries are intentionally pre-1.0 and untagged; we pin commits via the
// pseudo-version mechanism so we can iterate without managing semver. Bump
// by running `go get github.com/albertocavalcante/<repo>@<commit-or-main>`.
//
// Local dev: a gitignored go.work overrides these requires with relative paths
// into sibling clones, so you can iterate across repos without publishing a
// new pseudo-version on every change.
//
// CI auth: libraries are private, so `go mod download` needs GitHub creds.
// .github/actions/setup-cst-private-auth mints a short-lived octo-sts token
// and configures GOPRIVATE + git insteadOf — no PATs in sky's secrets.
