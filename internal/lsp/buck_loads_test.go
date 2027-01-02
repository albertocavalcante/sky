package lsp

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/workspacecheck"
)

// The results agree with Buck2 2027-01-01, unless a comment says otherwise.
func TestBuckLoadDiagnostics(t *testing.T) {
	files := map[string]string{
		".buckroot":         "",
		".buckconfig":       "[cells]\nroot = .\nother = other\nprelude = prelude\n[cell_aliases]\nal = other\n[external_cells]\nprelude = bundled\n",
		"other/.buckconfig": "[cell_aliases]\nal = root\n",
		"other/d.bzl":       "V = 1\n",
		"lib/base.bzl":      "base = 1\n",
		"lib/defs.bzl": "load(\":base.bzl\", \"base\")\nif True:\n    def cond(): pass\nfor loopvar in [1]:\n    inloop = 2\n" +
			"def helper(a): pass\ndef typed(x: int, y: str = f\"{base}\") -> str: return f\"{x}\"\ndef twice(): pass\ntwice = helper\n",
		"lib/dyn.bzl":      "def add(): load_symbols({\"viahelper\": 1})\n",
		"lib/usesdyn.bzl":  "load(\"//lib:dyn.bzl\", \"add\")\nadd()\n",
		"lib/wraps.bzl":    "load(\"//lib:dyn.bzl\", \"add\")\ndef wrap(): add()\n",
		"lib/runswrap.bzl": "load(\"//lib:wraps.bzl\", \"wrap\")\nwrap()\n",
		"lib/direct.bzl":   "load_symbols({\"direct\": 1})\n",
		"lib/default.bzl":  "load(\"//lib:dyn.bzl\", \"add\")\ndef f(x = add()): pass\n",
		"lib/external.bzl": "load(\"@prelude//:rules.bzl\", \"make\")\nmade = make()\n",
		"lib/rules.bzl":    "load(\"@prelude//:rules.bzl\", \"make\")\ndef _impl(ctx): return []\nr = rule(impl = _impl, attrs = {})\n",
		"lib/broken.bzl":   "def (\n",
		"lib/data.json":    "{}\n",
		"lib/deep/x.bzl":   "x = 1\n",
		"lib/deep/rel.bzl": "load(\":x.bzl\", \"x\")\ny = x\n",
	}
	files["app/x.bzl"] = "" // Sky does not resolve loads in a folder that does not exist
	root := t.TempDir()
	writeFiles(t, root, files)
	s, _ := projectServer(t)
	t.Cleanup(s.StopBackground)
	s.rootURI = pathToURI(root)

	const (
		file   = workspacecheck.CodeLoadUnresolvedTarget
		symbol = workspacecheck.CodeLoadMissingSymbol
		call   = "call-arguments"
	)
	for _, tc := range []struct {
		name, path, src string
		want            []string
	}{
		{"valid", "app/BUCK", "load(\"//lib:defs.bzl\", \"helper\", \"typed\")\nhelper(1)\ntyped(1, y = \"a\")\n", nil},
		{"missing symbol", "app/BUCK", "load(\"//lib:defs.bzl\", \"nope\")\n", []string{symbol}},
		{"missing file", "app/BUCK", "load(\"//lib:gone.bzl\", \"g\")\n", []string{file}},
		{"wrong argument", "app/BUCK", "load(\"//lib:defs.bzl\", h = \"helper\")\nh(1, bogus = 1)\n", []string{call}},
		{"wrong argument for a typed function", "app/BUCK", "load(\"//lib:defs.bzl\", \"typed\")\ntyped(1, z = 1)\n", []string{call}},
		{"assigned again", "app/BUCK", "load(\"//lib:defs.bzl\", \"twice\")\ntwice(1)\n", nil},
		{"wrong argument in an f-string", "app/x.bzl", "load(\"//lib:defs.bzl\", \"helper\")\nx = f\"a {1}\" + str(helper(1, b = 1))\n", []string{call}},
		{"loads are not exported", "app/BUCK", "load(\"//lib:defs.bzl\", \"base\")\n", []string{symbol}},
		{"top-level if and for", "app/BUCK", "load(\"//lib:defs.bzl\", \"cond\", \"inloop\", \"loopvar\")\n", nil},
		{"private", "app/BUCK", "load(\"//lib:defs.bzl\", \"_p\")\n", nil}, // package checker reports it
		{"load_symbols", "app/BUCK", "load(\"//lib:direct.bzl\", \"direct\")\n", nil},
		{"load_symbols in a loaded function", "app/BUCK", "load(\"//lib:usesdyn.bzl\", \"viahelper\")\n", nil},
		{"load_symbols two files away", "app/BUCK", "load(\"//lib:runswrap.bzl\", \"viahelper\")\n", nil},
		{"load_symbols in a default argument", "app/BUCK", "load(\"//lib:default.bzl\", \"viahelper\")\n", nil},
		{"load_symbols in a function that is not called", "app/BUCK", "load(\"//lib:wraps.bzl\", \"viahelper\")\n", []string{symbol}},
		{"calls an unknown function while loading", "app/BUCK", "load(\"//lib:external.bzl\", \"nope\")\n", nil},
		{"loads an unknown function", "app/BUCK", "load(\"//lib:rules.bzl\", \"nope\")\n", []string{symbol}},
		{"syntax error in the loaded file", "app/BUCK", "load(\"//lib:broken.bzl\", \"nope\")\n", nil},
		{"data file", "app/BUCK", "load(\"//lib:data.json\", \"value\")\n", nil},
		{"alias", "app/BUCK", "load(\"@al//:d.bzl\", \"V\", \"W\")\n", []string{symbol}},
		{"alias of the other cell", "other/BUCK", "load(\"@al//lib:base.bzl\", \"base\", \"W\")\n", []string{symbol}},
		{"own cell", "other/BUCK", "load(\"//:d.bzl\", \"V\")\nload(\"//lib:base.bzl\", \"base\")\n", []string{file}},
		{"same folder without a BUCK file", "lib/deep/y.bzl", "load(\":x.bzl\", \"x\")\nload(\":z.bzl\", \"z\")\n", []string{file}},
		{"external cell", "app/BUCK", "load(\"@prelude//:nope.bzl\", \"nope\")\n", nil},
		{"unknown cell", "app/BUCK", "load(\"@zzz//:d.bzl\", \"V\")\n", nil},                   // an error in Buck2
		{"package and file as one path", "app/BUCK", "load(\"//lib/base.bzl\", \"b\")\n", nil}, // not followed
		{"query", "app/q.bxl", "load(\"//lib:defs.bzl\", \"nope\")\n", []string{symbol}},
		{"after a byte order mark", "app/BUCK", "\ufeffload(\"//lib:defs.bzl\", \"nope\")\n", []string{symbol}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, d := range s.computeDiagnostics(t.Context(), pathToURI(filepath.Join(root, tc.path)), tc.src) {
				switch code := diagnosticCodeString(d.Code); code {
				case file, symbol, call:
					got = append(got, code)
					if line := strings.Split(tc.src, "\n")[d.Range.Start.Line]; code == symbol && !strings.HasSuffix(line[:utf16ColToByte(line, int(d.Range.Start.Character))], "\"") {
						t.Errorf("the range starts at %+v", d.Range.Start)
					}
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// Other open files show the effect of an edit at once.
func TestBuckLoadDiagnosticsFollowEdits(t *testing.T) {
	const caller = "load(\"@al//:d.bzl\", \"V\")\n"
	f := newRecheckFixture(t, map[string]string{
		".buckconfig":    "[cells]\nroot = .\nother = other\nmore = more\n[cell_aliases]\nal = other\n",
		"app/BUCK":       caller,
		"other/d.bzl":    "V = 1\n",
		"more/empty.bzl": "",
	})
	f.server.rootURI = pathToURI(f.base)
	f.open("app/BUCK", caller)
	f.open("other/d.bzl", "V = 1\n")
	expect := func(when string, want bool, code string) {
		t.Helper()
		if codes := f.published("app/BUCK"); slices.Contains(codes, code) != want {
			t.Errorf("%s: BUCK shows %v, want %s: %v", when, codes, code, want)
		}
	}
	expect("at first", false, workspacecheck.CodeLoadMissingSymbol)
	f.change("other/d.bzl", "W = 1\n")
	expect("V renamed", true, workspacecheck.CodeLoadMissingSymbol)
	f.change("other/d.bzl", "V = 2\n")
	expect("V is back", false, workspacecheck.CodeLoadMissingSymbol)
	f.write(".buckconfig", "[cells]\nroot = .\nother = other\nmore = more\n[cell_aliases]\nal = more\n")
	f.send("workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": f.uri(".buckconfig"), "type": 2}}})
	expect("alias moved", true, workspacecheck.CodeLoadUnresolvedTarget)
}
