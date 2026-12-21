package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// maxMetadataOutputBytes caps stdout/stderr buffered during Runner.Metadata.
const maxMetadataOutputBytes = 1 << 20

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
	onExceed func()
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.exceeded {
		return len(p), nil
	}
	remaining := b.limit - b.buf.Len()
	if len(p) > remaining {
		if remaining > 0 {
			_, _ = b.buf.Write(p[:remaining])
		}
		b.exceeded = true
		if b.onExceed != nil {
			b.onExceed()
		}
		return len(p), nil
	}
	_, _ = b.buf.Write(p)
	return len(p), nil
}

// Runner executes plugins based on their type.
type Runner struct {
	// WASI grants capabilities only to WASI plugins. Its zero value grants no
	// host filesystem, clock, or random source access.
	WASI WASICapabilities
}

// WASICapabilities explicitly grants access to caller-selected trusted trees.
// Workspace and Config are mounted read-only at /workspace and /config.
// The caller must ensure those trees are trusted and are not concurrently
// replaced with device nodes; do not mount system trees such as /proc.
type WASICapabilities struct {
	Workspace string
	Config    string
	Clock     bool
	Random    bool
}

// Metadata fetches plugin metadata using the metadata mode. Discovery runs
// without WASI capabilities even when Run is configured with grants.
func (r Runner) Metadata(ctx context.Context, plugin Plugin) (Metadata, error) {
	if plugin.Path == "" {
		return Metadata{}, fmt.Errorf("plugin %q has no path", plugin.Name)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stdout := limitedBuffer{limit: maxMetadataOutputBytes, onExceed: cancel}
	stderr := limitedBuffer{limit: maxMetadataOutputBytes}
	exitCode, err := runWithMode(runCtx, WASICapabilities{}, plugin, ModeMetadata, nil, strings.NewReader(""), &stdout, &stderr)
	if stdout.exceeded {
		return Metadata{}, fmt.Errorf("plugin %q metadata output exceeds maximum size of %d bytes", plugin.Name, maxMetadataOutputBytes)
	}
	if err != nil {
		return Metadata{}, err
	}
	if exitCode != 0 {
		return Metadata{}, fmt.Errorf("plugin %q exited with %d", plugin.Name, exitCode)
	}

	var metadata Metadata
	if err := json.Unmarshal(bytes.TrimSpace(stdout.buf.Bytes()), &metadata); err != nil {
		message := strings.TrimSpace(stderr.buf.String())
		if message == "" {
			message = strings.TrimSpace(stdout.buf.String())
		}
		if message != "" {
			return Metadata{}, fmt.Errorf("plugin %q metadata parse failed (%s): %w", plugin.Name, message, err)
		}
		return Metadata{}, fmt.Errorf("plugin %q metadata parse failed: %w", plugin.Name, err)
	}

	if metadata.APIVersion != MetadataAPIVersion {
		return Metadata{}, fmt.Errorf("plugin %q metadata api_version %d is unsupported", plugin.Name, metadata.APIVersion)
	}
	if metadata.Name != "" && metadata.Name != plugin.Name {
		return Metadata{}, fmt.Errorf("plugin %q metadata name mismatch (%s)", plugin.Name, metadata.Name)
	}
	if metadata.Name == "" {
		metadata.Name = plugin.Name
	}

	return metadata, nil
}

// Run executes a plugin with the provided args.
func (r Runner) Run(ctx context.Context, plugin Plugin, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	if plugin.Path == "" {
		return 1, fmt.Errorf("plugin %q has no path", plugin.Name)
	}
	return runWithMode(ctx, r.WASI, plugin, ModeExec, args, stdin, stdout, stderr)
}

func runWithMode(ctx context.Context, caps WASICapabilities, plugin Plugin, mode string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	switch plugin.EffectiveType() {
	case TypeExecutable:
		return runExec(ctx, plugin, mode, args, stdin, stdout, stderr)
	case TypeWasm:
		return runWasmWithCapabilities(ctx, caps, plugin, mode, args, stdin, stdout, stderr)
	default:
		return 1, fmt.Errorf("unsupported plugin type %q", plugin.Type)
	}
}
