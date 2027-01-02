// Command sky is the unified command line for the Sky tools and their plugins.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/albertocavalcante/sky/internal/atomicdir"
	"github.com/albertocavalcante/sky/internal/plugins"
	"github.com/albertocavalcante/sky/internal/version"
)

// coreCommands maps short aliases to standalone binary names.
// These commands are dispatched to co-located binaries before falling back to plugins.
var coreCommands = map[string]string{
	"fmt":   "skyfmt",
	"lint":  "skylint",
	"check": "skycheck",
	"query": "skyquery",
	"repl":  "skyrepl",
	"test":  "skytest",
	"doc":   "skydoc",
	"ls":    "skyls",
	"dap":   "skydap",
	"cov":   "skycov",
	"ci":    "sky-ci",
}

// exitInterrupted is the status after Ctrl-C or a request to terminate. Shells
// report the same for a command that Ctrl-C ended.
const exitInterrupted = 130

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		printUsage(stdout)
		return 0
	}

	if len(args) == 2 && ((args[0] == "version" && isHelp(args[1])) || (args[0] == "help" && args[1] == "version")) {
		writeln(stdout, "Usage: sky version")
		writeln(stdout, "Show the installed version of Sky.")
		return 0
	}

	switch args[0] {
	case "version", "--version", "-v":
		writef(stdout, "sky %s\n", version.String())
		return 0
	case "edit":
		return runEdit(args[1:], stdout, stderr)
	case "new":
		return runNew(args[1:], stdout, stderr)
	case "plugin":
		return runPlugin(args[1:], stdout, stderr)
	case "help":
		if len(args) == 1 {
			printUsage(stdout)
			return 0
		}
		if len(args) != 2 {
			writeln(stderr, "usage: sky help <command>")
			return 2
		}
		if args[1] == "edit" {
			return runEdit([]string{"--help"}, stdout, stderr)
		}
		if args[1] == "new" {
			printNewUsage(stdout)
			return 0
		}
		if args[1] == "plugin" {
			printPluginUsage(stdout)
			return 0
		}
		if isCoreName(args[1]) {
			return runCoreHelp(args[1], stdout, stderr)
		}
		writef(stderr, "sky: unknown help topic %q\n", args[1])
		return 2
	default:
		if len(args) == 2 && isHelp(args[1]) && isCoreName(args[0]) {
			return runCoreHelp(args[0], stdout, stderr)
		}
		// Check for core command aliases (fmt, lint, check, etc.)
		if _, ok := coreCommands[args[0]]; ok {
			return runCoreCommand(args[0], args[1:], stdout, stderr)
		}
		// Check if it's an embedded tool by full name (skylint, skyfmt, etc.)
		if tool := getEmbeddedTool(args[0]); tool != nil {
			return tool(context.Background(), args[1:], os.Stdin, stdout, stderr)
		}
		return runInstalledPlugin(args, stdout, stderr)
	}
}

// runEdit never dispatches source snapshots to an installed plugin.
func runEdit(args []string, stdout, stderr io.Writer) int {
	if tool := getEmbeddedTool("edit"); tool != nil {
		return tool(context.Background(), args, os.Stdin, stdout, stderr)
	}
	const hint = "sky edit requires the full Sky bundle. Install sky_full as sky. To run an edit plugin, use sky plugin run edit."
	if len(args) >= 1 && isHelp(args[len(args)-1]) {
		writeln(stdout, hint)
		return 0
	}
	writeln(stderr, hint)
	return 1
}

// isCoreName recognizes both aliases and standalone tool names in either build.
func isCoreName(name string) bool {
	if _, ok := coreCommands[name]; ok {
		return true
	}
	for _, binary := range coreCommands {
		if name == binary {
			return true
		}
	}
	return false
}

// runCoreHelp never falls back to plugins. Some embedded tools and external
// binaries still print help on stderr, so collect both streams for this route.
func runCoreHelp(name string, stdout, stderr io.Writer) int {
	var out, errOut bytes.Buffer
	var code int
	if tool := getEmbeddedTool(name); tool != nil {
		code = tool(context.Background(), []string{"--help"}, os.Stdin, &out, &errOut)
	} else {
		binary := coreCommands[name]
		if binary == "" {
			binary = name
		}
		path, err := findCoreBinary(binary)
		if err != nil {
			writef(stderr, "sky: %s is not installed; install %s to see its help\n", binary, binary)
			return 2
		}
		cmd := exec.Command(path, "--help")
		cmd.Stdout, cmd.Stderr, cmd.Stdin = &out, &errOut, os.Stdin
		code, err = plugins.RunForegroundCommand(cmd)
		if err != nil {
			writef(stderr, "sky: %v\n", err)
			return code
		}
	}
	if code != 0 {
		_, _ = io.Copy(stderr, &out)
		_, _ = io.Copy(stderr, &errOut)
		return code
	}
	text := out.String() + errOut.String()
	if binary, ok := coreCommands[name]; ok {
		text = strings.ReplaceAll(text, "Usage: "+binary+" ", "Usage: sky "+name+" ")
		text = strings.ReplaceAll(text, "\n  "+binary+" ", "\n  sky "+name+" ")
	}
	_, _ = io.WriteString(stdout, text)
	return 0
}

