package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParsePluginType(t *testing.T) {
	cases := []struct {
		input    string
		expected PluginType
		ok       bool
	}{
		{input: "", expected: TypeExecutable, ok: true},
		{input: "exe", expected: TypeExecutable, ok: true},
		{input: "wasm", expected: TypeWasm, ok: true},
		{input: "bad", expected: "", ok: false},
	}

	for _, tc := range cases {
		got, err := ParsePluginType(tc.input)
		if tc.ok && err != nil {
			t.Fatalf("expected %q to parse: %v", tc.input, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("expected %q to fail", tc.input)
		}
		if tc.ok && got != tc.expected {
			t.Fatalf("expected %q to parse as %q, got %q", tc.input, tc.expected, got)
		}
	}
}

func TestDetectPluginType(t *testing.T) {
	cases := []struct {
		input    string
		expected PluginType
	}{
		{input: "plugin.wasm", expected: TypeWasm},
		{input: "plugin", expected: TypeExecutable},
		{input: "https://example.com/plug.wasm", expected: TypeWasm},
		{input: "https://example.com/plug.wasm?token=abc", expected: TypeWasm},
		{input: "https://example.com/plug.wasm#v1", expected: TypeWasm},
		{input: "https://example.com/plug?file=foo.wasm", expected: TypeExecutable},
		{input: "https://example.com/plug", expected: TypeExecutable},
	}

	for _, tc := range cases {
		got := DetectPluginType(tc.input)
		if got != tc.expected {
			t.Fatalf("expected %q to detect %q, got %q", tc.input, tc.expected, got)
		}
	}
}

func TestExecRunnerMetadataAndRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script plugins are not supported on windows")
	}

	dir := t.TempDir()
	pluginPath := filepath.Join(dir, "demo-plugin")
	script := strings.Join([]string{
		"#!/bin/sh",
		"if [ \"$SKY_PLUGIN_MODE\" = \"metadata\" ]; then",
		"  echo '{\"api_version\":1,\"name\":\"demo\",\"version\":\"0.1.0\",\"summary\":\"Demo plugin\",\"commands\":[{\"name\":\"hello\",\"summary\":\"Say hi\"}]}'",
		"  exit 0",
		"fi",
		"echo \"args:$@\"",
		"exit 0",
	}, "\n")

	if err := os.WriteFile(pluginPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	runner := Runner{}
	plugin := Plugin{
		Name: "demo",
		Path: pluginPath,
		Type: TypeExecutable,
	}

	metadata, err := runner.Metadata(context.Background(), plugin)
	if err != nil {
		t.Fatalf("metadata: %v", err)
	}
	if metadata.Name != "demo" {
		t.Fatalf("expected metadata name demo, got %q", metadata.Name)
	}
	if metadata.APIVersion != 1 {
		t.Fatalf("expected api version 1, got %d", metadata.APIVersion)
	}
	if metadata.Summary != "Demo plugin" {
		t.Fatalf("expected summary, got %q", metadata.Summary)
	}
	if len(metadata.Commands) != 1 || metadata.Commands[0].Name != "hello" {
		t.Fatalf("expected command metadata")
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	exitCode, err := runner.Run(context.Background(), plugin, []string{"alpha", "beta"}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("expected exit code 0, got %d", exitCode)
	}
	if !strings.Contains(stdout.String(), "args:alpha beta") {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected empty stderr, got %s", stderr.String())
	}
}

func TestRunExec_SignalExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script plugins are not supported on windows")
	}
	script := filepath.Join(t.TempDir(), "p")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nkill -TERM $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, err := runExec(context.Background(), Plugin{Name: "p", Path: script}, "run", nil, nil, &bytes.Buffer{}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if code != 143 {
		t.Fatalf("exit code = %d, want 143", code)
	}
}

// wasmInfiniteLoop is a minimal WASI module exporting `_start` with an infinite
// loop: (module (func (export "_start") (loop (br 0))))
var wasmInfiniteLoop = []byte{
	0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, // magic + version
	0x01, 0x04, 0x01, 0x60, 0x00, 0x00, // type section: () -> ()
	0x03, 0x02, 0x01, 0x00, // function section: func 0 has type 0
	0x07, 0x0a, 0x01, 0x06, '_', 's', 't', 'a', 'r', 't', 0x00, 0x00, // export "_start"
	0x0a, 0x09, 0x01, 0x07, 0x00, 0x03, 0x40, 0x0c, 0x00, 0x0b, 0x0b, // code: loop br 0 end
}

