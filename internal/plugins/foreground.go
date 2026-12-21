package plugins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// RunForegroundCommand forwards termination signals to a CLI child and waits
// for its actual exit status. Metadata and library calls retain their
// context-based cancellation semantics.
func RunForegroundCommand(cmd *exec.Cmd) (int, error) {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	forward := prepareForeground(cmd)
	if err := cmd.Start(); err != nil {
		return 1, err
	}
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		for {
			select {
			case <-done:
				return
			case sig := <-signals:
				forward(sig)
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	<-exited
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return ExitCode(exitErr), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// RunForeground executes a CLI plugin. Executables receive termination signals
// and WASI guests receive cancellation through their execution context.
func (r Runner) RunForeground(plugin Plugin, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	if plugin.EffectiveType() == TypeExecutable && plugin.Path != "" {
		if err := validateExactExecutablePath(plugin.Path); err != nil {
			return 1, fmt.Errorf("plugin %q: %w", plugin.Name, err)
		}
		cmd := exec.Command(plugin.Path, args...)
		configureExec(cmd, plugin, ModeExec, stdin, stdout, stderr)
		return RunForegroundCommand(cmd)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return r.Run(ctx, plugin, args, stdin, stdout, stderr)
}
