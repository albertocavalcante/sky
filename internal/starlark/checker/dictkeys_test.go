package checker

import (
	"fmt"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func dupKeyDiags(t *testing.T, src string, opts Options) []Diagnostic {
	t.Helper()
	diags, err := New(opts).CheckFile("test.bzl", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}
	var out []Diagnostic
	for _, d := range diags {
		if d.Code == "duplicate-dict-key" {
			out = append(out, d)
		}
	}
	return out
}

func TestDuplicateDictKeys_Positive(t *testing.T) {
	tests := []struct {
		name        string
		src         string
		wantSpans   []string // "startLine:startCol-endLine:endCol"
		wantContain []string
	}{
		{
			name:        "string keys",
			src:         "d = {\"a\": 1, \"a\": 2}\n",
			wantSpans:   []string{"1:14-1:17"},
			wantContain: []string{`duplicate dict key "a" (first seen at 1:6)`},
		},
		{
			name:        "string quote and escape variants",
			src:         "d = {\"a\": 1, 'a': 2, \"\\x61\": 3}\n",
			wantSpans:   []string{"1:14-1:17", "1:22-1:28"},
			wantContain: []string{`duplicate dict key "a" (first seen at 1:6)`, `duplicate dict key "a" (first seen at 1:6)`},
		},
		{
			name:        "parenthesized string key",
			src:         "d = {\"a\": 1, (\"a\"): 2}\n",
			wantSpans:   []string{"1:14-1:19"},
			wantContain: []string{`duplicate dict key "a" (first seen at 1:6)`},
		},
		{
			name:        "int keys and radix equivalents",
			src:         "d = {16: \"dec\", 0x10: \"hex\", +16: \"plus\"}\n",
			wantSpans:   []string{"1:17-1:21", "1:30-1:33"},
			wantContain: []string{"duplicate dict key 16 (first seen at 1:6)", "duplicate dict key 16 (first seen at 1:6)"},
		},
		{
			name:        "negative and zero int keys",
			src:         "d = {-1: \"a\", -(1): \"b\", 0: \"c\", -0: \"d\"}\n",
			wantSpans:   []string{"1:15-1:19", "1:34-1:36"},
			wantContain: []string{"duplicate dict key -1 (first seen at 1:6)", "duplicate dict key 0 (first seen at 1:26)"},
		},
		{
			name:        "big int keys",
			src:         "d = {1000000000000000000000000000000: 1, 1000000000000000000000000000000: 2}\n",
			wantSpans:   []string{"1:42-1:73"},
			wantContain: []string{"duplicate dict key 1000000000000000000000000000000 (first seen at 1:6)"},
		},
		{
			name:        "bool True and False keys",
			src:         "d = {True: 1, False: 2, True: 3, False: 4}\n",
			wantSpans:   []string{"1:25-1:29", "1:34-1:39"},
			wantContain: []string{"duplicate dict key True (first seen at 1:6)", "duplicate dict key False (first seen at 1:15)"},
		},
		{
			name:        "None key",
			src:         "d = {None: 1, None: 2}\n",
			wantSpans:   []string{"1:15-1:19"},
			wantContain: []string{"duplicate dict key None (first seen at 1:6)"},
		},
		{
			name:        "bytes keys",
			src:         "d = {b\"x\": 1, b'x': 2}\n",
			wantSpans:   []string{"1:15-1:19"},
			wantContain: []string{`duplicate dict key b"x" (first seen at 1:6)`},
		},
		{
			name:        "literal tuple keys",
			src:         "d = {(\"a\", 1): 1, ('a', 0x1): 2, (): 3, (): 4, (True,): 5, (True,): 6}\n",
			wantSpans:   []string{"1:19-1:29", "1:41-1:43", "1:60-1:67"},
			wantContain: []string{`duplicate dict key ("a", 1) (first seen at 1:6)`, `duplicate dict key () (first seen at 1:34)`, `duplicate dict key (True,) (first seen at 1:48)`},
		},
		{
			name:        "nested literal tuple keys",
			src:         "d = {((\"a\", 1), None): 1, ((\"a\", 1), None): 2}\n",
			wantSpans:   []string{"1:27-1:43"},
			wantContain: []string{`duplicate dict key (("a", 1), None) (first seen at 1:6)`},
		},
		{
			name: "select duplicate keys",
			src: `x = select({
    "//conditions:linux": ["-DLINUX"],
    "//conditions:linux": ["-DLINUX2"],
    "//conditions:default": [],
})
`,
			wantSpans:   []string{"3:5-3:25"},
			wantContain: []string{`duplicate dict key "//conditions:linux" (first seen at 2:5)`},
		},
		{
			name:        "duplicate key in inner nested dict",
			src:         "d = {\"a\": {\"b\": 1, \"b\": 2}}\n",
			wantSpans:   []string{"1:20-1:23"},
			wantContain: []string{`duplicate dict key "b" (first seen at 1:12)`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.Predeclared["select"] = true
			diags := dupKeyDiags(t, tt.src, opts)
			if len(diags) != len(tt.wantSpans) {
				t.Fatalf("got %d diagnostics %+v, want %d", len(diags), diags, len(tt.wantSpans))
			}
			for i, d := range diags {
				if d.Severity != SeverityError {
					t.Errorf("[%d] severity = %v, want SeverityError", i, d.Severity)
				}
				gotSpan := fmt.Sprintf("%d:%d-%d:%d", d.Pos.Line, d.Pos.Col, d.End.Line, d.End.Col)
				if gotSpan != tt.wantSpans[i] {
					t.Errorf("[%d] span = %s, want %s", i, gotSpan, tt.wantSpans[i])
				}
				if !strings.Contains(d.Message, tt.wantContain[i]) {
					t.Errorf("[%d] message = %q, want substring %q", i, d.Message, tt.wantContain[i])
				}
			}
		})
	}
}

func TestDuplicateDictKeys_Negative(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{
			name: "distinct int vs string",
			src:  "d = {1: \"int\", \"1\": \"str\", -1: \"neg\", \"-1\": \"negstr\"}\n",
		},
		{
			name: "distinct bool vs int vs string",
			src:  "d = {True: 1, 1: 2, \"True\": 3, False: 4, 0: 5, \"False\": 6}\n",
		},
		{
			name: "distinct None vs string",
			src:  "d = {None: 1, \"None\": 2}\n",
		},
		{
			name: "distinct bytes vs string",
			src:  "d = {b\"a\": 1, \"a\": 2}\n",
		},
		{
			name: "distinct tuple element boundaries and arities",
			src:  "d = {(\"a,b\", \"c\"): 1, (\"a\", \"b,c\"): 2, (\"a\",): 3, \"a\": 4, (): 5, ((),): 6}\n",
		},
		{
			name: "same key in outer and inner dicts",
			src:  "d = {\"a\": {\"a\": 1}}\n",
		},
		{
			name: "dynamic variable keys skipped",
			src:  "def f(k):\n    return {k: 1, k: 2}\n",
		},
		{
			name: "dynamic expression keys skipped",
			src:  "def f(a, b):\n    return {a + b: 1, a + b: 2, (\"x\", a): 3, (\"x\", a): 4}\n",
		},
		{
			name: "shadowed True parameter handled safely",
			src:  "def f(True):\n    return {True: 1, True: 2}\n",
		},
		{
			name: "shadowed False local variable handled safely",
			src:  "def f(x):\n    False = x\n    return {False: 1, False: 2}\n",
		},
		{
			name: "shadowed None local variable handled safely",
			src:  "def f(x):\n    None = x\n    return {None: 1, None: 2}\n",
		},
		{
			name: "shadowed True global variable handled safely",
			src:  "True = 1\nd = {True: \"a\", True: \"b\"}\n",
		},
		{
			name: "shadowed True from load handled safely",
			src:  "load(\":other.bzl\", True = \"val\")\nd = {True: 1, True: 2}\n",
		},
		{
			name: "dict comprehension skipped",
			src:  "d = {k: k for k in [1, 1]}\n",
		},
		{
			name: "valid select without duplicates",
			src: `x = select({
    "//conditions:linux": [1],
    "//conditions:macos": [2],
    "//conditions:default": [],
})
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.Predeclared["select"] = true
			if diags := dupKeyDiags(t, tt.src, opts); len(diags) != 0 {
				t.Errorf("expected no duplicate-dict-key diagnostics, got: %+v", diags)
			}
		})
	}
}

func TestDuplicateDictKeys_BazelBuildSelect(t *testing.T) {
	opts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBUILD)
	src := `cc_library(
    name = "lib",
    deps = select({
        "//conditions:default": [],
        "//conditions:default": [":a"],
    }),
)
`
	diags, err := New(opts).CheckFile("BUILD.bazel", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}
	var found bool
	for _, d := range diags {
		if d.Code == "duplicate-dict-key" {
			found = true
			if d.Severity != SeverityError {
				t.Errorf("severity = %v, want SeverityError", d.Severity)
			}
			if d.Pos.Line != 5 || d.Pos.Col != 9 || d.End.Line != 5 || d.End.Col != 31 {
				t.Errorf("span = %d:%d-%d:%d, want 5:9-5:31", d.Pos.Line, d.Pos.Col, d.End.Line, d.End.Col)
			}
		}
	}
	if !found {
		t.Fatalf("expected duplicate-dict-key diagnostic in BUILD select(), got %+v", diags)
	}
}

func TestDuplicateDictKeys_BazelBzlConstants(t *testing.T) {
	opts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	diags := dupKeyDiags(t, "d = {True: 1, True: 2, False: 3, False: 4, None: 5, None: 6}\n", opts)
	if len(diags) != 3 {
		t.Fatalf("got %d diagnostics %+v, want 3", len(diags), diags)
	}
	for i, d := range diags {
		if d.Severity != SeverityError {
			t.Errorf("[%d] severity = %v, want SeverityError", i, d.Severity)
		}
	}
}

func TestDuplicateDictKeys_AssertFailsSuppression(t *testing.T) {
	tests := []struct {
		name      string
		src       string
		wantCount int
	}{
		{
			name:      "assert.fails with lambda suppressed",
			src:       "assert.fails(lambda: {\"aa\": 1, \"bb\": 2, \"cc\": 3, \"bb\": 4}, 'duplicate key: \"bb\"')\n",
			wantCount: 0,
		},
		{
			name:      "assert.fails with direct dict suppressed",
			src:       "assert.fails({\"a\": 1, \"a\": 2}, 'duplicate key')\n",
			wantCount: 0,
		},
		{
			name:      "assert.fails with keyword arg and parens suppressed",
			src:       "(assert.fails)(fn = (lambda: {\"a\": 1, \"a\": 2}), pattern = 'duplicate')\n",
			wantCount: 0,
		},
		{
			name:      "assert.eq still reports duplicate dict keys",
			src:       "assert.eq({\"a\": 1, \"a\": 2}, {})\n",
			wantCount: 1,
		},
		{
			name:      "duplicate outside assert.fails still reported",
			src:       "assert.fails(lambda: {\"a\": 1, \"a\": 2}, 'dup')\nd = {\"b\": 1, \"b\": 2}\n",
			wantCount: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := OptionsFor(predeclared.Provider{}, "starlark", filekind.KindStarlark)
			opts.Predeclared["assert"] = true
			diags := dupKeyDiags(t, tt.src, opts)
			if len(diags) != tt.wantCount {
				t.Fatalf("got %d diagnostics %+v, want %d", len(diags), diags, tt.wantCount)
			}
			for _, d := range diags {
				if d.Severity != SeverityWarning {
					t.Errorf("severity = %v, want SeverityWarning", d.Severity)
				}
			}
		})
	}
}

func TestDuplicateDictKeys_DialectSeverity(t *testing.T) {
	src := "d = {\"a\": 1, \"a\": 2}\n"
	tests := []struct {
		name     string
		filename string
		opts     Options
		wantSev  Severity
	}{
		{
			name:     "bazel bzl",
			filename: "defs.bzl",
			opts:     OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl),
			wantSev:  SeverityError,
		},
		{
			name:     "bazel BUILD",
			filename: "BUILD.bazel",
			opts:     OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBUILD),
			wantSev:  SeverityError,
		},
		{
			name:     "bazel WORKSPACE",
			filename: "WORKSPACE",
			opts:     OptionsFor(predeclared.Provider{}, "bazel", filekind.KindWORKSPACE),
			wantSev:  SeverityError,
		},
		{
			name:     "bazel MODULE.bazel",
			filename: "MODULE.bazel",
			opts:     OptionsFor(predeclared.Provider{}, "bazel", filekind.KindMODULE),
			wantSev:  SeverityError,
		},
		{
			name:     "bazel scl",
			filename: "config.scl",
			opts:     OptionsFor(predeclared.Provider{}, "bazel", filekind.KindScl),
			wantSev:  SeverityError,
		},
		{
			name:     "bazel bzlmod",
			filename: "ext.bzl",
			opts:     OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzlmod),
			wantSev:  SeverityError,
		},
		{
			name:     "Bazel without a provider",
			filename: "defs.bzl",
			opts:     OptionsFor(nil, "bazel", filekind.KindBzl),
			wantSev:  SeverityError,
		},
		{
			name:     "explicit bzl dialect name",
			filename: "defs.bzl",
			opts:     func() Options { o := DefaultOptions(); o.Dialect = "bzl"; return o }(),
			wantSev:  SeverityError,
		},
		{
			name:     "explicit build dialect name",
			filename: "BUILD",
			opts:     func() Options { o := DefaultOptions(); o.Dialect = "build"; return o }(),
			wantSev:  SeverityError,
		},
		{
			name:     "explicit workspace dialect name",
			filename: "WORKSPACE",
			opts:     func() Options { o := DefaultOptions(); o.Dialect = "workspace"; return o }(),
			wantSev:  SeverityError,
		},
		{
			name:     "explicit bzlmod dialect name",
			filename: "ext.bzl",
			opts:     func() Options { o := DefaultOptions(); o.Dialect = "bzlmod"; return o }(),
			wantSev:  SeverityError,
		},
		{
			name:     "explicit scl dialect name",
			filename: "defs.scl",
			opts:     func() Options { o := DefaultOptions(); o.Dialect = "scl"; return o }(),
			wantSev:  SeverityError,
		},
		{
			name:     "plain starlark",
			filename: "script.star",
			opts:     OptionsFor(predeclared.Provider{}, "starlark", filekind.KindStarlark),
			wantSev:  SeverityWarning,
		},
		{
			name:     "default options",
			filename: "script.star",
			opts:     DefaultOptions(),
			wantSev:  SeverityWarning,
		},
		{
			name:     "buck2 bzl",
			filename: "defs.bzl",
			opts:     OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzl),
			wantSev:  SeverityWarning,
		},
		{
			name:     "starlark with BUILD kind (plz)",
			filename: "BUILD.plz",
			opts:     OptionsFor(predeclared.Provider{}, "starlark", filekind.KindBUILD),
			wantSev:  SeverityWarning,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags, err := New(tt.opts).CheckFile(tt.filename, []byte(src))
			if err != nil {
				t.Fatalf("CheckFile failed: %v", err)
			}
			var got []Diagnostic
			for _, d := range diags {
				if d.Code == "duplicate-dict-key" {
					got = append(got, d)
				}
			}
			if len(got) != 1 {
				t.Fatalf("got %d duplicate-dict-key diagnostics %+v, want 1", len(got), got)
			}
			if got[0].Severity != tt.wantSev {
				t.Errorf("severity = %v, want %v", got[0].Severity, tt.wantSev)
			}
		})
	}
}

func TestDuplicateDictKeysRelatedOriginalSpan(t *testing.T) {
	diags := dupKeyDiags(t, "\ufeffx = {\"é\": 1, \"é\": 2}\n", DefaultOptions())
	if len(diags) != 1 || diags[0].Related == nil {
		t.Fatalf("diagnostics = %+v", diags)
	}
	r := diags[0].Related
	if r.Label != "first key" || r.Pos.Line != 1 || r.Pos.Col != 7 || r.End.Line != 1 || r.End.Col != 10 {
		t.Fatalf("related = %+v", r)
	}
}

func TestDuplicateDictKeysDepthLimit(t *testing.T) {
	// Nested tuple keys at maxDictKeyDepth are still canonicalized; beyond the
	// limit they are skipped safely without stack overflow.
	nestedTuple := func(depth int) string {
		return strings.Repeat("(", depth) + "1" + strings.Repeat(",)", depth)
	}
	atLimit := nestedTuple(maxDictKeyDepth)
	if diags := dupKeyDiags(t, "x = {"+atLimit+": 1, "+atLimit+": 2}\n", DefaultOptions()); len(diags) != 1 {
		t.Errorf("tuple at maxDictKeyDepth (%d): got %d diagnostics, want 1", maxDictKeyDepth, len(diags))
	}
	overLimit := nestedTuple(maxDictKeyDepth + 1)
	if diags := dupKeyDiags(t, "x = {"+overLimit+": 1, "+overLimit+": 2}\n", DefaultOptions()); len(diags) != 0 {
		t.Errorf("tuple over maxDictKeyDepth (%d): got %d diagnostics, want 0", maxDictKeyDepth+1, len(diags))
	}

	// Deep unary +/- signs also obey maxDictKeyDepth.
	atUnary := strings.Repeat("-", maxDictKeyDepth) + "1"
	if diags := dupKeyDiags(t, "x = {"+atUnary+": 1, "+atUnary+": 2}\n", DefaultOptions()); len(diags) != 1 {
		t.Errorf("unary at maxDictKeyDepth (%d): got %d diagnostics, want 1", maxDictKeyDepth, len(diags))
	}
	overUnary := strings.Repeat("-", maxDictKeyDepth+1) + "1"
	if diags := dupKeyDiags(t, "x = {"+overUnary+": 1, "+overUnary+": 2}\n", DefaultOptions()); len(diags) != 0 {
		t.Errorf("unary over maxDictKeyDepth (%d): got %d diagnostics, want 0", maxDictKeyDepth+1, len(diags))
	}
}