// runCoreCommand runs a core command.
// Resolution order:
// 1. Embedded tools (if built with -tags=sky_full)
// 2. External binary in same directory as sky executable
// 3. External binary in PATH
// 4. Plugin system
func runCoreCommand(name string, args []string, stdout, stderr io.Writer) int {
	// First, check for embedded tool
	if tool := getEmbeddedTool(name); tool != nil {
		return tool(context.Background(), args, os.Stdin, stdout, stderr)
	}

	// Try to find the external binary
	binary := coreCommands[name]
	if binary == "" {
		binary = name // Use name directly if not in alias map
	}

	path, err := findCoreBinary(binary)
	if err != nil {
		// Fall back to plugin system
		return runInstalledPluginWithCapabilities(append([]string{name}, args...), plugins.WASICapabilities{}, binary, stdout, stderr)
	}

	cmd := exec.Command(path, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Stdin = os.Stdin

	code, err := plugins.RunForegroundCommand(cmd)
	if err != nil {
		writef(stderr, "sky: %v\n", err)
	}
	return code
}

// findCoreBinary looks for a core command binary.
// It first checks the same directory as the sky binary, then falls back to PATH.
func findCoreBinary(name string) (string, error) {
	// Try to find the binary alongside the sky executable
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		candidate := findCoreBinaryInDir(dir, name, runtime.GOOS)
		if candidate != "" {
			return candidate, nil
		}
	}

	// Fall back to PATH lookup
	return exec.LookPath(name)
}

func findCoreBinaryInDir(dir, name, goos string) string {
	if goos == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || (goos != "windows" && info.Mode().Perm()&0111 == 0) {
		return ""
	}
	return path
}

func flagExit(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	return 2
}

// parseInterspersed parses flags that may appear before, between, or after
// positional arguments (Go's flag package stops at the first positional).
// After it returns, fs.Args() holds the positional arguments in order.
func parseInterspersed(fs *flag.FlagSet, args []string) error {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		rest := fs.Args()
		consumed := len(args) - len(rest)
		if consumed > 0 && endsWithTerminator(fs, args[:consumed]) {
			// Explicit terminator: everything after it is positional.
			positional = append(positional, rest...)
			break
		}
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
	// Re-parse behind a terminator so fs.Args() reports the collected
	// positionals without re-interpreting any of them as flags.
	return fs.Parse(append([]string{"--"}, positional...))
}

// endsWithTerminator reports whether the last consumed argument is a real
// "--" terminator rather than the value of a preceding non-bool flag.
func endsWithTerminator(fs *flag.FlagSet, consumed []string) bool {
	for i := 0; i < len(consumed); i++ {
		a := consumed[i]
		if a == "--" {
			return i == len(consumed)-1
		}
		if len(a) < 2 || a[0] != '-' || strings.Contains(a, "=") {
			continue
		}
		name := strings.TrimLeft(a, "-")
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			continue
		}
		i++ // next argument is this flag's value, even if it is "--"
	}
	return false
}

func runPlugin(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		printPluginUsage(stdout)
		return 0
	}

	switch args[0] {
	case "run":
		return runPluginRun(args[1:], stdout, stderr)
	case "list":
		return runPluginList(args[1:], stdout, stderr)
	case "install":
		return runPluginInstall(args[1:], stdout, stderr)
	case "remove":
		return runPluginRemove(args[1:], stdout, stderr)
	case "inspect":
		return runPluginInspect(args[1:], stdout, stderr)
	case "search":
		return runPluginSearch(args[1:], stdout, stderr)
	case "marketplace":
		return runMarketplace(args[1:], stdout, stderr)
	case "init":
		return runPluginInit(args[1:], stdout, stderr)
	default:
		writef(stderr, "unknown plugin command %q\n", args[0])
		printPluginUsage(stderr)
		return 2
	}
}

// parseWASIPluginRunArgs stops at the plugin name, preserving all plugin args.
func parseWASIPluginRunArgs(args []string, stderr io.Writer) (plugins.WASICapabilities, []string, error) {
	fs := flag.NewFlagSet("plugin run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var caps plugins.WASICapabilities
	fs.StringVar(&caps.Workspace, "wasi-workspace", "", "trusted read-only directory mounted at /workspace")
	fs.StringVar(&caps.Config, "wasi-config", "", "trusted read-only directory mounted at /config")
	fs.BoolVar(&caps.Clock, "wasi-clock", false, "grant host clocks")
	fs.BoolVar(&caps.Random, "wasi-random", false, "grant host randomness")
	if err := fs.Parse(args); err != nil {
		return caps, nil, err
	}
	if fs.NArg() == 0 {
		return caps, nil, fmt.Errorf("plugin name required")
	}
	return caps, fs.Args(), nil
}

func runPluginRun(args []string, stdout, stderr io.Writer) int {
	caps, pluginArgs, err := parseWASIPluginRunArgs(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 2
	}
	return runInstalledPluginWithCapabilities(pluginArgs, caps, "", stdout, stderr)
}

func runPluginList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return flagExit(err)
	}
	if fs.NArg() != 0 {
		writeln(stderr, "usage: sky plugin list")
		return 2
	}
	store, err := plugins.DefaultStore()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	list, err := store.LoadPlugins()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	if len(list) == 0 {
		writeln(stdout, "no plugins installed")
		return 0
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].Name < list[j].Name
	})

	writer := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	writeln(writer, "NAME\tTYPE\tVERSION\tSOURCE\tDESCRIPTION")
	for _, plugin := range list {
		writef(writer, "%s\t%s\t%s\t%s\t%s\n", terminalCell(plugin.Name), plugin.EffectiveType(), terminalCell(plugin.Version), terminalCell(plugin.Source), terminalCell(plugin.Description))
	}
	_ = writer.Flush()
	return 0
}

