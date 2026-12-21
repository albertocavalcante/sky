package plugins

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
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
	return runWasmWithCapabilities(ctx, WASICapabilities{}, plugin, mode, args, stdin, stdout, stderr)
}

func runWasmWithCapabilities(ctx context.Context, caps WASICapabilities, plugin Plugin, mode string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	wasmBytes, err := os.ReadFile(plugin.Path)
	if err != nil {
		return 1, err
	}

	argv := append([]string{plugin.Name}, args...)
	config := wazero.NewModuleConfig().
		WithArgs(argv...).
		WithStdin(stdin).
		WithStdout(stdout).
		WithStderr(stderr)

	config, roots, err := configureWASI(config, caps)
	if err != nil {
		return 1, err
	}
	defer func() {
		for _, root := range roots {
			_ = root.Close()
		}
	}()

	runtimeConfig := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(maxWasmMemoryPages)
	runtime := wazero.NewRuntimeWithConfig(ctx, runtimeConfig)
	defer func() { _ = runtime.Close(context.Background()) }()

	if _, err := wasi_snapshot_preview1.Instantiate(ctx, runtime); err != nil {
		return 1, err
	}

	// Add plugin environment variables
	for _, kv := range pluginEnv(plugin.Name, mode) {
		parts := splitEnvVar(kv)
		if len(parts) == 2 && parts[0] != EnvWorkspaceRoot && parts[0] != EnvConfigDir {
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

// configureWASI only opens explicitly selected roots; a failed setup closes
// any previously opened handles. The caller owns handles returned on success.
func configureWASI(config wazero.ModuleConfig, caps WASICapabilities) (wazero.ModuleConfig, []*os.Root, error) {
	if (caps.Workspace != "" || caps.Config != "") && !wasiMountsSupported {
		return config, nil, fmt.Errorf("WASI directory mounts are unsupported on this platform")
	}
	var roots []*os.Root
	mounts := wazero.NewFSConfig()
	for _, mount := range []struct{ host, guest, env string }{{caps.Workspace, "/workspace", EnvWorkspaceRoot}, {caps.Config, "/config", EnvConfigDir}} {
		if mount.host == "" {
			continue
		}
		root, err := os.OpenRoot(mount.host)
		if err != nil {
			for _, r := range roots {
				_ = r.Close()
			}
			return config, nil, fmt.Errorf("open WASI %s mount: %w", mount.guest, err)
		}
		roots = append(roots, root)
		mounts = mounts.WithFSMount(wasiRootFS{root}, mount.guest)
		config = config.WithEnv(mount.env, mount.guest)
	}
	if len(roots) > 0 {
		config = config.WithFSConfig(mounts)
	}
	if caps.Clock {
		config = config.WithSysWalltime().WithSysNanotime().WithSysNanosleep()
	}
	if caps.Random {
		config = config.WithRandSource(rand.Reader)
	}
	return config, roots, nil
}
