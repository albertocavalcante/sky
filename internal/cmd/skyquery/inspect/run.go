package inspect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Run is only entered through the explicit compare subcommand. Never infer a
// build host from files encountered by the static source indexer.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var o options
	f := flag.NewFlagSet("skyquery compare", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&o.host, "host", "", "bazel or buck2")
	f.StringVar(&o.workspace, "workspace", ".", "trusted workspace root")
	f.StringVar(&o.binary, "binary", "", "absolute path to host executable (default: host name on PATH)")
	f.StringVar(&o.isolation, "isolation-dir", "", "Buck2 isolation directory name")
	f.StringVar(&o.provider, "provider", "", "Bazel provider key, e.g. //:greeting.bzl%GreetingInfo")
	f.Func("left", "first setting, repeatable", func(s string) error {
		o.left = append(o.left, s)
		return nil
	})
	f.Func("right", "second setting, repeatable", func(s string) error {
		o.right = append(o.right, s)
		return nil
	})
	f.Usage = func() {
		_, _ = io.WriteString(stderr, `Usage: skyquery compare --host HOST [flags] //pkg:target

Run cquery and aquery in a trusted workspace. Project code can run and
fetch dependencies. JSON output includes configuration, provider values
and planned file contents. Only write actions are supported.

  skyquery compare --host=bazel --provider=//:greeting.bzl%GreetingInfo --left=style=casual --right=style=formal //:hello
  skyquery compare --host=buck2 --isolation-dir=demo --left=demo.style=casual --right=demo.style=formal //:hello

Flags:
`)
		f.PrintDefaults()
	}

	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 1 {
		return errors.New("expected one target label, see skyquery compare --help")
	}
	o.label = f.Arg(0)
	if err := o.validate(); err != nil {
		return err
	}

	dir, err := filepath.Abs(o.workspace)
	if err != nil {
		return err
	}
	o.workspace, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if o.binary == "" {
		o.binary, err = exec.LookPath(o.host)
		if err != nil {
			return err
		}
	}
	if !filepath.IsAbs(o.binary) {
		return errors.New("host executable path must be absolute")
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result, err := compare(ctx, o, o.execute)
	if err != nil {
		return err
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}

const outputLimit = 8 << 20

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		b.exceeded = true
		return 0, errors.New("host output too large")
	}
	return b.buf.Write(p)
}

func (o options) execute(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, o.binary, args...)
	cmd.Dir = o.workspace
	cmd.WaitDelay = time.Second
	out, diagnostics := limitedBuffer{limit: outputLimit}, limitedBuffer{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if out.exceeded || diagnostics.exceeded {
		return nil, errors.New("host exceeded the 8 MiB output or 64 KiB diagnostic limit")
	}
	if err != nil {
		return nil, fmt.Errorf("%w (host diagnostics: %q)", err, strings.TrimSpace(diagnostics.buf.String()))
	}
	return out.buf.Bytes(), nil
}
