package plugins

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

// maxWasmMemoryPages caps linear memory per WASI plugin to 256 MiB
// (4096 pages * 64 KiB/page) instead of wazero's 4 GiB default.
const maxWasmMemoryPages uint32 = 4096

func runWasm(ctx context.Context, plugin Plugin, mode string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	wasmBytes, err := os.ReadFile(plugin.Path)
	if err != nil {
		return 1, err
	}

	runtimeConfig := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(maxWasmMemoryPages)
	runtime := wazero.NewRuntimeWithConfig(ctx, runtimeConfig)
	defer func() { _ = runtime.Close(context.Background()) }()

	if _, err := wasi_snapshot_preview1.Instantiate(ctx, runtime); err != nil {
		return 1, err
	}

	argv := append([]string{plugin.Name}, args...)
	config := wazero.NewModuleConfig().
		WithArgs(argv...).
		WithStdin(stdin).
		WithStdout(stdout).
		WithStderr(stderr)

	// Add plugin environment variables
	for _, kv := range pluginEnv(plugin.Name, mode) {
		parts := splitEnvVar(kv)
		if len(parts) == 2 {
			config = config.WithEnv(parts[0], parts[1])
		}
	}

	_, err = runtime.InstantiateWithConfig(ctx, wasmBytes, config)
	if err == nil {
		return 0, nil
	}

	var exitErr *sys.ExitError
	if errors.As(err, &exitErr) {
		switch exitErr.ExitCode() {
		case sys.ExitCodeContextCanceled:
			return 1, context.Canceled
		case sys.ExitCodeDeadlineExceeded:
			return 1, context.DeadlineExceeded
		default:
			return int(exitErr.ExitCode()), nil
		}
	}
	return 1, err
}
