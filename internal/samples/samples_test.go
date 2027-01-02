// Package samples runs the tools on small invented projects and compares what they
// print with recorded output, so that a change on real files shows in the diff of a PR.
// Record again with `just record-samples`.
//
// A recorded output says what Sky does, not that it is right.
package samples

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/cmd/skycheck"
	"github.com/albertocavalcante/sky/internal/cmd/skydoc"
	"github.com/albertocavalcante/sky/internal/cmd/skyfmt"
	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/cmd/skyquery"
	"github.com/albertocavalcante/sky/internal/diffutil"
	"github.com/albertocavalcante/sky/internal/lsp"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

var record = flag.Bool("record", false, "write the output of the tools to testdata/expected")

// tree has the content of files by their path with slashes.
type tree map[string]string

var workspaces = []string{"bazel", "buck2", "mixed", "tilt", "copybara", "starlark"}

func TestSamples(t *testing.T) {
	if *record && os.Getenv("CI") != "" {
		t.Fatal("CI compares, it does not record")
	}
	for _, name := range workspaces {
		t.Run(name, func(t *testing.T) {
			version := buildtoolsVersion(t)
			project := read(t, filepath.Join("testdata", "workspaces", name))
			expected, err := filepath.Abs(filepath.Join("testdata", "expected", name))
			if err != nil {
				t.Fatal(err)
			}
			got := run(t, name, project, version)
			if *record {
				if err := os.RemoveAll(expected); err != nil {
					t.Fatal(err)
				}
				write(t, expected, got, ".txt")
				return
			}
			compare(t, read(t, expected), got)
		})
	}
}

// run returns the output of the tools for a project.
func run(t *testing.T, workspace string, project tree, version string) tree {
	t.Helper()
	dir := isolated(t)
	write(t, dir, project, "")
	t.Chdir(dir)
	got := tree{
		"skycheck": command(dir, project, "skycheck", skycheck.RunWithIO, "."),
		"skylint":  command(dir, project, "skylint", skylint.RunWithIO, "."),
		"skyquery": command(dir, project, "skyquery", skyquery.RunWithIO, "--keep_going", "defs(.)") + "\n" +
			command(dir, project, "skyquery", skyquery.RunWithIO, "--keep_going", "loads(.)"),
		"skyls.json": runLSP(t, dir, workspace, project),
		"skyfmt":     command(dir, project, "skyfmt", skyfmt.RunWithIO, "-w", "."),
	}
	for _, name := range slices.Sorted(maps.Keys(project)) {
		if isDocSource(name, project[name]) {
			got["skydoc/"+name] = command(dir, project, "skydoc", skydoc.RunWithIO, name)
		}
	}
	formatted := read(t, dir)
	command(dir, project, "skyfmt", skyfmt.RunWithIO, "-w", ".")
	if !maps.Equal(formatted, read(t, dir)) {
		t.Error("a second run of skyfmt changes files again")
	}
	checkNotSkipped(t, dir, project, formatted)

	refused := "buildtools " + version + "\n"
	for _, name := range slices.Sorted(maps.Keys(project)) {
		if isConfig(name) {
			continue
		}
		got["skyfmt/"+name] = formatted[name]
		// As buildifier does it for a file, without its warnings.
		file, err := build.Parse(name, []byte(project[name]))
		if err != nil {
			refused += err.Error() + "\n"
		} else if out := string(build.Format(file)); out != formatted[name] {
			got["buildifier/"+name] = out
		}
	}
	got["buildifier"] = refused
	return got
}

// Reports in SARIF are shared, so no message in them may tell where the project is.
func TestReportsDoNotTellThePath(t *testing.T) {
	for _, name := range workspaces {
		project := read(t, filepath.Join("testdata", "workspaces", name))
		dir := isolated(t)
		write(t, dir, project, "")
		unique := filepath.Base(filepath.Dir(dir))
		for tool, run := range map[string]tool{"skycheck": skycheck.RunWithIO, "skylint": skylint.RunWithIO} {
			reports := 0
			for file := range project { // one by one, because a file that does not parse prevents a report
				var out bytes.Buffer
				args := []string{"--format=sarif", "--sarif-root=" + dir, filepath.Join(dir, filepath.FromSlash(file))}
				run(context.Background(), args, strings.NewReader(""), &out, io.Discard)
				reports += min(out.Len(), 1)
				for line := range strings.Lines(out.String()) {
					if strings.Contains(line, unique) {
						t.Errorf("%s %s/%s: %s", tool, name, file, line)
					}
				}
			}
			if reports < 2 {
				t.Errorf("%s: %d reports for %s", tool, reports, name)
			}
		}
	}
}