// installMetadataTimeout is how long an install waits for the version and description
// of a local plugin. Tests change it.
var installMetadataTimeout = 2 * time.Second

func runPluginInstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("path", "", "path to local plugin binary")
	url := fs.String("url", "", "URL to download plugin binary")
	marketplace := fs.String("marketplace", "", "marketplace name (optional)")
	versionFlag := fs.String("version", "", "plugin version metadata")
	sha := fs.String("sha256", "", "expected sha256 for --url downloads")
	typeFlag := fs.String("type", "", "plugin type (exe|wasm)")
	if err := parseInterspersed(fs, args); err != nil {
		return flagExit(err)
	}

	if fs.NArg() != 1 {
		writeln(stderr, "usage: sky plugin install <name> [--path PATH | --url URL] [--marketplace NAME] [--type exe|wasm]")
		return 2
	}
	name := fs.Arg(0)

	// An unset variable in a script must not drop the checksum, or turn the
	// install of a given file into one from a marketplace, or from another one.
	empty := ""
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "path", "url", "sha256", "marketplace":
			if empty == "" && f.Value.String() == "" {
				empty = f.Name
			}
		}
	})
	if empty != "" {
		writef(stderr, "sky: --%s has an empty value\n", empty)
		return 2
	}

	if *path != "" && *url != "" {
		writeln(stderr, "sky: only one of --path or --url is allowed")
		return 2
	}
	if *sha != "" && *url == "" {
		writeln(stderr, "sky: --sha256 requires --url")
		return 2
	}
	if digest, err := hex.DecodeString(*sha); *sha != "" && (err != nil || len(digest) != sha256.Size) {
		writeln(stderr, "sky: --sha256 must be 64 hexadecimal digits")
		return 2
	}
	if *typeFlag != "" && *path == "" && *url == "" {
		writeln(stderr, "sky: --type requires --path or --url")
		return 2
	}

	store, err := plugins.DefaultStore()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	pluginType, err := plugins.ParsePluginType(*typeFlag)
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	if *typeFlag == "" {
		if *path != "" {
			pluginType = plugins.DetectPluginType(*path)
		}
		if *url != "" {
			pluginType = plugins.DetectPluginType(*url)
		}
	}

	// Handle the first signal, so that a cancelled install deletes its partial
	// file. A second signal ends the process as usual.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)
	var plugin plugins.Plugin
	if *path != "" {
		plugin, err = store.InstallFromPath(ctx, name, *path, *versionFlag, pluginType)
	} else if *url != "" {
		plugin, err = store.InstallFromURL(ctx, name, *url, *sha, *versionFlag, "", pluginType)
	} else {
		plugin, err = store.InstallFromMarketplace(ctx, name, *marketplace)
	}
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		writef(stderr, "sky: cancelled, %s was not installed\n", name)
		return exitInterrupted
	}
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	if *path != "" {
		metaCtx, cancel := context.WithTimeout(ctx, installMetadataTimeout)
		metadata, metaErr := (plugins.Runner{}).Metadata(metaCtx, plugin)
		if metaErr != nil && errors.Is(metaCtx.Err(), context.DeadlineExceeded) {
			writef(stderr, "sky: warning: %s did not report its version and description within %v; run \"sky plugin inspect %s\" to see them\n",
				terminalCell(name), installMetadataTimeout, terminalCell(name))
		}
		cancel()
		if metaErr == nil {
			version := plugin.Version
			if version == "" {
				version = metadata.Version
			}
			description := metadata.Summary
			if version != plugin.Version || description != plugin.Description {
				if updated, updateErr := store.UpdatePluginMetadata(plugin.Name, plugin.InstalledAt, version, description); updateErr == nil && updated {
					plugin.Version = version
					plugin.Description = description
				}
			}
		}
	}

	if plugin.Version != "" {
		writef(stdout, "installed %s (%s)\n", terminalCell(plugin.Name), terminalCell(plugin.Version))
	} else {
		writef(stdout, "installed %s\n", terminalCell(plugin.Name))
	}
	return 0
}