// wasmLargeMemory is a minimal WASI module declaring 5000 memory pages (320 MiB),
// exceeding the 256 MiB (4096 pages) WASI runtime memory cap.
var wasmLargeMemory = []byte{
	0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, // magic + version
	0x01, 0x04, 0x01, 0x60, 0x00, 0x00, // type section: () -> ()
	0x03, 0x02, 0x01, 0x00, // function section: func 0 has type 0
	0x05, 0x04, 0x01, 0x00, 0x88, 0x27, // memory section: min=5000 pages (320 MiB)
	0x07, 0x0a, 0x01, 0x06, '_', 's', 't', 'a', 'r', 't', 0x00, 0x00, // export "_start"
	0x0a, 0x04, 0x01, 0x02, 0x00, 0x0b, // code: empty func
}

func TestRunWasm_CancelsOnContextDone(t *testing.T) {
	wasmPath := filepath.Join(t.TempDir(), "hang.wasm")
	if err := os.WriteFile(wasmPath, wasmInfiniteLoop, 0o644); err != nil {
		t.Fatal(err)
	}
	plugin := Plugin{Name: "hang", Path: wasmPath, Type: TypeWasm}

	t.Run("timeout", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		type res struct {
			code int
			err  error
		}
		done := make(chan res, 1)
		go func() {
			code, err := Runner{}.Run(ctx, plugin, nil, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
			done <- res{code, err}
		}()

		select {
		case r := <-done:
			if !errors.Is(r.err, context.DeadlineExceeded) {
				t.Fatalf("want DeadlineExceeded, got code=%d err=%v", r.code, r.err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("WASI plugin ignored context timeout")
		}
	})

	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(100*time.Millisecond, cancel)

		type res struct {
			code int
			err  error
		}
		done := make(chan res, 1)
		go func() {
			code, err := Runner{}.Run(ctx, plugin, nil, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
			done <- res{code, err}
		}()

		select {
		case r := <-done:
			if !errors.Is(r.err, context.Canceled) {
				t.Fatalf("want Canceled, got code=%d err=%v", r.code, r.err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("WASI plugin ignored context cancel")
		}
	})
}

func TestRunWasm_MemoryLimitEnforced(t *testing.T) {
	wasmPath := filepath.Join(t.TempDir(), "bigmem.wasm")
	if err := os.WriteFile(wasmPath, wasmLargeMemory, 0o644); err != nil {
		t.Fatal(err)
	}
	plugin := Plugin{Name: "bigmem", Path: wasmPath, Type: TypeWasm}

	_, err := Runner{}.Run(context.Background(), plugin, nil, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("expected error for WASM plugin exceeding memory limit")
	}
}

func TestRunnerMetadata_WrapsJSONError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script plugins are not supported on windows")
	}
	script := filepath.Join(t.TempDir(), "badjson")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'not-valid-json'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Runner{}.Metadata(context.Background(), Plugin{Name: "badjson", Path: script, Type: TypeExecutable})
	if err == nil {
		t.Fatal("expected parse error")
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("expected wrapped *json.SyntaxError, got: %v", err)
	}
}

func TestRunnerMetadata_BoundedOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script plugins are not supported on windows")
	}
	// Emit >1 MiB of spaces followed by valid JSON metadata.
	script := filepath.Join(t.TempDir(), "huge")
	body := "#!/bin/sh\ndd if=/dev/zero bs=1024 count=1200 2>/dev/null | tr '\\0' ' '\necho '{\"api_version\":1,\"name\":\"huge\"}'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Runner{}.Metadata(context.Background(), Plugin{Name: "huge", Path: script, Type: TypeExecutable})
	if err == nil {
		t.Fatal("expected error when metadata output exceeds limit")
	}
}

