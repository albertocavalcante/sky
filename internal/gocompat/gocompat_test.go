// Package gocompat checks that Sky's tools handle every program that starlark-go
// accepts, and that skycheck reports the ones that it rejects. The programs are
// starlark-go's own test files, read from the module that go.mod selects, and
// the small ones in cases_test.go.
//
// known_test.go lists the failures that remain. The test fails on a failure
// that is not listed and on a listed failure that no longer happens.
package gocompat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	sjson "go.starlark.net/lib/json"
	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/cmd/skycheck"
	"github.com/albertocavalcante/sky/internal/cmd/skydoc"
	"github.com/albertocavalcante/sky/internal/cmd/skyfmt"
	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/cmd/skyquery"
	"github.com/albertocavalcante/sky/internal/cmd/skyrepl"
	"github.com/albertocavalcante/sky/internal/cmd/skytest"
	"github.com/albertocavalcante/sky/internal/lsp"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
)

// program is one accepted file with the options that it needs and the names that
// its host must supply.
type program struct {
	id, src   string
	options   syntax.FileOptions
	undefined []string
}

var optionSets = func() []syntax.FileOptions {
	masks := make([]int, 64)
	for i := range masks {
		masks[i] = i
	}
	slices.SortStableFunc(masks, func(a, b int) int { return bits.OnesCount(uint(a)) - bits.OnesCount(uint(b)) })
	sets := make([]syntax.FileOptions, len(masks))
	for i, m := range masks {
		sets[i] = syntax.FileOptions{
			Set: m&1 != 0, While: m&2 != 0, TopLevelControl: m&4 != 0,
			GlobalReassign: m&8 != 0, Recursion: m&16 != 0, LoadBindsGlobally: m&32 != 0,
		}
	}
	return sets
}()

// accepted reports whether starlark-go takes src under some options.
func accepted(id, src string) (program, bool) {
	for _, o := range optionSets {
		f, err := o.Parse("x.star", src, 0)
		if err != nil {
			continue
		}
		undefined, err := undefinedNames(resolve.File(f, func(string) bool { return false }, starlark.Universe.Has))
		if err == nil {
			return program{id, src, o, undefined}, true
		}
	}
	return program{id: id, src: src}, false
}