func runPluginRemove(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return flagExit(err)
	}
	if fs.NArg() != 1 {
		writeln(stderr, "usage: sky plugin remove <name>")
		return 2
	}

	store, err := plugins.DefaultStore()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	removed, err := store.RemovePlugin(fs.Arg(0))
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	writef(stdout, "removed %s\n", removed.Name)
	return 0
}

func runPluginInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	timeout := fs.Duration("timeout", 10*time.Second, "maximum metadata execution time")
	if err := parseInterspersed(fs, args); err != nil {
		return flagExit(err)
	}
	if fs.NArg() != 1 {
		writeln(stderr, "usage: sky plugin inspect <name> [--timeout DURATION]")
		return 2
	}

	if *timeout <= 0 {
		writeln(stderr, "sky: --timeout must be positive")
		return 2
	}
	store, err := plugins.DefaultStore()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	plugin, err := store.FindPlugin(fs.Arg(0))
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	if plugin == nil {
		writef(stderr, "sky: plugin %q not installed\n", fs.Arg(0))
		return 1
	}

	runner := plugins.Runner{}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	metadata, err := runner.Metadata(ctx, *plugin)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		writeln(stderr, "sky: plugin metadata timed out")
		return 1
	}
	if err != nil {
		writef(stderr, "sky: %s\n", terminalCell(err.Error()))
		return 1
	}

	// Only touch version/description, and only if the plugin was not
	// reinstalled or removed while its metadata was being collected.
	if _, err := store.UpdatePluginMetadata(plugin.Name, plugin.InstalledAt, metadata.Version, metadata.Summary); err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	payload, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	writeln(stdout, string(payload))
	return 0
}

func runPluginSearch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	marketplace := fs.String("marketplace", "", "marketplace name (optional)")
	if err := parseInterspersed(fs, args); err != nil {
		return flagExit(err)
	}
	if fs.NArg() != 1 {
		writeln(stderr, "usage: sky plugin search <query> [--marketplace NAME]")
		return 2
	}

	store, err := plugins.DefaultStore()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	results, err := store.SearchMarketplaces(context.Background(), fs.Arg(0), *marketplace)
	if err != nil {
		if len(results) == 0 {
			writef(stderr, "sky: %s\n", terminalCell(err.Error()))
			return 1
		}
		writef(stderr, "sky: warning: %s\n", terminalCell(err.Error()))
	}

	writer := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	writeln(writer, "NAME\tVERSION\tMARKETPLACE\tDESCRIPTION\tURL")
	for _, result := range results {
		writef(writer, "%s\t%s\t%s\t%s\t%s\n", terminalCell(result.Plugin.Name), terminalCell(result.Plugin.Version), terminalCell(result.Marketplace.Name), terminalCell(result.Plugin.Description), terminalCell(result.Plugin.URL))
	}
	_ = writer.Flush()
	return 0
}

// terminalCell keeps an untrusted marketplace field on a single display row
// and prevents terminal control sequences from reaching the output stream.
func terminalCell(value string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, value)
}

func runMarketplace(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		printMarketplaceUsage(stderr)
		return 0
	}

	switch args[0] {
	case "list":
		return runMarketplaceList(args[1:], stdout, stderr)
	case "add":
		return runMarketplaceAdd(args[1:], stdout, stderr)
	case "remove":
		return runMarketplaceRemove(args[1:], stdout, stderr)
	default:
		writef(stderr, "unknown marketplace command %q\n", args[0])
		printMarketplaceUsage(stderr)
		return 2
	}
}

func runMarketplaceList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return flagExit(err)
	}
	if fs.NArg() != 0 {
		writeln(stderr, "usage: sky plugin marketplace list")
		return 2
	}
	store, err := plugins.DefaultStore()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	list, err := store.LoadMarketplaces()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	if len(list) == 0 {
		writeln(stdout, "no marketplaces configured")
		return 0
	}

	writer := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	writeln(writer, "NAME\tURL\tADDED")
	for _, marketplace := range list {
		added := ""
		if !marketplace.AddedAt.IsZero() {
			added = marketplace.AddedAt.Format(time.RFC3339)
		}
		writef(writer, "%s\t%s\t%s\n", terminalCell(marketplace.Name), terminalCell(marketplace.URL), added)
	}
	_ = writer.Flush()
	return 0
}

func runMarketplaceAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marketplace add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return flagExit(err)
	}
	if fs.NArg() != 2 {
		writeln(stderr, "usage: sky plugin marketplace add <name> <url>")
		return 2
	}

	store, err := plugins.DefaultStore()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	marketplace := plugins.Marketplace{
		Name:    fs.Arg(0),
		URL:     fs.Arg(1),
		AddedAt: time.Now().UTC(),
	}
	if err := store.UpsertMarketplace(marketplace); err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	writef(stdout, "marketplace %s added\n", marketplace.Name)
	return 0
}

