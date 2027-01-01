package skydap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	buck2debug "github.com/albertocavalcante/buck2-debug-go"
	"github.com/albertocavalcante/dap-go/proxy"
	"github.com/albertocavalcante/sky/internal/cmd/skydap/buck2trigger"
)

type buck2Plan struct {
	attach, trigger []string
}

// A managed command takes one literal label. Query expressions, response
// files and additional flags are outside this interface.
var literalLabel = regexp.MustCompile(`^([a-zA-Z0-9_.-]+)?//([a-zA-Z0-9_./+-]*):[a-zA-Z0-9_.+-]+$`)

func planBuck2(kind, label string, flags []string) (buck2Plan, error) {
	if kind == "" && label == "" {
		return buck2Plan{attach: append([]string{"starlark", "debug-attach"}, flags...)}, nil
	}
	match := literalLabel.FindStringSubmatch(label)
	if match == nil || strings.HasPrefix(label, "-") || strings.HasPrefix(match[2], "/") || (match[2] != "" && (path.Clean(match[2]) != match[2] || match[2] == "." || match[2] == ".." || strings.HasPrefix(match[2], "../"))) {
		return buck2Plan{}, errors.New("--buck2-label requires one explicit label such as //pkg:target or //demo.bxl:main")
	}
	var isolation string
	switch {
	case len(flags) == 2 && flags[0] == "--isolation-dir":
		isolation = flags[1]
	case len(flags) == 1:
		if name, ok := strings.CutPrefix(flags[0], "--isolation-dir="); ok {
			isolation = name
		}
	}
	if isolation == "" {
		return buck2Plan{}, errors.New("--buck2-trigger requires exactly -- --isolation-dir NAME after the adapter flags")
	}
	common := buck2debug.CommonOptions{IsolationDir: isolation}
	var plan buck2Plan
	var err error
	var attach buck2debug.AttachConfig
	switch kind {
	case "bxl":
		cfg := buck2debug.BXLConfig{Label: label, Common: common, ExtraArgs: []string{"--local-only"}}
		plan.trigger, err = cfg.Args()
		attach = cfg.AttachConfig()
	case "targets", "build":
		cfg := buck2debug.CommandConfig{Kind: buck2debug.CommandKind(kind), Targets: []string{label}, Common: common}
		plan.trigger, err = cfg.Args()
		attach = cfg.AttachConfig()
	default:
		return buck2Plan{}, errors.New("--buck2-trigger must be targets, build or bxl")
	}
	if err != nil {
		return buck2Plan{}, err
	}
	plan.attach, err = attach.Args()
	return plan, err
}

// Only explicit adapter arguments select the executable, label and working
// directory. DAP traffic can signal readiness or cancel, never supply a command.
type managedTrigger struct {
	ready  buck2trigger.Readiness
	cancel context.CancelFunc
	once   sync.Once
	start  chan error
}

func (t *managedTrigger) signal(start bool, err error) {
	if errors.Is(err, buck2trigger.ErrDisconnected) {
		t.cancel()
		return
	}
	if start || err != nil {
		t.once.Do(func() { t.start <- err })
	}
}

func (t *managedTrigger) observe(client, backend proxy.Transform) (proxy.Transform, proxy.Transform) {
	return func(raw json.RawMessage) (json.RawMessage, error) {
			t.signal(false, t.ready.Client(raw))
			if client != nil {
				return client(raw)
			}
			return raw, nil
		}, func(raw json.RawMessage) (json.RawMessage, error) {
			if backend != nil {
				var err error
				raw, err = backend(raw)
				if err != nil {
					return nil, err
				}
			}
			t.signal(t.ready.Backend(raw))
			return raw, nil
		}
}

func (t *managedTrigger) run(ctx context.Context, bridge *proxy.Bridge, bin, dir string, args []string) {
	select {
	case <-ctx.Done():
		return
	case err := <-t.start:
		if err != nil {
			_ = bridge.SendClientOutput("stderr", fmt.Sprintf("Buck2 command skipped: %v\n", err))
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	// Bound memory and avoid mixing child output with DAP framing. Preserve
	// the end of failure diagnostics, including the final exit message.
	out := &tailBuffer{max: 64 << 10}
	cmd.Stdout, cmd.Stderr = out, out
	if err := bridge.SendClientOutput("console", fmt.Sprintf("Buck2 debugger configured. Running %q in %q\n", cmd.Args, dir)); err != nil {
		return
	}
	err := cmd.Run()
	if ctx.Err() != nil {
		return
	}
	if text := out.String(); text != "" {
		_ = bridge.SendClientOutput("console", text+"\n")
	}
	if err != nil {
		_ = bridge.SendClientOutput("stderr", fmt.Sprintf("Buck2 command failed: %v\n", err))
	} else {
		message := "Buck2 command completed. The debugger is still attached.\n"
		if !t.ready.SawStop() {
			message += "No stop observed since configuration. Check the breakpoint response and physical source path. Buck2 may reuse unchanged work.\n"
		}
		_ = bridge.SendClientOutput("console", message)
	}
}
