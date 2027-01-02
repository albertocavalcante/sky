package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/atomicdir"
	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/plugins"
)

func TestPluginSubcommandHelp(t *testing.T) {
	for _, args := range [][]string{
		{"list", "--help"}, {"install", "--help"}, {"remove", "--help"},
		{"inspect", "--help"}, {"search", "--help"}, {"init", "--help"},
		{"marketplace", "--help"}, {"marketplace", "list", "--help"},
		{"marketplace", "add", "--help"}, {"marketplace", "remove", "--help"},
	} {
		var out, stderr bytes.Buffer
		if code := run(append([]string{"plugin"}, args...), &out, &stderr); code != 0 {
			t.Errorf("%v: exit %d: %s", args, code, stderr.String())
		}
	}
}

func TestCoreBinaryInDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "skyfmt"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := findCoreBinaryInDir(dir, "skyfmt", "linux"); got != "" {
		t.Errorf("directory accepted: %q", got)
	}
	path := filepath.Join(dir, "skylint.exe")
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if got := findCoreBinaryInDir(dir, "skylint", "windows"); got != path {
		t.Errorf("got %q, want %q", got, path)
	}
}

func TestUsageIncludesAllCoreCommands(t *testing.T) {
	var out bytes.Buffer
	printUsage(&out)
	for name := range coreCommands {
		if coreCommandDescriptions[name] == "" || !strings.Contains(out.String(), "  "+name+" ") {
			t.Errorf("missing description or usage for %s", name)
		}
	}
}

func TestFullEmbedsCI(t *testing.T) {
	if getEmbeddedTool("fmt") == nil {
		t.Skip("minimal build")
	}
	for _, name := range []string{"ci", "sky-ci"} {
		if getEmbeddedTool(name) == nil {
			t.Errorf("missing embedded %s", name)
		}
		var out, stderr bytes.Buffer
		if code := run([]string{name, "--help"}, &out, &stderr); code != 0 || !strings.Contains(out.String(), "Usage: sky ci") || stderr.Len() != 0 {
			t.Errorf("%s --help: exit %d, stdout %q, stderr %q", name, code, out.String(), stderr.String())
		}
	}
}

func TestRunVersionFlags(t *testing.T) {
	for _, arg := range []string{"--version", "-v", "version"} {
		var out bytes.Buffer
		if code := run([]string{arg}, &out, io.Discard); code != 0 {
			t.Fatalf("%s: exit %d", arg, code)
		}
		if !strings.HasPrefix(out.String(), "sky ") {
			t.Fatalf("%s: output %q", arg, out.String())
		}
	}
}

func TestParseInterspersed(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("path", "", "")
	wasm := fs.Bool("wasm", false, "")
	if err := parseInterspersed(fs, []string{"foo", "--path", "X", "--wasm"}); err != nil {
		t.Fatal(err)
	}
	if *path != "X" || !*wasm {
		t.Fatalf("flags not parsed: path=%q wasm=%v", *path, *wasm)
	}
	if got := fs.Args(); !reflect.DeepEqual(got, []string{"foo"}) {
		t.Fatalf("args = %v", got)
	}
}