func runMarketplaceRemove(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marketplace remove", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := parseInterspersed(fs, args); err != nil {
		return flagExit(err)
	}
	if fs.NArg() != 1 {
		writeln(stderr, "usage: sky plugin marketplace remove <name>")
		return 2
	}

	store, err := plugins.DefaultStore()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	removed, err := store.RemoveMarketplace(fs.Arg(0))
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	writef(stdout, "marketplace %s removed\n", removed.Name)
	return 0
}

func runInstalledPlugin(args []string, stdout, stderr io.Writer) int {
	if plugins.ValidateName(args[0]) != nil {
		printUnknownCommandHelp(stderr, args[0])
		return 2
	}
	return runInstalledPluginWithCapabilities(args, plugins.WASICapabilities{}, "", stdout, stderr)
}

func runInstalledPluginWithCapabilities(args []string, caps plugins.WASICapabilities, missingCoreBinary string, stdout, stderr io.Writer) int {
	store, err := plugins.DefaultStore()
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}

	plugin, err := store.FindPlugin(args[0])
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	if plugin == nil {
		if missingCoreBinary != "" {
			if exe, err := os.Executable(); err == nil {
				writef(stderr, "sky: tool %q not found in %q or on PATH\n", missingCoreBinary, filepath.Dir(exe))
			} else {
				writef(stderr, "sky: tool %q not found beside sky or on PATH\n", missingCoreBinary)
			}
			return 1
		}
		printUnknownCommandHelp(stderr, args[0])
		return 2
	}
	if plugin.EffectiveType() != plugins.TypeWasm && (caps.Workspace != "" || caps.Config != "" || caps.Clock || caps.Random) {
		writeln(stderr, "sky: WASI capabilities require a WASM plugin")
		return 2
	}
	runner := plugins.Runner{WASI: caps}
	exitCode, err := runner.RunForeground(*plugin, args[1:], os.Stdin, stdout, stderr)
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	return exitCode
}

// printUnknownCommandHelp prints a helpful error message for unknown commands.
func printUnknownCommandHelp(w io.Writer, cmdName string) {
	writef(w, "sky: unknown command %q\n\n", cmdName)

	// Find similar core commands
	suggestions := findSimilarCommands(cmdName)
	if len(suggestions) > 0 {
		writeln(w, "Did you mean one of these?")
		for _, s := range suggestions {
			writef(w, "  sky %-8s %s\n", s.name, s.desc)
		}
		writeln(w)
	}

	if plugins.ValidateName(cmdName) == nil {
		writeln(w, "To install a plugin:")
		writef(w, "  sky plugin install %s\n", cmdName)
		writef(w, "  sky plugin search %s\n", cmdName)
	}
}

type commandSuggestion struct {
	name string
	desc string
}

// coreCommandDescriptions provides descriptions for suggestions.
var coreCommandDescriptions = map[string]string{
	"fmt":   "format Starlark files",
	"lint":  "find code that could be better",
	"check": "find code that will fail",
	"query": "query Starlark sources",
	"test":  "run Starlark tests",
	"doc":   "generate documentation",
	"repl":  "interactive REPL",
	"ls":    "language server (LSP)",
	"dap":   "debug adapter (DAP)",
	"cov":   "report test coverage",
	"ci":    "report test results for CI",
}

// findSimilarCommands finds core commands similar to the input.
func findSimilarCommands(input string) []commandSuggestion {
	suggestions := make([]commandSuggestion, 0, len(coreCommands))
	input = strings.ToLower(input)

	for cmd := range coreCommands {
		// Check for prefix match
		if strings.HasPrefix(cmd, input) || strings.HasPrefix(input, cmd) {
			suggestions = append(suggestions, commandSuggestion{
				name: cmd,
				desc: coreCommandDescriptions[cmd],
			})
			continue
		}
		// Check for Levenshtein distance <= 2
		if levenshtein(input, cmd) <= 2 {
			suggestions = append(suggestions, commandSuggestion{
				name: cmd,
				desc: coreCommandDescriptions[cmd],
			})
		}
	}

	// Sort by name
	sort.Slice(suggestions, func(i, j int) bool {
		return suggestions[i].name < suggestions[j].name
	})

	return suggestions
}

// levenshtein computes the Levenshtein distance between two strings.
func levenshtein(a, b string) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}

	if len(a) > len(b) {
		a, b = b, a
	}

	prev := make([]int, len(a)+1)
	curr := make([]int, len(a)+1)

	for i := range prev {
		prev[i] = i
	}

	for j := 1; j <= len(b); j++ {
		curr[0] = j
		for i := 1; i <= len(a); i++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[i] = min(
				prev[i]+1,      // deletion
				curr[i-1]+1,    // insertion
				prev[i-1]+cost, // substitution
			)
		}
		prev, curr = curr, prev
	}

	return prev[len(a)]
}

func isHelp(arg string) bool {
	return arg == "-h" || arg == "--help"
}

// Helper functions for writing output.
// Write errors are intentionally ignored because:
//  1. These functions write to stdout/stderr where there's no reasonable recovery
//     if the terminal/pipe is broken (EPIPE, etc.)
//  2. If we can't write error messages, we can't report the write failure either
//  3. The exit code still reflects the actual operation status
func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func writeln(w io.Writer, args ...any) {
	_, _ = fmt.Fprintln(w, args...)
}

