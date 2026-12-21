package skyplugin

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
)

// Plugin defines a Sky plugin.
type Plugin struct {
	// Metadata describes the plugin for discovery.
	Metadata Metadata

	// Run is the main entry point for the plugin.
	// It receives the CLI arguments (excluding the program name).
	Run func(ctx context.Context, args []string) error
}

// Serve is the main entrypoint for plugins.
// It handles the plugin protocol:
//   - If running in metadata mode, outputs metadata and exits
//   - Otherwise, calls the Run function with a cancellable context
//
// Usage:
//
//	func main() {
//		skyplugin.Serve(skyplugin.Plugin{
//			Metadata: skyplugin.Metadata{
//				APIVersion: 1,
//				Name:       "my-plugin",
//				Version:    "1.0.0",
//				Summary:    "Does something useful",
//			},
//			Run: func(ctx context.Context, args []string) error {
//				// Plugin logic here
//				return nil
//			},
//		})
//	}
func Serve(p Plugin) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	code := ServeWithConfig(p, ServeConfig{Context: ctx})
	cancel()
	// Historically metadata mode exits even on success.
	if code != 0 || (IsPlugin() && IsMetadataMode()) {
		os.Exit(code)
	}
}

// ServeConfig supplies process dependencies to ServeWithConfig. Nil fields use
// the corresponding process defaults. A non-nil empty Args selects no arguments.
type ServeConfig struct {
	Context context.Context
	Args    []string
	Stdout  io.Writer
	Stderr  io.Writer
	Getenv  func(string) string
	// RunWithIO, when non-nil, takes precedence over Plugin.Run.
	RunWithIO func(context.Context, []string, io.Writer, io.Writer) error
}

// ServeWithConfig runs the plugin protocol and returns its exit status without
// terminating the process. Legacy Run callbacks control their own output;
// RunWithIO receives the configured writers explicitly.
func ServeWithConfig(p Plugin, cfg ServeConfig) int {
	if cfg.Context == nil {
		cfg.Context = context.Background()
	}
	if cfg.Args == nil && len(os.Args) > 1 {
		cfg.Args = os.Args[1:]
	}
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.Getenv("SKY_PLUGIN") != "1" {
		_, _ = fmt.Fprintf(cfg.Stderr, "This is a Sky plugin. Run it with: sky %s\n", p.Metadata.Name)
		return 1
	}
	if cfg.Getenv("SKY_PLUGIN_MODE") == "metadata" {
		if err := writeMetadata(cfg.Stdout, p.Metadata); err != nil {
			return 1
		}
		return 0
	}
	var err error
	switch {
	case cfg.RunWithIO != nil:
		err = cfg.RunWithIO(cfg.Context, cfg.Args, cfg.Stdout, cfg.Stderr)
	case p.Run != nil:
		err = p.Run(cfg.Context, cfg.Args)
	default:
		_, _ = fmt.Fprintln(cfg.Stderr, "plugin Run function is not configured")
		return 1
	}
	if err != nil {
		_, _ = fmt.Fprintln(cfg.Stderr, err)
		return 1
	}
	return 0
}

// ServeFunc is a convenience wrapper around Serve for simple plugins.
//
// Usage:
//
//	func main() {
//		skyplugin.ServeFunc(
//			skyplugin.Metadata{Name: "hello", Version: "1.0.0"},
//			func(ctx context.Context, args []string) error {
//				fmt.Println("Hello!")
//				return nil
//			},
//		)
//	}
func ServeFunc(m Metadata, run func(ctx context.Context, args []string) error) {
	Serve(Plugin{Metadata: m, Run: run})
}