func TestParseInterspersed_Error(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := parseInterspersed(fs, []string{"foo", "--nope"}); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseInterspersed_DoubleDash(t *testing.T) {
	cases := []struct {
		args []string
		want []string
		wasm bool
	}{
		{[]string{"--", "--help"}, []string{"--help"}, false},
		{[]string{"foo", "--", "-x", "--wasm"}, []string{"foo", "-x", "--wasm"}, false},
		{[]string{"--wasm", "foo", "--", "--wasm"}, []string{"foo", "--wasm"}, true},
		{[]string{"foo", "--wasm", "bar"}, []string{"foo", "bar"}, true},
	}
	for _, c := range cases {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		wasm := fs.Bool("wasm", false, "")
		if err := parseInterspersed(fs, c.args); err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if got := fs.Args(); !reflect.DeepEqual(got, c.want) || *wasm != c.wasm {
			t.Fatalf("%v: args=%v wasm=%v, want %v %v", c.args, got, *wasm, c.want, c.wasm)
		}
	}
}

func TestPluginSearch_DoubleDashLiteralQuery(t *testing.T) {
	t.Setenv("SKY_CONFIG_DIR", t.TempDir())
	var out, errb bytes.Buffer
	code := run([]string{"plugin", "search", "--", "--help"}, &out, &errb)
	// With no marketplaces configured the search itself fails (exit 1); a
	// usage error (exit 2) would mean --help was parsed as a flag.
	if code != 1 || !strings.Contains(errb.String(), "no marketplaces") {
		t.Fatalf("exit %d, stderr=%q", code, errb.String())
	}
	if strings.Contains(errb.String(), "Usage") {
		t.Fatalf("--help after -- was treated as a flag: %q", errb.String())
	}
}

func TestParseInterspersed_DoubleDashAsFlagValue(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("path", "", "")
	wasm := fs.Bool("wasm", false, "")
	if err := parseInterspersed(fs, []string{"--path", "--", "foo", "--wasm"}); err != nil {
		t.Fatal(err)
	}
	if *path != "--" || !*wasm || !reflect.DeepEqual(fs.Args(), []string{"foo"}) {
		t.Fatalf("path=%q wasm=%v args=%v", *path, *wasm, fs.Args())
	}
}

func TestEmbeddedLintDispatchMatchesStandalone(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	if err := os.WriteFile("sky.toml", []byte("[lint]\nenable = ['print']\nwarnings_as_errors = true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "a.bzl")
	if err := os.WriteFile(file, []byte("print('hi')\n"), 0644); err != nil {
		t.Fatal(err)
	}
	old := embeddedTools
	embeddedTools = map[string]EmbeddedTool{"lint": skylint.RunWithIO}
	t.Cleanup(func() { embeddedTools = old })
	var wrapperOut, wrapperErr, directOut, directErr bytes.Buffer
	got := run([]string{"lint", file}, &wrapperOut, &wrapperErr)
	want := skylint.RunWithIO(context.Background(), []string{file}, nil, &directOut, &directErr)
	if got != want || wrapperOut.String() != directOut.String() || wrapperErr.String() != directErr.String() {
		t.Fatalf("wrapper=%d %q %q; direct=%d %q %q", got, wrapperOut.String(), wrapperErr.String(), want, directOut.String(), directErr.String())
	}
}

func TestParseWASIPluginRunArgs(t *testing.T) {
	var stderr bytes.Buffer
	caps, args, err := parseWASIPluginRunArgs([]string{"--wasi-workspace", "/trusted", "--wasi-clock", "myplugin", "--wasi-random", "x"}, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if caps.Workspace != "/trusted" || !caps.Clock || caps.Random {
		t.Fatalf("caps=%+v", caps)
	}
	if !reflect.DeepEqual(args, []string{"myplugin", "--wasi-random", "x"}) {
		t.Fatalf("args=%v", args)
	}
}

func TestUnknownCommandDiagnostics(t *testing.T) {
	t.Setenv("SKY_CONFIG_DIR", t.TempDir())
	for _, arg := range []string{"--bogus", "Lint", "bogus"} {
		var stderr bytes.Buffer
		if code := run([]string{arg}, io.Discard, &stderr); code != 2 || !strings.Contains(stderr.String(), "unknown command") || strings.Contains(stderr.String(), "invalid plugin name") {
			t.Fatalf("%q: code=%d diagnostic=%q", arg, code, stderr.String())
		}
	}
}

func TestMissingCoreBinaryDiagnostic(t *testing.T) {
	if getEmbeddedTool("lint") != nil {
		t.Skip("full build")
	}
	t.Setenv("SKY_CONFIG_DIR", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	if _, err := findCoreBinary("skylint"); err == nil {
		t.Skip("standalone skylint is installed alongside test binary")
	}
	var stderr bytes.Buffer
	if code := run([]string{"lint", "x.bzl"}, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "skylint") || !strings.Contains(stderr.String(), "not found") || !strings.Contains(stderr.String(), "PATH") || strings.Contains(stderr.String(), "unknown command") {
		t.Fatalf("code=%d diagnostic=%q", code, stderr.String())
	}
}

func TestLocalMarketplaceAnchoredAndOutputSafe(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG_DIR", filepath.Join(dir, "config"))
	index := `{"name":"local","plugins":[{"name":"demo","version":"1","description":"hello\u001b[2J\u001b]0;pwned\u0007ok\nINSTALLED fake","url":"https://example.com/demo","sha256":"abc"}]}`
	if err := os.WriteFile("index.json", []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := run([]string{"plugin", "marketplace", "add", "local", "./index.json"}, &out, &stderr); code != 0 {
		t.Fatalf("add code=%d stderr=%q", code, stderr.String())
	}
	t.Chdir(t.TempDir())
	out.Reset()
	if code := run([]string{"plugin", "search", "demo"}, &out, &stderr); code != 0 {
		t.Fatalf("search code=%d stderr=%q", code, stderr.String())
	}
	result := out.String()
	if strings.Count(result, "\n") != 2 || strings.ContainsAny(result, "\x1b\x07") || !strings.Contains(result, "demo") || !strings.Contains(result, "hello") {
		t.Fatalf("unsafe or missing search result: %q", result)
	}
}

func TestLocalInstallRejectsIgnoredChecksum(t *testing.T) {
	t.Setenv("SKY_CONFIG_DIR", t.TempDir())
	var stderr bytes.Buffer
	if code := run([]string{"plugin", "install", "demo", "--path", "missing", "--sha256", "deadbeef"}, io.Discard, &stderr); code != 2 || !strings.Contains(stderr.String(), "--sha256 requires --url") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestPluginInstallChecksGivenValues(t *testing.T) {
	plugin := filepath.Join(t.TempDir(), "plugin")
	if err := os.WriteFile(plugin, []byte("plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("plugin")))
	for _, tc := range []struct {
		name string
		args []string
		code int
		want string // in stderr
	}{
		{"empty checksum", []string{"--url", plugin, "--sha256", ""}, 2, "--sha256 has an empty value"},
		{"empty checksum with =", []string{"--url", plugin, "--sha256="}, 2, "--sha256 has an empty value"},
		{"empty path", []string{"--path", ""}, 2, "--path has an empty value"},
		{"empty url", []string{"--url", ""}, 2, "--url has an empty value"},
		{"empty marketplace", []string{"--marketplace", ""}, 2, "--marketplace has an empty value"},
		{"short checksum", []string{"--url", plugin, "--sha256", digest[:62]}, 2, "64 hexadecimal digits"},
		{"not hexadecimal", []string{"--url", plugin, "--sha256", "zz" + digest[2:]}, 2, "64 hexadecimal digits"},
		{"wrong checksum", []string{"--url", plugin, "--sha256", strings.Repeat("0", 64)}, 1, "mismatch"},
		{"right checksum", []string{"--url", plugin, "--sha256", digest}, 0, ""},
		{"upper case", []string{"--url", plugin, "--sha256", strings.ToUpper(digest)}, 0, ""},
		{"no checksum", []string{"--url", plugin}, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG_DIR", t.TempDir())
			var stdout, stderr bytes.Buffer
			code := run(append([]string{"plugin", "install", "demo"}, tc.args...), &stdout, &stderr)
			if code != tc.code || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("code = %d, want %d; stderr = %q, want %q", code, tc.code, &stderr, tc.want)
			}
			if installed := strings.Contains(stdout.String(), "installed demo"); installed != (tc.code == 0) {
				t.Errorf("stdout = %q", &stdout)
			}
		})
	}
}

func TestPluginInspectMetadataTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixture")
	}
	dir := t.TempDir()
	t.Setenv("SKY_CONFIG_DIR", filepath.Join(dir, "config"))
	path := filepath.Join(dir, "plugin")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run([]string{"plugin", "install", "demo", "--path", path}, io.Discard, &stderr); code != 0 {
		t.Fatalf("install: code=%d stderr=%q", code, stderr.String())
	}
	start := time.Now()
	if code := run([]string{"plugin", "inspect", "demo", "--timeout", "50ms"}, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "metadata timed out") || time.Since(start) > 5*time.Second {
		t.Fatalf("inspect: code=%d duration=%v stderr=%q", code, time.Since(start), stderr.String())
	}
}

func TestPluginInspectDoesNotWaitForInheritedPipes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixture")
	}
	dir := t.TempDir()
	t.Setenv("SKY_CONFIG_DIR", filepath.Join(dir, "config"))
	path := filepath.Join(dir, "plugin")
	script := "#!/bin/sh\nsleep 9 &\nprintf '%s\\n' '{\"api_version\":1,\"name\":\"demo\"}'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := run([]string{"plugin", "install", "demo", "--path", path}, io.Discard, &stderr); code != 0 {
		t.Fatalf("install: code=%d stderr=%q", code, stderr.String())
	}
	start := time.Now()
	if code := run([]string{"plugin", "inspect", "demo"}, &out, &stderr); code != 0 || !strings.Contains(out.String(), "demo") || time.Since(start) > 5*time.Second {
		t.Fatalf("inspect: code=%d duration=%v stdout=%q stderr=%q", code, time.Since(start), out.String(), stderr.String())
	}
}

func TestMarketplaceSearchWarnsAboutUnavailableSource(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SKY_CONFIG_DIR", filepath.Join(dir, "config"))
	index := filepath.Join(dir, "index.json")
	if err := os.WriteFile(index, []byte(`{"plugins":[{"name":"demo","url":"unused"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	for _, args := range [][]string{
		{"plugin", "marketplace", "add", "bad", filepath.Join(dir, "missing.json")},
		{"plugin", "marketplace", "add", "good", index},
	} {
		if code := run(args, io.Discard, &stderr); code != 0 {
			t.Fatalf("add: code=%d stderr=%q", code, stderr.String())
		}
	}
	if code := run([]string{"plugin", "search", "demo"}, &out, &stderr); code != 0 || !strings.Contains(out.String(), "demo") || !strings.Contains(stderr.String(), "warning") || !strings.Contains(stderr.String(), "bad") {
		t.Fatalf("search: code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
}

func TestPluginInstallPathRecordsMetadata(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixture")
	}
	dir := t.TempDir()
	t.Setenv("SKY_CONFIG_DIR", filepath.Join(dir, "config"))

	defer func(timeout time.Duration) { installMetadataTimeout = timeout }(installMetadataTimeout)
	installMetadataTimeout = time.Minute // starting a script is slow on a busy machine

	good := filepath.Join(dir, "hello")
	script := "#!/bin/sh\nif [ \"$SKY_PLUGIN_MODE\" = \"metadata\" ]; then\n  printf '%s\\n' '{\"api_version\":1,\"name\":\"hello\",\"version\":\"1.2.3\",\"summary\":\"Greets users\"}'\nfi\n"
	if err := os.WriteFile(good, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var out, stderr bytes.Buffer
	if code := run([]string{"plugin", "install", "--path", good, "hello"}, &out, &stderr); code != 0 {
		t.Fatalf("install: code=%d stderr=%q", code, stderr.String())
	}
	if got := strings.TrimSpace(out.String()); got != "installed hello (1.2.3)" {
		t.Fatalf("stdout = %q, want %q", got, "installed hello (1.2.3)")
	}
	store, err := plugins.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.FindPlugin("hello")
	if err != nil || p == nil {
		t.Fatalf("FindPlugin: p=%v err=%v", p, err)
	}
	if p.Version != "1.2.3" || p.Description != "Greets users" {
		t.Fatalf("stored plugin = %+v, want version=1.2.3 description=%q", p, "Greets users")
	}

	// A plugin that takes too long is installed, but not silently.
	installMetadataTimeout = time.Nanosecond
	out.Reset()
	stderr.Reset()
	if code := run([]string{"plugin", "install", "--path", good, "slow"}, &out, &stderr); code != 0 {
		t.Fatalf("install of a slow plugin: code=%d stderr=%q", code, stderr.String())
	}
	if got := strings.TrimSpace(out.String()); got != "installed slow" || !strings.Contains(stderr.String(), "sky plugin inspect slow") {
		t.Fatalf("slow plugin: stdout = %q, stderr = %q", got, stderr.String())
	}
	installMetadataTimeout = time.Minute

	// Explicit --version overrides metadata version while keeping metadata summary.
	out.Reset()
	stderr.Reset()
	if code := run([]string{"plugin", "install", "--path", good, "--version", "9.9.9", "hello"}, &out, &stderr); code != 0 {
		t.Fatalf("install with --version: code=%d stderr=%q", code, stderr.String())
	}
	if got := strings.TrimSpace(out.String()); got != "installed hello (9.9.9)" {
		t.Fatalf("stdout = %q, want %q", got, "installed hello (9.9.9)")
	}
	p, err = store.FindPlugin("hello")
	if err != nil || p == nil || p.Version != "9.9.9" || p.Description != "Greets users" {
		t.Fatalf("stored plugin = %+v, want version=9.9.9 description=%q", p, "Greets users")
	}

	// Failing metadata call still installs cleanly without printing empty parentheses.
	bad := filepath.Join(dir, "broken")
	if err := os.WriteFile(bad, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if code := run([]string{"plugin", "install", "--path", bad, "broken"}, &out, &stderr); code != 0 {
		t.Fatalf("install failing metadata: code=%d stderr=%q", code, stderr.String())
	}
	if got := strings.TrimSpace(out.String()); got != "installed broken" {
		t.Fatalf("stdout = %q, want %q (no empty parentheses)", got, "installed broken")
	}
	p, err = store.FindPlugin("broken")
	if err != nil || p == nil || p.Version != "" || p.Description != "" {
		t.Fatalf("stored broken plugin = %+v, want empty version and description", p)
	}
}

func TestPluginInitWasmLimitsMatchRunner(t *testing.T) {
	origWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	var out, stderr bytes.Buffer
	if code := run([]string{"plugin", "init", "--wasm", "demo"}, &out, &stderr); code != 0 {
		t.Fatalf("init: code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}

	wantLimit := fmt.Sprintf("%d MiB", plugins.MaxWasmMemoryMiB)
	for _, rel := range []string{"main.go", "README.md"} {
		data, err := os.ReadFile(filepath.Join(dir, "demo", rel))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if !strings.Contains(text, wantLimit) {
			t.Errorf("%s does not mention runner memory cap %q", rel, wantLimit)
		}
		if strings.Contains(text, "16MB") || strings.Contains(text, "16 MB") {
			t.Errorf("%s still mentions stale 16MB memory limit", rel)
		}
		if !strings.Contains(text, "--wasi-workspace") || !strings.Contains(text, "--wasi-config") {
			t.Errorf("%s does not document opt-in read-only mounts (--wasi-workspace / --wasi-config)", rel)
		}
	}
}

func TestHelpRoutesCoreWithoutPluginFallback(t *testing.T) {
	old := embeddedTools
	t.Cleanup(func() { embeddedTools = old })
	embeddedTools = map[string]EmbeddedTool{"check": func(_ context.Context, args []string, _ io.Reader, out, _ io.Writer) int {
		if len(args) != 1 || args[0] != "--help" {
			t.Errorf("args = %v", args)
		}
		_, _ = io.WriteString(out, "Usage: skycheck [flags]\n  skycheck file.star\n")
		return 0
	}}
	var first, second, stderr bytes.Buffer
	if code := run([]string{"help", "check"}, &first, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("help check: %d, %q", code, stderr.String())
	}
	if code := run([]string{"check", "--help"}, &second, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("check --help: %d, %q", code, stderr.String())
	}
	if first.String() != second.String() || !strings.Contains(first.String(), "sky check file.star") {
		t.Errorf("routes: %q, %q", first.String(), second.String())
	}
	first.Reset()
	stderr.Reset()
	if code := run([]string{"help", "unknown"}, &first, &stderr); code == 0 || first.Len() != 0 {
		t.Errorf("unknown help: %d stdout=%q stderr=%q", code, first.String(), stderr.String())
	}
}

func TestManagementHelpRoutes(t *testing.T) {
	for _, command := range []string{"plugin", "version", "new"} {
		var guide, direct, stderr bytes.Buffer
		a := run([]string{"help", command}, &guide, &stderr)
		b := run([]string{command, "--help"}, &direct, &stderr)
		if a != 0 || b != 0 || guide.Len() == 0 || guide.String() != direct.String() || stderr.Len() != 0 {
			t.Errorf("%s: exits %d and %d, guides %q and %q, stderr %q", command, a, b, guide.String(), direct.String(), stderr.String())
		}
	}
}

func TestPluginInstallInterruptedDownload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send itself an interrupt")
	}
	config := t.TempDir()
	t.Setenv("SKY_CONFIG_DIR", config)
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "partial")
		_ = http.NewResponseController(w).Flush()
		if err := self.Signal(os.Interrupt); err != nil {
			t.Error(err)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	var stderr bytes.Buffer
	code := run([]string{"plugin", "install", "demo", "--url", server.URL + "/demo"}, io.Discard, &stderr)
	if want := "sky: cancelled, demo was not installed\n"; code != exitInterrupted || stderr.String() != want {
		t.Errorf("exit = %d, stderr = %q; want %d, %q", code, stderr.String(), exitInterrupted, want)
	}
	entries, err := os.ReadDir(filepath.Join(config, "plugins"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}
}

func TestNewProject(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("SKY_CONFIG_DIR", t.TempDir())
	var out, stderr bytes.Buffer
	if code := run([]string{"--help"}, &out, &stderr); code != 0 || !strings.Contains(out.String(), "sky new hello") || !strings.Contains(out.String(), "sky repl -e") {
		t.Fatalf("help: %d %s", code, out.String())
	}
	out.Reset()
	if code := run([]string{"new", "hello"}, &out, &stderr); code != 0 || stderr.Len() != 0 || !strings.Contains(out.String(), "cd ./hello\n  sky test") {
		t.Fatalf("new: %d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
	files, err := os.ReadDir("hello")
	if err != nil || len(files) != 2 || files[0].Name() != "hello.star" || files[1].Name() != "hello_test.star" {
		t.Fatalf("project: %v, %v", files, err)
	}
	if err := os.WriteFile("hello/hello.star", []byte("edited"), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := run([]string{"new", "hello"}, &out, &stderr); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "already exists") {
		t.Fatalf("repeat: %d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
	if got, err := os.ReadFile("hello/hello.star"); err != nil || string(got) != "edited" {
		t.Fatalf("existing file: %q, %v", got, err)
	}
}

func TestNewProjectRefusals(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{}, {"a", "b"}, {""}, {"."}, {".."}, {"../outside"}, {"--force"}, {"a;b"}, {"a\nb"}} {
		var out, stderr bytes.Buffer
		if code := run(append([]string{"new"}, args...), &out, &stderr); code != 2 || out.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("new %q: %d stdout=%q stderr=%q", args, code, out.String(), stderr.String())
		}
	}
	if files, err := os.ReadDir("."); err != nil || len(files) != 0 {
		t.Fatalf("unexpected writes: %v, %v", files, err)
	}
	if err := os.WriteFile("file", []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"new", "file"}, io.Discard, io.Discard); code != 1 {
		t.Fatalf("existing file: exit %d", code)
	}
	if runtime.GOOS != "windows" {
		target := t.TempDir()
		if err := os.Symlink(target, "link"); err != nil {
			t.Fatal(err)
		}
		if code := run([]string{"new", "link"}, io.Discard, io.Discard); code != 1 {
			t.Fatalf("symlink: exit %d", code)
		}
		if files, err := os.ReadDir(target); err != nil || len(files) != 0 {
			t.Fatalf("symlink target: %v, %v", files, err)
		}
	}
}

func TestConcurrentNewProject(t *testing.T) {
	t.Chdir(t.TempDir())
	codes := make(chan int, 2)
	for range 2 {
		go func() { codes <- run([]string{"new", "hello"}, io.Discard, io.Discard) }()
	}
	if a, b := <-codes, <-codes; !((a == 0 && b == 1) || (a == 1 && b == 0)) {
		t.Fatalf("want one creator and one refusal, got %d, %d", a, b)
	}
}

func TestNewProjectPlugin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixture")
	}
	t.Chdir(t.TempDir())
	t.Setenv("SKY_CONFIG_DIR", t.TempDir())
	path := filepath.Join(t.TempDir(), "new")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho plugin-ran\n"), 0755); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := run([]string{"plugin", "install", "--path", path, "new"}, io.Discard, &stderr); code != 0 {
		t.Fatalf("install: %d %s", code, stderr.String())
	}
	if code := run([]string{"new", "hello"}, &out, &stderr); code != 0 || !strings.Contains(out.String(), "sky test") {
		t.Fatalf("starter: %d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
	out.Reset()
	if code := run([]string{"plugin", "run", "new"}, &out, &stderr); code != 0 || strings.TrimSpace(out.String()) != "plugin-ran" {
		t.Fatalf("plugin: %d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
}

func TestWriteProjectPreservesCompetingFile(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "hello_test.star")
	if err := os.WriteFile(existing, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeProject(dir); err == nil {
		t.Fatal("overwrote a competing file")
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "keep" {
		t.Fatalf("competing file: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hello.star")); err != nil {
		t.Fatalf("expected a partial project: %v", err)
	}
}

func TestNewPluginInstructions(t *testing.T) {
	for _, args := range [][]string{{"plugin", "init", "new"}, {"plugin", "init", "--wasm", "new"}} {
		t.Chdir(t.TempDir())
		var out, stderr bytes.Buffer
		if code := run(args, &out, &stderr); code != 0 || !strings.Contains(out.String(), "sky plugin run new") {
			t.Fatalf("%v: %d stdout=%q stderr=%q", args, code, out.String(), stderr.String())
		}
		for path, want := range map[string]string{"README.md": "sky plugin run new", "main.go": "sky plugin run %s"} {
			got, err := os.ReadFile(filepath.Join("new", path))
			if err != nil || !strings.Contains(string(got), want) {
				t.Errorf("%v: %s missing %q (read error %v)", args, path, want, err)
			}
		}
	}
}

func TestNewProjectDestinationAppears(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("staged", 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeProject("staged"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("taken", 0755); err != nil {
		t.Fatal(err)
	}
	if err := atomicdir.Publish("staged", "taken"); err == nil {
		t.Fatal("replaced a competing empty directory")
	}
	if entries, err := os.ReadDir("taken"); err != nil || len(entries) != 0 {
		t.Fatalf("competing directory changed: %v, %v", entries, err)
	}
}

func TestEditHelpRoutes(t *testing.T) {
	want := "sky edit remove deps"
	if getEmbeddedTool("edit") == nil {
		if os.Getenv("SKY_TEST_FULL") == "1" {
			t.Fatal("the full bundle must register sky edit")
		}
		want = "Install sky_full"
		var out, diag bytes.Buffer
		if code := run([]string{"edit", "remove", "deps", "--stdin"}, &out, &diag); code != 1 || out.Len() != 0 || !strings.Contains(diag.String(), want) {
			t.Fatalf("unexpected launcher fallback: %d %q %q", code, out.String(), diag.String())
		}
	}
	for _, args := range [][]string{{"help", "edit"}, {"edit", "--help"}, {"edit", "remove", "deps", "-h"}} {
		var out, diag bytes.Buffer
		if code := run(args, &out, &diag); code != 0 || diag.Len() != 0 || !strings.Contains(out.String(), want) {
			t.Errorf("%q: %d %q %q", args, code, out.String(), diag.String())
		}
	}
}