func printUsage(w io.Writer) {
	writeln(w, "usage: sky <command> [args]")
	writeln(w)
	writeln(w, "try Sky:")
	writeln(w, "  sky repl -e '[x * x for x in range(5)]'")
	writeln(w, "  sky new hello")
	writeln(w, "  https://albertocavalcante.github.io/sky/getting-started/quick-start/")
	writeln(w)
	writeln(w, "starlark tools:")
	writeln(w, "  new          create a project with two tests")
	writeln(w, "  edit         preview a BUILD dependency removal (full bundle)")
	writeln(w, "  fmt          format Starlark files")
	writeln(w, "  lint         find code that could be better, and fix some of it")
	writeln(w, "  check        find code that will fail, without running it")
	writeln(w, "  query        query Starlark sources")
	writeln(w, "  test         run Starlark tests")
	writeln(w, "  doc          generate documentation")
	writeln(w, "  repl         interactive Starlark REPL")
	writeln(w, "  ls           language server (LSP)")
	writeln(w, "  dap          debug adapter (DAP)")
	writeln(w, "  cov          report test coverage")
	writeln(w, "  ci           report test results for CI")
	writeln(w)
	writeln(w, "management:")
	writeln(w, "  plugin       manage plugins")
	writeln(w, "  version      show version")
	writeln(w)
	writeln(w, "Run \"sky help <command>\" for examples and flags.")
	writeln(w, "Unknown commands are resolved to installed plugins.")
}

func printNewUsage(w io.Writer) {
	writeln(w, "Usage: sky new <name>")
	writeln(w, "Create a new directory here with hello.star and hello_test.star.")
	writeln(w, "Use letters, numbers, underscores and hyphens. Start with a letter or number.")
	writeln(w)
	writeln(w, "  sky new hello")
	writeln(w, "  cd ./hello")
	writeln(w, "  sky test")
	writeln(w)
	writeln(w, "To run an installed plugin named new, use sky plugin run new.")
}