// undefinedNames returns the unbound names, or the first error of another kind.
func undefinedNames(err error) ([]string, error) {
	var list resolve.ErrorList
	if !errors.As(err, &list) {
		return nil, err
	}
	var names []string
	for _, e := range list {
		rest, ok := strings.CutPrefix(e.Msg, "undefined: ")
		if !ok {
			return nil, e
		}
		names = append(names, strings.Fields(rest)[0])
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// starlarkGoDir finds the source of the starlark-go module that Sky builds with.
func starlarkGoDir(t *testing.T) string {
	t.Helper()
	if files := strings.Fields(os.Getenv("STARLARK_GO_FILES")); len(files) > 0 { // set by Bazel
		return filepath.Join(os.Getenv("TEST_SRCDIR"), filepath.Dir(files[0]), "..", "..")
	}
	out, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Dir}}", "go.starlark.net").Output()
	if err != nil {
		t.Fatalf("finding starlark-go: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// programs returns what starlark-go accepts, and what it rejects under all options.
func programs(t *testing.T) (all, rejected []program) {
	t.Helper()
	dir := starlarkGoDir(t)
	for _, pkg := range []string{"resolve", "starlark", "starlarkstruct", "syntax"} {
		files, err := filepath.Glob(filepath.Join(dir, pkg, "testdata", "*.star"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no test files for %s in %s (%v)", pkg, dir, err)
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			name := pkg + "_" + strings.TrimSuffix(filepath.Base(file), ".star")
			// The files hold several programs, separated like this.
			for i, src := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n---\n") {
				if p, ok := accepted(fmt.Sprintf("%s_%d", name, i), src); ok {
					all = append(all, p)
				} else {
					rejected = append(rejected, p)
				}
			}
		}
	}
	// Guards against a change upstream that makes the loop above find nothing.
	if len(all) < 130 {
		t.Errorf("only %d accepted programs in starlark-go's test files", len(all))
	}
	for _, id := range slices.Sorted(maps.Keys(cases)) {
		p, ok := accepted(id, cases[id])
		if !ok {
			t.Errorf("starlark-go rejects case %s", id)
			continue
		}
		all = append(all, p)
	}
	return all, rejected
}

type command func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int

func run(t *testing.T, cmd command, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	code = cmd(t.Context(), args, strings.NewReader(""), &out, &errs)
	return code, out.String(), errs.String()
}

// TestToolsHandleWhatStarlarkGoAccepts runs each program through each tool the
// way a user can. Only skyfmt gets an option that a host may choose, while, from a
// dialect file. The other tools run without options; that is left of #456.
//
// Every check looks for something that the tool must print, so that a tool
// which does nothing fails. Where the program itself gives a tool nothing to
// print, a second run adds a line or a function named planted at the end.
func TestToolsHandleWhatStarlarkGoAccepts(t *testing.T) {
	got := &failures{messages: map[string][]string{}}
	all, rejected := programs(t)
	t.Run("programs", func(t *testing.T) {
		for _, p := range all {
			t.Run(p.id, func(t *testing.T) {
				t.Parallel()
				c := check{t: t, program: p, dir: t.TempDir(), got: got}
				c.skycheck()
				c.skyfmt("skyfmt")
				c.skyfmt("skyfmt-cst", "-engine=cst")
				c.skylint()
				for _, src := range []string{p.src, p.src + "\ndef test_planted():\n    pass\n"} {
					c.skydoc(src)
					c.skyquery(src)
					c.outline(src)
				}
				c.skytest() // writes more files, which skyquery would read
			})
		}
		for _, p := range rejected {
			t.Run(p.id, func(t *testing.T) {
				t.Parallel()
				c := check{t: t, program: p, dir: t.TempDir(), got: got}
				if _, out, _ := run(t, skycheck.RunWithIO, "--quiet", c.write("x.star", p.src)); !strings.Contains(out, "error:") {
					c.fail("skycheck", "no error, but starlark-go rejects the program")
				}
			})
		}
	})
	// The REPL takes expressions, not files.
	for name, e := range map[string]struct{ expr, value string }{
		"set": {"set([1])", "set([1])"}, "bytes": {`b"a"`, `b"a"`}, "float": {"1.e3", "1000.0"},
	} {
		if _, out, errs := run(t, skyrepl.RunWithIO, "-e", e.expr); strings.TrimSpace(out) != e.value {
			got.add("skyrepl", name, fmt.Sprintf("%s gives %q %s", e.expr, out, errs))
		}
	}
	compare(t, got.messages)
}

// failures collects messages by "tool program".
type failures struct {
	mu       sync.Mutex
	messages map[string][]string
}

func (f *failures) add(tool, id, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := tool + " " + id
	message = strings.Join(strings.Fields(message), " ")
	if !slices.Contains(f.messages[key], message) {
		f.messages[key] = append(f.messages[key], message)
	}
}

// compare reports what is new and what is listed but fixed. A listed failure
// covers only the messages that match its pattern.
func compare(t *testing.T, got map[string][]string) {
	t.Helper()
	fixed := map[string]string{} // "tool program: text" to cause
	for _, k := range known {
		for tool, ids := range k.programs {
			for id := range strings.FieldsSeq(ids) {
				key, unlisted := tool+" "+id, []string(nil)
				for _, message := range got[key] {
					if !regexp.MustCompile(k.message).MatchString(message) {
						unlisted = append(unlisted, message)
					}
				}
				if len(unlisted) == len(got[key]) {
					fixed[key+": "+k.message] = fmt.Sprintf("%s (#%d)", k.cause, k.issue)
				}
				got[key] = unlisted
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(got)) {
		for _, message := range got[key] {
			t.Errorf("new failure: %s: %.300s", key, message)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(fixed)) {
		t.Errorf("fixed, remove it from known_test.go: %s: %s", key, fixed[key])
	}
}

// check runs the tools on one program.
type check struct {
	program

	t   *testing.T
	dir string
	got *failures
}

func (c check) fail(tool, format string, args ...any) {
	c.got.add(tool, c.id, strings.ReplaceAll(fmt.Sprintf(format, args...), c.dir, ""))
}

var position = regexp.MustCompile(`x\.star:(\d+):\d+`)

// withLine adds the source line of the first position in a message, so that the
// list of known failures can name what is on it.
func (c check) withLine(message string) string {
	m := position.FindStringSubmatch(message)
	if m == nil {
		return message
	}
	line, _ := strconv.Atoi(m[1])
	if strings.Contains(message, "unexpected indentation") {
		line++ // the parser is still at the end of the line before
	}
	lines := strings.Split(c.src, "\n")
	if line > len(lines) {
		return message
	}
	return fmt.Sprintf("in line %q: %s", lines[line-1], message)
}

func (c check) write(name, content string) string {
	c.t.Helper()
	file := filepath.Join(c.dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		c.t.Fatal(err)
	}
	return file
}

func (c check) skycheck() {
	names := "--predeclared=" + strings.Join(append(c.undefined, "zz"), ",")
	_, out, errs := run(c.t, skycheck.RunWithIO, "--json", names, c.write("x.star", c.src))
	var report struct {
		Diagnostics []struct {
			Severity, Code, Message string
			Line, Column            int
		}
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		c.fail("skycheck", "%v: %s", err, errs)
		return
	}
	var warnings []finding
	hasErrors := false
	for _, d := range report.Diagnostics {
		if d.Severity == "error" {
			hasErrors = true
			c.fail("skycheck", "%d:%d: error: %s", d.Line, d.Column, d.Message)
		} else {
			warnings = append(warnings, finding{d.Code, d.Message, d.Line, d.Column})
		}
	}
	c.sameFindings("skycheck", warnings)
	if hasErrors {
		return
	}
	_, out, _ = run(c.t, skycheck.RunWithIO, "--quiet", names, c.write("x.star", c.src+"\nplanted\n"))
	if !strings.Contains(out, "undefined: planted") || strings.Count(out, "error:") != 1 {
		c.fail("skycheck", "want one error, about planted: %s", out)
	}
}

func (c check) skyfmt(tool string, flags ...string) {
	isDefault := len(flags) == 0
	if c.options.While { // an extension, which a host must allow
		flags = append(slices.Clone(flags), "--dialect="+c.write("host.pyi", "dialect(name = \"host\", syntax = [\"while\"])\n"))
	}
	format := func(src string) (string, bool) {
		code, out, errs := run(c.t, skyfmt.RunWithIO, append(slices.Clone(flags), c.write("x.star", src))...)
		if code != 0 {
			c.fail(tool, "refused: %s", c.withLine(errs))
		}
		light := strings.Contains(errs, "note: only spaces")
		if want := isDefault && slices.Contains(strings.Fields(formattedLightly), c.id); code == 0 && light != want {
			c.fail(tool, "formatted lightly: %t, want %t as in formattedLightly", light, want)
		}
		return out, code == 0
	}
	out, ok := format(c.src)
	if !ok {
		return
	}
	for _, change := range changes(c.src, out, false) {
		c.fail(tool, "%s", change)
	}
	if again, ok := format(out); ok && again != out {
		c.fail(tool, "formatting twice differs")
	}
	if planted, ok := format(c.src + "\nplanted = 1  \n"); ok && !strings.Contains(planted, "planted = 1\n") {
		c.fail(tool, "spaces remain at the end of the planted line")
	}
}

func (c check) skylint() {
	file := c.write("x.star", c.src+"\nload(\"planted.star\", \"planted\")\n")
	if _, out, _ := run(c.t, skylint.RunWithIO, file); strings.Contains(out, "Error processing") {
		c.fail("skylint", "%s", c.withLine(out))
		return
	} else if !strings.Contains(out, `Loaded symbol "planted" is unused`) {
		c.fail("skylint", "no finding for the unused load: %s", out)
	}

	file = c.write("x.star", c.src)
	_, out, errs := run(c.t, skylint.RunWithIO, "--format=json", file)
	var report struct {
		Files []struct {
			Findings []struct {
				Rule, Message string
				Line, Column  int
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		c.fail("skylint", "%v: %s", err, errs)
		return
	}
	var findings []finding
	for _, f := range report.Files {
		for _, x := range f.Findings {
			findings = append(findings, finding{x.Rule, x.Message, x.Line, x.Column})
		}
	}
	c.sameFindings("skylint", findings)

	run(c.t, skylint.RunWithIO, "--fix", file)
	for _, change := range changes(c.src, c.read(file), false) {
		c.fail("skylint", "--fix: %s", change)
	}

	// The one rule with a fix outside Bazel sorts the entries of dicts.
	src := c.src + "\nplanted = {\"b\": 0, \"a\": 0}\n"
	file = c.write("x.star", src)
	run(c.t, skylint.RunWithIO, "--enable=unsorted-dict-items", "--fix", file)
	fixed := c.read(file)
	if fixed == src {
		c.fail("skylint", "--fix does not sort the planted dict")
	}
	for _, change := range changes(src, fixed, true) {
		c.fail("skylint", "--fix sorting dicts: %s", change)
	}
}

func (c check) read(file string) string {
	c.t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		c.t.Fatal(err)
	}
	return string(data)
}

func (c check) skydoc(src string) {
	_, out, errs := run(c.t, skydoc.RunWithIO, "-private", "-format=json", c.write("x.star", src))
	var doc struct{ Functions []struct{ Name string } }
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		c.fail("skydoc", "%v: %s", err, errs)
		return
	}
	var names []string
	for _, fn := range doc.Functions {
		names = append(names, fn.Name)
	}
	c.sameFunctions("skydoc", src, names, "")
}

func (c check) skyquery(src string) {
	c.write("x.star", src)
	_, out, errs := run(c.t, skyquery.RunWithIO, "-workspace", c.dir, "defs(//x.star)")
	if errs != "" {
		c.fail("skyquery", "%s", c.withLine(errs))
		return
	}
	c.sameFunctions("skyquery", src, strings.Fields(out), "")
}

func (c check) outline(src string) {
	var logged strings.Builder // says why an outline is empty
	server := newServer(c.t, &logged)
	document := map[string]any{"uri": "file://" + filepath.Join(c.dir, "x.star"), "languageId": "starlark", "version": 1, "text": src}
	call(c.t, server, "textDocument/didOpen", map[string]any{"textDocument": document})
	defer call(c.t, server, "textDocument/didClose", map[string]any{"textDocument": document})
	symbols, _ := call(c.t, server, "textDocument/documentSymbol", map[string]any{"textDocument": document}).([]protocol.DocumentSymbol)
	var names []string
	for _, s := range symbols {
		if s.Kind == protocol.SymbolKindFunction {
			names = append(names, s.Name)
		}
	}
	c.sameFunctions("skyls-outline", src, names, c.withLine(logged.String()))
}

// sameFunctions compares names with the functions that src defines at top level.
func (c check) sameFunctions(tool, src string, names []string, detail string) {
	c.t.Helper()
	f, err := allOptions.Parse("x.star", src, 0)
	if err != nil {
		c.t.Fatal(err)
	}
	var want []string
	for _, stmt := range f.Stmts {
		if def, ok := stmt.(*syntax.DefStmt); ok {
			want = append(want, def.Name.Name)
		}
	}
	slices.Sort(want)
	slices.Sort(names)
	if want, names = slices.Compact(want), slices.Compact(names); !slices.Equal(want, names) {
		c.fail(tool, "wrong functions: %v, want %v: %s", names, want, detail)
	}
}

// host stands for the functions of a host.
const host = `
def _host(*args, **kwargs):
    return args[0] if args else None
`

// skytest runs a planted test at the end of the program. If starlark-go stops
// before the end, skytest must report the same error.
func (c check) skytest() {
	var prelude strings.Builder
	prelude.WriteString(host)
	for _, name := range c.undefined {
		if name != "struct" { // skytest has it
			fmt.Fprintf(&prelude, "%s = _host\n", name)
		}
	}
	preludeFile := c.write("prelude.star", prelude.String())
	c.write("MODULE.bazel", "") // so that //go/private:json.bzl is a file here
	for module, names := range loadedNames(c.src) {
		if module == "" {
			continue
		}
		text := ""
		for _, name := range names {
			text += fmt.Sprintf("%s = %q\n", name, name)
		}
		if module == "assert.star" {
			text = host + "freeze = _host\nassert = struct(" +
				"eq=_host, ne=_host, true=_host, lt=_host, contains=_host, fail=_host, fails=_host)\n"
		}
		c.write(modulePath(module), text)
	}
	src := c.src + "\ndef test_planted():\n    pass\n"
	want := c.execute(src, preludeFile)
	if want != nil && strings.Contains(want.Error(), "too many steps") {
		return // the program never ends
	}
	_, out, errs := run(c.t, skytest.RunWithIO, "-json", "-prelude="+preludeFile, c.write("x_test.star", src))
	switch {
	case want != nil && !strings.Contains(errs, want.Error()):
		c.fail("skytest", "%s, want %v", errs, want)
	case want == nil && !plantedTestPassed(out):
		c.fail("skytest", "the planted test did not pass: %s %s", errs, out)
	}
}

// execute runs src with starlark-go itself.
func (c check) execute(src, prelude string) error {
	options := c.options
	options.Recursion = true // no program is rejected for the lack of it, it only fails
	thread := &starlark.Thread{Print: func(*starlark.Thread, string) {}}
	thread.SetMaxExecutionSteps(1_000_000)
	env := starlark.StringDict{"struct": starlark.NewBuiltin("struct", starlarkstruct.Make), "json": sjson.Module}
	thread.Load = func(_ *starlark.Thread, module string) (starlark.StringDict, error) {
		return starlark.ExecFileOptions(allOptions, thread, filepath.Join(c.dir, modulePath(module)), nil, env)
	}
	names, err := starlark.ExecFileOptions(allOptions, thread, prelude, nil, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	maps.Copy(env, names)
	_, err = starlark.ExecFileOptions(&options, thread, filepath.Join(c.dir, "x_test.star"), src, env)
	return err
}

func newServer(t *testing.T, logged io.Writer) *lsp.Server {
	t.Helper()
	server := lsp.NewServerWithDialectAndLogger(func() {}, nil, dialects.NewProvider(), log.New(logged, "", 0))
	call(t, server, "initialize", map[string]any{"capabilities": map[string]any{}})
	call(t, server, "initialized", map[string]any{})
	return server
}

func call(t *testing.T, server *lsp.Server, method string, params any) any {
	t.Helper()
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	result, err := server.Handle(t.Context(), &lsp.Request{Method: method, Params: data})
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return result
}

var allOptions = &syntax.FileOptions{Set: true, While: true, TopLevelControl: true, GlobalReassign: true, Recursion: true}

// modulePath is the file of a module, from the directory of the program.
func modulePath(module string) string {
	return strings.ReplaceAll(strings.TrimPrefix(module, "//"), ":", "/")
}

func loadedNames(src string) map[string][]string {
	names := map[string][]string{}
	f, err := allOptions.Parse("x.star", src, 0)
	if err != nil {
		return names
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		if load, ok := n.(*syntax.LoadStmt); ok {
			for _, from := range load.From {
				names[load.ModuleName()] = append(names[load.ModuleName()], from.Name)
			}
		}
		return true
	})
	return names
}

// plantedTestPassed reads the JSON report of skytest.
func plantedTestPassed(report string) bool {
	var r struct {
		Results []struct {
			Tests []struct {
				Name   string
				Passed bool
			}
		}
	}
	if err := json.Unmarshal([]byte(report), &r); err != nil {
		return false
	}
	for _, file := range r.Results {
		for _, test := range file.Tests {
			if test.Name == "test_planted" {
				return test.Passed
			}
		}
	}
	return false
}