// isolated returns an empty directory where the tools read no setting from outside.
func isolated(t *testing.T) string {
	t.Helper()
	t.Setenv(skyconfig.EnvConfig, "") // the only variable that these tools read
	dir := t.TempDir()
	// The search for sky.toml, config.sky and .buckconfig ends at a Git work tree.
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The one for .skylint.json does not.
	if above, err := linter.FindConfigFile(dir); err != nil || above != "" {
		t.Fatalf("a lint config above the temporary directory would change the output: %s %v", above, err)
	}
	return dir
}

// checkNotSkipped finds the files that skyfmt leaves out without a word, which the
// recorded output does not show for a clean file: it adds blank lines to every file,
// and skyfmt has to remove them or name the file.
func checkNotSkipped(t *testing.T, dir string, project, formatted tree) {
	t.Helper()
	untidy := tree{}
	for name, content := range formatted {
		if !isConfig(name) {
			untidy[name] = content + "\n\n"
		}
	}
	write(t, dir, untidy, "")
	text := command(dir, project, "skyfmt", skyfmt.RunWithIO, "-w", ".")
	now := read(t, dir)
	for name := range untidy {
		if now[name] != formatted[name] && !strings.Contains(text, "skyfmt: "+name+":") {
			t.Errorf("skyfmt skips %s without a message", name)
		}
	}
}

func isConfig(name string) bool {
	return path.Base(name) == ".buckconfig" || path.Base(name) == "sky.toml" || strings.HasSuffix(name, ".pyi")
}

func isDocSource(name, content string) bool {
	if isConfig(name) || strings.Contains(path.Base(name), "broken") {
		return false
	}
	return strings.Contains(content, "\ndef ") || strings.HasPrefix(content, "def ")
}

type lspProbe struct {
	file       string
	symbol     string // identifier to hover and jump-to-definition
	rename     string // local/private identifier to rename
	completion string // prefix to complete (cursor right after prefix)
}

var workspaceLSPProbes = map[string]lspProbe{
	"bazel":    {file: "menu/menu.bzl", symbol: "_total", rename: "count", completion: "len"},
	"buck2":    {file: "lib/moon.bzl", symbol: "DAYS", rename: "index", completion: "len"},
	"mixed":    {file: "app/beam.bzl", symbol: "beam_sources", rename: "sources", completion: "len"},
	"tilt":     {file: "Tiltfile", symbol: "service_name", rename: "_image", completion: "docker_"},
	"copybara": {file: "copy.bara.sky", symbol: "default_author", rename: "_author", completion: "new_"},
	"starlark": {file: "pricing.star", symbol: "discount", rename: "total", completion: "len"},
}

func runLSP(t *testing.T, dir, workspace string, project tree) string {
	t.Helper()
	probe, ok := workspaceLSPProbes[workspace]
	if !ok {
		t.Fatalf("missing LSP probe for workspace %q", workspace)
	}
	content, ok := project[probe.file]
	if !ok {
		t.Fatalf("workspace %q missing probe file %q", workspace, probe.file)
	}
	rootURI := (&url.URL{Scheme: "file", Path: filepath.ToSlash(dir)}).String()
	docURI := rootURI + "/" + probe.file

	srv := lsp.NewServerWithDialectAndLogger(nil, nil, dialects.NewProvider(), log.New(io.Discard, "", 0))
	ctx := context.Background()
	call := func(method string, params any) any {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("%s marshal: %v", method, err)
		}
		res, err := srv.Handle(ctx, &lsp.Request{Method: method, Params: raw})
		if err != nil {
			t.Fatalf("%s(%s): %v", workspace, method, err)
		}
		return res
	}
	notify := func(method string, params any) {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("%s marshal: %v", method, err)
		}
		if _, err := srv.Handle(ctx, &lsp.Request{Method: method, Params: raw}); err != nil {
			t.Fatalf("%s(%s): %v", workspace, method, err)
		}
	}

	call("initialize", map[string]any{
		"workspaceFolders": []map[string]any{{"uri": rootURI, "name": workspace}},
	})
	notify("initialized", map[string]any{})
	notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        docURI,
			"languageId": "starlark",
			"version":    1,
			"text":       content,
		},
	})

	line, col := findIdentifier(t, content, probe.symbol)
	pos := map[string]any{"line": line, "character": col}
	renameLine, renameCol := findIdentifier(t, content, probe.rename)
	renamePos := map[string]any{"line": renameLine, "character": renameCol}
	td := map[string]any{"uri": docURI}

	symbolsRes := call("textDocument/documentSymbol", map[string]any{"textDocument": td})
	linksRes := call("textDocument/documentLink", map[string]any{"textDocument": td})
	hoverRes := call("textDocument/hover", map[string]any{"textDocument": td, "position": pos})
	defRes := call("textDocument/definition", map[string]any{"textDocument": td, "position": pos})
	renameRes := call("textDocument/rename", map[string]any{
		"textDocument": td,
		"position":     renamePos,
		"newName":      probe.rename + "_renamed",
	})

	// Request completion at the end of a fresh line containing probe.completion.
	compContent := content + "\n" + probe.completion
	compLine := uint32(strings.Count(content, "\n") + 1)
	compCol := uint32(len(probe.completion))
	notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": docURI, "version": 2},
		"contentChanges": []map[string]any{{"text": compContent}},
	})
	compRes := call("textDocument/completion", map[string]any{
		"textDocument": td,
		"position":     map[string]any{"line": compLine, "character": compCol},
	})
	var compLabels []string
	if list, ok := compRes.(*protocol.CompletionList); ok && list != nil {
		for _, item := range list.Items {
			if strings.HasPrefix(item.Label, probe.completion) {
				compLabels = append(compLabels, item.Label)
			}
		}
		slices.Sort(compLabels)
	}

	out := map[string]any{
		"file":       probe.file,
		"symbol":     probe.symbol,
		"rename_sym": probe.rename,
		"symbols":    symbolsRes,
		"links":      linksRes,
		"hover":      hoverRes,
		"definition": defRes,
		"completion": compLabels,
		"rename":     renameRes,
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(raw), rootURI, "file:///workspace")
	text = strings.ReplaceAll(text, filepath.ToSlash(dir), "/workspace")
	return text + "\n"
}