// A single portable directory name keeps the printed cd command safe to paste.
func validProjectName(name string) bool {
	if !filepath.IsLocal(name) {
		return false
	}
	for i, c := range name {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			continue
		}
		if i == 0 || c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func runNew(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && isHelp(args[0]) {
		printNewUsage(stdout)
		return 0
	}
	if len(args) != 1 || !validProjectName(args[0]) {
		printNewUsage(stderr)
		return 2
	}
	name := args[0]
	// Refuse common conflicts before staging. Only the final exclusive rename
	// can decide whether the name is still available.
	if _, err := os.Lstat(name); err == nil {
		writef(stderr, "sky: %q already exists. Choose a new directory name.\n", name)
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	stage, err := os.MkdirTemp(".", ".sky-new-*")
	if err != nil {
		writef(stderr, "sky: %v\n", err)
		return 1
	}
	if err = writeProject(stage); err == nil {
		err = atomicdir.Publish(stage, name)
	}
	if err != nil {
		// Other writers may have added files. Never remove a directory tree
		// after losing the race to publish it.
		writef(stderr, "sky: could not create %q: %v\n", name, err)
		writef(stderr, "Check %s for staged files before retrying.\n", stage)
		return 1
	}
	writef(stdout, "Created %s/hello.star and %s/hello_test.star\n\n", name, name)
	writef(stdout, "  cd ./%s\n  sky test\n", name)
	return 0
}

func writeProject(name string) (err error) {
	dir, err := os.OpenRoot(name)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, dir.Close())
	}()
	// Pin both writes to the same directory and refuse a substituted symlink.
	info, err := dir.Stat(".")
	if err != nil {
		return err
	}
	entry, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(info, entry) {
		return errors.New("project directory changed")
	}
	for _, file := range []struct{ name, content string }{
		{"hello.star", `"""Greeting helpers."""

def greet(name):
    """Greet someone by name."""
    if not name:
        return "Hello, World!"
    return "Hello, " + name + "!"

print(greet("Sky"))
`},
		{"hello_test.star", `"""Tests for greet."""

load("hello.star", "greet")

def test_greet():
    assert.eq(greet("Sky"), "Hello, Sky!")

def test_greet_empty():
    assert.eq(greet(""), "Hello, World!")
`},
	} {
		f, err := dir.OpenFile(file.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, writeErr := f.WriteString(file.content)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

func runPluginInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	wasm := fs.Bool("wasm", false, "create a WASM plugin template")
	if err := parseInterspersed(fs, args); err != nil {
		return flagExit(err)
	}
	if fs.NArg() != 1 {
		writeln(stderr, "usage: sky plugin init <name> [--wasm]")
		writeln(stderr)
		writeln(stderr, "Creates a new plugin project with boilerplate code.")
		return 2
	}

	name := fs.Arg(0)

	// Validate plugin name
	if err := plugins.ValidateName(name); err != nil {
		writef(stderr, "sky: %v\n", err)
		writeln(stderr, "Plugin names must start with a letter and contain only lowercase letters, digits, and hyphens.")
		return 1
	}

	// Check if directory already exists
	if _, err := os.Stat(name); err == nil {
		writef(stderr, "sky: directory %q already exists\n", name)
		return 1
	}

	// Create directory
	if err := os.MkdirAll(name, 0755); err != nil {
		writef(stderr, "sky: failed to create directory: %v\n", err)
		return 1
	}

	// Write files
	if err := writePluginTemplate(name, *wasm); err != nil {
		writef(stderr, "sky: failed to create plugin files: %v\n", err)
		// Clean up on failure
		_ = os.RemoveAll(name)
		return 1
	}

	writef(stdout, "Created plugin %q\n\n", name)
	writeln(stdout, "Next steps:")
	writef(stdout, "  cd %s\n", name)
	if *wasm {
		writeln(stdout, "  GOOS=wasip1 GOARCH=wasm go build -o plugin.wasm")
		writef(stdout, "  sky plugin install --path ./plugin.wasm %s\n", name)
	} else {
		writeln(stdout, "  go build -o plugin")
		writef(stdout, "  sky plugin install --path ./plugin %s\n", name)
	}
	writef(stdout, "  sky plugin run %s\n", name)

	return 0
}

func writePluginTemplate(name string, wasm bool) error {
	var mainGo string

	if wasm {
		// WASM-specific template
		mainGo = fmt.Sprintf(`//go:build wasip1

// Package main implements a WASM Sky plugin.
//
// WASM plugins run in a sandboxed environment with limited capabilities:
//   - No filesystem access by default (opt-in read-only mounts via
//     sky plugin run --wasi-workspace and --wasi-config)
//   - No network access
//   - Limited memory (%d MiB cap)
//
// Build with:
//
//	GOOS=wasip1 GOARCH=wasm go build -o plugin.wasm
//
// Or with TinyGo for smaller binaries:
//
//	tinygo build -o plugin.wasm -target=wasip1 .
package main

import (
	"encoding/json"
	"fmt"
	"os"
)

const (
	pluginName    = %q
	pluginVersion = "0.1.0"
	pluginSummary = "A Sky WASM plugin"
)

func main() {
	// Verify we're running as a Sky plugin
	if os.Getenv("SKY_PLUGIN") != "1" {
		fmt.Fprintf(os.Stderr, "This is a Sky plugin. Run it with sky plugin run %%s\n", pluginName)
		os.Exit(1)
	}

	// Handle metadata request from sky
	if os.Getenv("SKY_PLUGIN_MODE") == "metadata" {
		json.NewEncoder(os.Stdout).Encode(map[string]any{
			"api_version": 1,
			"name":        pluginName,
			"version":     pluginVersion,
			"summary":     pluginSummary,
			"commands": []map[string]string{
				{"name": pluginName, "summary": pluginSummary},
			},
		})
		return
	}

	// Run the plugin
	run()
}

func run() {
	args := os.Args[1:]

	// Simple argument parsing (no flag package for TinyGo compatibility)
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			printHelp()
			return
		case "-v", "--version":
			fmt.Printf("%%s %%s\n", pluginName, pluginVersion)
			return
		}
	}

	// Your plugin logic here
	fmt.Println("Hello from WASM plugin:", pluginName)

	// Access workspace info via environment variables
	if root := os.Getenv("SKY_WORKSPACE_ROOT"); root != "" {
		fmt.Println("Workspace:", root)
	}

	// Note: WASM plugins have no filesystem access unless mounted read-only
	// with sky plugin run --wasi-workspace or --wasi-config.
	fmt.Println("(Running in WASM sandbox)")
}

func printHelp() {
	fmt.Printf("Usage: %%s [options]\n\n", pluginName)
	fmt.Println("A Sky WASM plugin.")
	fmt.Println()
	fmt.Println("Options:")
	fmt.Println("  -h, --help      Show this help message")
	fmt.Println("  -v, --version   Show version")
	fmt.Println()
	fmt.Println("Environment Variables (set by Sky):")
	fmt.Println("  SKY_WORKSPACE_ROOT  Workspace root directory")
	fmt.Println("  SKY_CONFIG_DIR      Sky configuration directory")
	fmt.Println("  SKY_OUTPUT_FORMAT   Preferred output format (text/json)")
}
`, plugins.MaxWasmMemoryMiB, name)
	} else {
		// Native template
		mainGo = fmt.Sprintf(`package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
)

const (
	pluginName    = %q
	pluginVersion = "0.1.0"
	pluginSummary = "A Sky plugin"
)

func main() {
	// Verify we're running as a Sky plugin
	if os.Getenv("SKY_PLUGIN") != "1" {
		fmt.Fprintf(os.Stderr, "This is a Sky plugin. Run it with sky plugin run %%s\n", pluginName)
		os.Exit(1)
	}

	// Handle metadata request from sky
	if os.Getenv("SKY_PLUGIN_MODE") == "metadata" {
		json.NewEncoder(os.Stdout).Encode(map[string]any{
			"api_version": 1,
			"name":        pluginName,
			"version":     pluginVersion,
			"summary":     pluginSummary,
			"commands": []map[string]string{
				{"name": pluginName, "summary": pluginSummary},
			},
		})
		return
	}

	// Run the plugin
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet(pluginName, flag.ContinueOnError)
	showVersion := fs.Bool("version", false, "show version")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if *showVersion {
		fmt.Printf("%%s %%s\n", pluginName, pluginVersion)
		return 0
	}

	// Your plugin logic here
	fmt.Println("Hello from", pluginName)

	// Access workspace info via environment variables
	if root := os.Getenv("SKY_WORKSPACE_ROOT"); root != "" {
		fmt.Println("Workspace:", root)
	}

	return 0
}
`, name)
	}

	if err := os.WriteFile(filepath.Join(name, "main.go"), []byte(mainGo), 0644); err != nil {
		return err
	}

	// Write go.mod
	goMod := fmt.Sprintf(`module %s

go 1.21
`, name)

	if err := os.WriteFile(filepath.Join(name, "go.mod"), []byte(goMod), 0644); err != nil {
		return err
	}

	// Write README.md
	var readme string
	if wasm {
		readme = fmt.Sprintf(`# %s

A Sky WASM plugin.

## Build

### With Go (larger binary, full compatibility)

`+"```bash\nGOOS=wasip1 GOARCH=wasm go build -o plugin.wasm\n```"+`

### With TinyGo (smaller binary)

`+"```bash\ntinygo build -o plugin.wasm -target=wasip1 .\n```"+`

## Install

`+"```bash\nsky plugin install --path ./plugin.wasm %s\n```"+`

## Usage

`+"```bash\nsky plugin run %s\n```"+`

## WASI Limitations

WASM plugins run in a sandboxed environment:

- **Opt-in read-only filesystem access** - No filesystem access by default; pass `+"`--wasi-workspace`"+` or `+"`--wasi-config`"+` to `+"`sky plugin run`"+` to mount directories read-only
- **No network access** - All I/O through stdin/stdout
- **Limited memory** - %d MiB cap

For write access or filesystem-heavy operations, consider a native plugin.

## Environment Variables

These are set by Sky when running your plugin:

| Variable | Description |
|----------|-------------|
| `+"`SKY_PLUGIN`"+` | Always "1" when running as a plugin |
| `+"`SKY_PLUGIN_MODE`"+` | "exec" or "metadata" |
| `+"`SKY_PLUGIN_NAME`"+` | The plugin's registered name |
| `+"`SKY_WORKSPACE_ROOT`"+` | Workspace root directory |
| `+"`SKY_CONFIG_DIR`"+` | Sky configuration directory |
| `+"`SKY_OUTPUT_FORMAT`"+` | "text" or "json" |
`, name, name, name, plugins.MaxWasmMemoryMiB)
	} else {
		readme = fmt.Sprintf(`# %s

A Sky plugin.

## Build

`+"```bash\ngo build -o plugin\n```"+`

## Install

`+"```bash\nsky plugin install --path ./plugin %s\n```"+`

## Usage

`+"```bash\nsky plugin run %s\n```"+`

## Environment Variables

These are set by Sky when running your plugin:

| Variable | Description |
|----------|-------------|
| `+"`SKY_PLUGIN`"+` | Always "1" when running as a plugin |
| `+"`SKY_PLUGIN_MODE`"+` | "exec" or "metadata" |
| `+"`SKY_PLUGIN_NAME`"+` | The plugin's registered name |
| `+"`SKY_WORKSPACE_ROOT`"+` | Workspace root directory |
| `+"`SKY_CONFIG_DIR`"+` | Sky configuration directory |
| `+"`SKY_OUTPUT_FORMAT`"+` | "text" or "json" |
`, name, name, name)
	}

	if err := os.WriteFile(filepath.Join(name, "README.md"), []byte(readme), 0644); err != nil {
		return err
	}

	return nil
}

func printPluginUsage(w io.Writer) {
	writeln(w, "usage: sky plugin <command> [args]")
	writeln(w)
	writeln(w, "commands:")
	writeln(w, "  run [WASI flags] <name>  run a plugin with explicit WASI grants")
	writeln(w, "  init <name>              create a new plugin project")
	writeln(w, "  list                     list installed plugins")
	writeln(w, "  install <name>           install a plugin")
	writeln(w, "  inspect <name>           inspect plugin metadata")
	writeln(w, "  remove <name>            remove a plugin")
	writeln(w, "  search <query>           search marketplaces")
	writeln(w, "  marketplace <command>    manage marketplaces")
}

func printMarketplaceUsage(w io.Writer) {
	writeln(w, "usage: sky plugin marketplace <command> [args]")
	writeln(w)
	writeln(w, "commands:")
	writeln(w, "  list                     list marketplaces")
	writeln(w, "  add <name> <url>          add or update a marketplace")
	writeln(w, "  remove <name>             remove a marketplace")
}
