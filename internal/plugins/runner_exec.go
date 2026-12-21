package plugins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// ExitCode converts a finished process's exit error into a shell-style exit
// code: the process exit status, or 128+signal when it was killed by a signal.
func ExitCode(exitErr *exec.ExitError) int {
	if code := exitErr.ExitCode(); code >= 0 {
		return code
	}
	if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return 1
}

func runExec(ctx context.Context, plugin Plugin, mode string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	// On Windows os/exec searches PATHEXT for an extensionless path, which
	// could run a different file from the one named by the catalog.
	if runtime.GOOS == "windows" && filepath.Ext(plugin.Path) == "" {
		return 1, fmt.Errorf("plugin %q has an extensionless executable path", plugin.Name)
	}
	cmd := exec.CommandContext(ctx, plugin.Path, args...)
	configureExec(cmd, plugin, mode, stdin, stdout, stderr)
	var stopMetadata func(os.Signal)
	if mode == ModeMetadata {
		// Metadata runs without a terminal. Kill its process group on Unix
		// and bound time spent draining inherited pipes after cancellation.
		stopMetadata = prepareForeground(cmd)
		cmd.Cancel = func() error {
			stopMetadata(os.Kill)
			return nil
		}
		cmd.WaitDelay = time.Second
	}

	if err := cmd.Run(); err != nil {
		if stopMetadata != nil && errors.Is(err, exec.ErrWaitDelay) {
			// The metadata producer exited successfully but a descendant
			// inherited its pipes. The captured JSON is still independently
			// validated by Runner.Metadata.
			stopMetadata(os.Kill)
			return 0, nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return ExitCode(exitErr), nil
		}
		return 1, err
	}
	return 0, nil
}

func configureExec(cmd *exec.Cmd, plugin Plugin, mode string, stdin io.Reader, stdout, stderr io.Writer) {
	cmd.Env = append(os.Environ(), pluginEnv(plugin.Name, mode)...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Stdin = stdin
}

// pluginEnv returns the environment variables for plugin execution.
func pluginEnv(name, mode string) []string {
	env := []string{
		EnvPlugin + "=1",
		EnvPluginMode + "=" + mode,
		EnvPluginName + "=" + name,
	}

	// Add workspace root (v1.1)
	if root := FindWorkspaceRoot(); root != "" {
		env = append(env, EnvWorkspaceRoot+"="+root)
	}

	// Add config dir (v1.1)
	if configDir := configDirPath(); configDir != "" {
		env = append(env, EnvConfigDir+"="+configDir)
	}

	// Propagate output format if set
	if format := os.Getenv(EnvOutputFormat); format != "" {
		env = append(env, EnvOutputFormat+"="+format)
	}

	// Propagate no color if enabled (SKY_NO_COLOR=1 or non-empty NO_COLOR per no-color.org).
	if os.Getenv(EnvNoColor) == "1" || os.Getenv("NO_COLOR") != "" {
		env = append(env, EnvNoColor+"=1")
	}

	// Propagate verbose if set
	if verbose := os.Getenv(EnvVerbose); verbose != "" {
		env = append(env, EnvVerbose+"="+verbose)
	}

	return env
}

// configDirPath returns the Sky config directory path.
func configDirPath() string {
	store, err := DefaultStore()
	if err != nil {
		return ""
	}
	return store.Root
}

// splitEnvVar splits an environment variable string "KEY=value" into parts.
func splitEnvVar(kv string) []string {
	idx := 0
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			idx = i
			break
		}
	}
	if idx == 0 {
		return nil
	}
	return []string{kv[:idx], kv[idx+1:]}
}