func TestPluginEnv_NoColor(t *testing.T) {
	tests := []struct {
		name      string
		skyNoCol  *string
		noCol     *string
		wantNoCol bool
	}{
		{name: "unset", wantNoCol: false},
		{name: "sky_zero", skyNoCol: strPtr("0"), wantNoCol: false},
		{name: "sky_one", skyNoCol: strPtr("1"), wantNoCol: true},
		{name: "no_color_empty", noCol: strPtr(""), wantNoCol: false},
		{name: "no_color_nonempty", noCol: strPtr("1"), wantNoCol: true},
		{name: "sky_zero_and_no_color_empty", skyNoCol: strPtr("0"), noCol: strPtr(""), wantNoCol: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvNoColor, "")
			t.Setenv("NO_COLOR", "")
			_ = os.Unsetenv(EnvNoColor)
			_ = os.Unsetenv("NO_COLOR")
			if tc.skyNoCol != nil {
				t.Setenv(EnvNoColor, *tc.skyNoCol)
			}
			if tc.noCol != nil {
				t.Setenv("NO_COLOR", *tc.noCol)
			}

			env := pluginEnv("demo", ModeExec)
			got := slices.Contains(env, EnvNoColor+"=1")
			if got != tc.wantNoCol {
				t.Fatalf("pluginEnv SKY_NO_COLOR=1 present = %v, want %v (env=%v)", got, tc.wantNoCol, env)
			}
		})
	}
}

func strPtr(s string) *string { return &s }

func TestLimitedBufferExactLimit(t *testing.T) {
	exceededCalled := false
	b := &limitedBuffer{limit: 4, onExceed: func() { exceededCalled = true }}
	if n, err := b.Write([]byte("abcd")); err != nil || n != 4 {
		t.Fatalf("Write exact limit = %d, %v", n, err)
	}
	if b.exceeded || exceededCalled {
		t.Fatal("exact limit write must not mark exceeded")
	}
	if n, err := b.Write([]byte("e")); err != nil || n != 1 {
		t.Fatalf("Write past limit = %d, %v", n, err)
	}
	if !b.exceeded || !exceededCalled {
		t.Fatal("write past limit must mark exceeded and call onExceed")
	}
	if b.buf.String() != "abcd" {
		t.Fatalf("buf = %q, want abcd", b.buf.String())
	}
}

func TestRunnerMetadata_ValidationErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script plugins are not supported on windows")
	}
	// Missing path
	if _, err := (Runner{}).Metadata(context.Background(), Plugin{Name: "p"}); err == nil {
		t.Error("expected error for empty path")
	}
	if _, err := (Runner{}).Run(context.Background(), Plugin{Name: "p"}, nil, nil, nil, nil); err == nil {
		t.Error("expected Run error for empty path")
	}

	writeScript := func(body string) string {
		p := filepath.Join(t.TempDir(), "plug")
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Unsupported api_version
	if _, err := (Runner{}).Metadata(context.Background(), Plugin{
		Name: "demo", Path: writeScript(`echo '{"api_version":99,"name":"demo"}'`), Type: TypeExecutable,
	}); err == nil || !strings.Contains(err.Error(), "api_version") {
		t.Errorf("unsupported api_version: got %v", err)
	}

	// Name mismatch
	if _, err := (Runner{}).Metadata(context.Background(), Plugin{
		Name: "demo", Path: writeScript(`echo '{"api_version":1,"name":"other"}'`), Type: TypeExecutable,
	}); err == nil || !strings.Contains(err.Error(), "name mismatch") {
		t.Errorf("name mismatch: got %v", err)
	}

	// Omitted name defaults to plugin.Name
	md, err := (Runner{}).Metadata(context.Background(), Plugin{
		Name: "demo", Path: writeScript(`echo '{"api_version":1}'`), Type: TypeExecutable,
	})
	if err != nil || md.Name != "demo" {
		t.Errorf("empty metadata name: got %+v, %v", md, err)
	}

	// Non-zero exit code
	if _, err := (Runner{}).Metadata(context.Background(), Plugin{
		Name: "demo", Path: writeScript(`exit 2`), Type: TypeExecutable,
	}); err == nil || !strings.Contains(err.Error(), "exited with 2") {
		t.Errorf("non-zero exit: got %v", err)
	}
}