func findIdentifier(t *testing.T, content, ident string) (uint32, uint32) {
	t.Helper()
	isIdent := func(b byte) bool {
		return b == '_' || ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z') || ('0' <= b && b <= '9')
	}
	lines := strings.Split(content, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "\"\"\"") {
			continue
		}
		for pos := len(line); pos >= 0; {
			idx := strings.LastIndex(line[:pos], ident)
			if idx < 0 {
				break
			}
			beforeOK := idx == 0 || !isIdent(line[idx-1])
			afterIdx := idx + len(ident)
			afterOK := afterIdx == len(line) || !isIdent(line[afterIdx])
			if beforeOK && afterOK {
				return uint32(i), uint32(idx)
			}
			pos = idx
		}
	}
	t.Fatalf("identifier %q not found in content:\n%s", ident, content)
	return 0, 0
}

type tool func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int

// command returns what a user sees in the terminal, with slashes in the paths
// and temporary workspace prefixes stripped so output is machine-independent.
func command(dir string, project tree, name string, run tool, args ...string) string {
	var out bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(""), &out, &out)
	text := out.String()
	// Strip temp workspace root (both native and slash forms) before normalizing
	// relative file paths.
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
		text = strings.ReplaceAll(text, resolved+string(filepath.Separator), "")
		text = strings.ReplaceAll(text, filepath.ToSlash(resolved)+"/", "")
	}
	text = strings.ReplaceAll(text, dir+string(filepath.Separator), "")
	text = strings.ReplaceAll(text, filepath.ToSlash(dir)+"/", "")
	longestFirst := func(a, b string) int { return cmp.Compare(len(b), len(a)) }
	for _, file := range slices.SortedFunc(maps.Keys(project), longestFirst) {
		text = strings.ReplaceAll(text, filepath.FromSlash(file), file)
	}
	return fmt.Sprintf("$ %s %s\n%s[exit code %d]\n", name, strings.Join(args, " "), text, code)
}

func compare(t *testing.T, want, got tree) {
	t.Helper()
	all := maps.Clone(want)
	maps.Copy(all, got)
	for _, name := range slices.Sorted(maps.Keys(all)) {
		_, recorded := want[name]
		_, printed := got[name]
		if recorded != printed || want[name] != got[name] {
			t.Errorf("%s changed:\n%s", name, diffutil.Unified("recorded/"+name, "now/"+name, []byte(want[name]), []byte(got[name])))
		}
	}
	if t.Failed() {
		t.Log("If every change is right, run `just record-samples` and explain each kind of change in the PR.")
	}
}

// read returns the files below dir without the suffix ".txt". The samples have it
// so that Bazel, Gazelle and Sky itself do not take them for files of this repository.
func read(t *testing.T, dir string) tree {
	t.Helper()
	files := tree{}
	err := filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Stat(file) // Bazel links to the files
		if err != nil || info.IsDir() {
			return err
		}
		content, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(dir, file)
		files[strings.TrimSuffix(filepath.ToSlash(name), ".txt")] = string(content)
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return files
}

func write(t *testing.T, dir string, files tree, suffix string) {
	t.Helper()
	for name, content := range files {
		file := filepath.Join(dir, filepath.FromSlash(name)+suffix)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func buildtoolsVersion(t *testing.T) string {
	t.Helper()
	mod, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`github\.com/bazel-contrib/buildtools/v10 (\S+)`).FindSubmatch(mod)
	if match == nil {
		t.Fatal("go.mod does not name buildtools")
	}
	return string(match[1])
}
