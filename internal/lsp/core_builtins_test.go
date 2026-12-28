package lsp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// bazelAndPlainFiles split on whether Bazel's narrower core applies.
var bazelAndPlainFiles = []string{
	"q.bzl", "BUILD", "BUILD.bazel", "MODULE.bazel", "WORKSPACE", "REPO.bazel",
	"VENDOR.bazel", "q.star", "q.scl",
}

// coreBuiltinKinds lists, for every file kind, files of that kind which must
// see the core builtins, or why the kind has none. A new kind fails the test
// until it is added here.
var coreBuiltinKinds = map[filekind.Kind]struct {
	files []string
	none  string
}{
	filekind.KindStarlark:   {files: []string{"q.star", "q.sky", "Tiltfile"}},
	filekind.KindBUILD:      {files: []string{"BUILD", "BUILD.bazel", "q.plz"}},
	filekind.KindBzl:        {files: []string{"q.bzl"}},
	filekind.KindScl:        {files: []string{"q.scl"}},
	filekind.KindWORKSPACE:  {files: []string{"WORKSPACE"}},
	filekind.KindMODULE:     {files: []string{"MODULE.bazel"}},
	filekind.KindREPO:       {files: []string{"REPO.bazel"}},
	filekind.KindVENDOR:     {files: []string{"VENDOR.bazel"}},
	filekind.KindBUCK:       {files: []string{"BUCK"}},
	filekind.KindBzlBuck:    {files: []string{"q.bxl"}},
	filekind.KindSkyI:       {none: "stubs declare names; their builtin data is empty on purpose"},
	filekind.KindBzlmod:     {none: "no file name is classified as this kind"},
	filekind.KindBuckconfig: {none: "not Starlark; no file name is classified as this kind"},
	filekind.KindUnknown:    {none: "not a supported file"},
}

func completionLabels(t *testing.T, s *Server, uri string, line, char uint32) []string {
	t.Helper()
	params, _ := json.Marshal(protocol.CompletionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
		Position:     protocol.Position{Line: line, Character: char},
	}})
	result, err := s.handleCompletion(context.Background(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, item := range result.(*protocol.CompletionList).Items {
		labels = append(labels, item.Label)
	}
	return labels
}

func TestCoreBuiltinsInEveryFileKind(t *testing.T) {
	var files []string
	for _, kind := range filekind.AllKinds() {
		tc, ok := coreBuiltinKinds[kind]
		if !ok || (len(tc.files) == 0) == (tc.none == "") {
			t.Errorf("kind %q: list its files in coreBuiltinKinds, or why it has no builtins", kind)
			continue
		}
		for _, name := range tc.files {
			if got := filekind.FromFilename(name); got != kind {
				t.Errorf("FromFilename(%q) = %q, want %q", name, got, kind)
			}
		}
		files = append(files, tc.files...)
	}
	for _, name := range files {
		t.Run(name, func(t *testing.T) {
			s := newBundledServer()
			uri := "file:///ws/" + name

			openDoc(s, uri, "le")
			count := 0
			for _, label := range completionLabels(t, s, uri, 0, 2) {
				if label == "len" {
					count++
				}
			}
			if count != 1 {
				t.Errorf("completion offered len %d times, want once", count)
			}

			openDoc(s, uri, "len(")
			params, _ := json.Marshal(protocol.SignatureHelpParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Position:     protocol.Position{Character: 4},
			}})
			result, err := s.handleSignatureHelp(context.Background(), params, nil)
			if err != nil {
				t.Fatal(err)
			}
			help, _ := result.(*protocol.SignatureHelp)
			if help == nil || len(help.Signatures) == 0 || !strings.HasPrefix(help.Signatures[0].Label, "len(") {
				t.Errorf("signature help for len = %+v", result)
			}

			openDoc(s, uri, "sorted([])")
			params, _ = json.Marshal(protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
				Position:     protocol.Position{Character: 2},
			}})
			result, err = s.handleHover(context.Background(), params, nil)
			if err != nil {
				t.Fatal(err)
			}
			hover, _ := result.(*protocol.Hover)
			if hover == nil {
				t.Fatal("no hover for sorted")
			}
			if text, _ := json.Marshal(hover.Contents); !strings.Contains(string(text), "sorted") {
				t.Errorf("hover = %s", text)
			}
		})
	}
}

func TestBazelGlobalsComplete(t *testing.T) {
	for _, tc := range []struct{ file, prefix, want string }{
		{"q.bzl", "sel", "select"},
		{"q.bzl", "dep", "depset"},
		{"q.bzl", "ru", "rule"},
		{"BUILD", "sel", "select"},
		{"WORKSPACE", "sel", "select"},
		{"MODULE.bazel", "bazel_d", "bazel_dep"},
	} {
		t.Run(tc.file+"/"+tc.want, func(t *testing.T) {
			s := newBundledServer()
			uri := "file:///ws/" + tc.file
			openDoc(s, uri, tc.prefix)
			found := 0
			for _, label := range completionLabels(t, s, uri, 0, uint32(len(tc.prefix))) {
				if label == tc.want {
					found++
				}
			}
			if found != 1 {
				t.Errorf("%s offered %d times, want once", tc.want, found)
			}
		})
	}
}

// Please predeclares far less than Starlark does. Neither it nor Buck2 may be
// offered Bazel's host names.
func TestOtherHostsOmitNamesTheyLack(t *testing.T) {
	for file, names := range map[string]string{
		"BUCK":  "depset",
		"q.bxl": "depset",
		"q.plz": "abs bytes depset dir float getattr hasattr hash print repr set tuple type",
	} {
		for _, name := range strings.Fields(names) {
			t.Run(file+"/"+name, func(t *testing.T) {
				s := newBundledServer()
				uri := "file:///ws/" + file

				openDoc(s, uri, name[:2])
				if slices.Contains(completionLabels(t, s, uri, 0, 2), name) {
					t.Errorf("completion offers %s", name)
				}
				openDoc(s, uri, name+"(1)")
				if help := s.getBuiltinSignature(name, uri); help != nil {
					t.Errorf("signature = %+v", help)
				}
				if hover := s.getBuiltinHover(name, uri); hover != "" {
					t.Errorf("hover = %q", hover)
				}
			})
		}
	}
}

// Buck2's starlark-rust has the bytes constructor.
func TestBuck2OffersBytes(t *testing.T) {
	for _, file := range []string{"BUCK", "q.bxl"} {
		s := newBundledServer()
		uri := "file:///ws/" + file
		openDoc(s, uri, "by")
		if !slices.Contains(completionLabels(t, s, uri, 0, 2), "bytes") {
			t.Errorf("%s: completion lacks bytes", file)
		}
		if s.getBuiltinSignature("bytes", uri) == nil || s.getBuiltinHover("bytes", uri) == "" {
			t.Errorf("%s: no signature or hover for bytes", file)
		}
	}
}

// Please documentation must not describe arguments Please does not accept.
func TestPleaseDocsMatchParameters(t *testing.T) {
	s := newBundledServer()
	const uri = "file:///ws/q.plz"
	for name, stale := range map[string]string{
		"fail": "values", "int": "base", "max": "arguments", "min": "arguments", "ord": "byte",
	} {
		if got := s.getBuiltinHover(name, uri); got == "" || strings.Contains(got, stale) {
			t.Errorf("%s hover = %q, must not mention %q", name, got, stale)
		}
	}
}

// Please declares list and dict only as type names for isinstance.
func TestPleaseSignaturesAndTypeNames(t *testing.T) {
	s := newBundledServer()
	const uri = "file:///ws/q.plz"
	for _, name := range []string{"list", "dict"} {
		openDoc(s, uri, name[:3])
		if !slices.Contains(completionLabels(t, s, uri, 0, 3), name) {
			t.Errorf("completion lacks %s", name)
		}
		if sig := s.getBuiltinSignature(name, uri); sig != nil {
			t.Errorf("%s is not callable, got %+v", name, sig)
		}
	}
	if got := s.getBuiltinHover("range", uri); !strings.Contains(got, "step: int = 1") || !strings.Contains(got, "stop: int = None") {
		t.Errorf("range hover = %q", got)
	}
}

// Plain Starlark must not learn Bazel names.
func TestBazelGlobalsStayOutOfPlainStarlark(t *testing.T) {
	s := newBundledServer()
	openDoc(s, "file:///ws/q.star", "dep")
	for _, label := range completionLabels(t, s, "file:///ws/q.star", 0, 3) {
		if label == "depset" {
			t.Error("plain Starlark completes depset")
		}
	}
}

// Bazel does not predeclare bytes, chr or ord. Plain Starlark keeps them.
// https://bazel.build/rules/lib/globals/all
func TestStarlarkOnlyCoreBuiltinsStayOutOfBazelFiles(t *testing.T) {
	for _, name := range bazelAndPlainFiles {
		bazel := name != "q.star"
		for _, fn := range []string{"bytes", "chr", "ord"} {
			t.Run(name+"/"+fn, func(t *testing.T) {
				s := newBundledServer()
				uri := "file:///ws/" + name

				openDoc(s, uri, fn[:2])
				offered := false
				for _, label := range completionLabels(t, s, uri, 0, 2) {
					offered = offered || label == fn
				}

				openDoc(s, uri, fn+"(")
				params, _ := json.Marshal(protocol.SignatureHelpParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
					Position:     protocol.Position{Character: uint32(len(fn) + 1)},
				}})
				result, err := s.handleSignatureHelp(context.Background(), params, nil)
				if err != nil {
					t.Fatal(err)
				}
				help, _ := result.(*protocol.SignatureHelp)
				signed := help != nil && len(help.Signatures) > 0

				openDoc(s, uri, fn+"(1)")
				params, _ = json.Marshal(protocol.HoverParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
					Position:     protocol.Position{Character: 1},
				}})
				result, err = s.handleHover(context.Background(), params, nil)
				if err != nil {
					t.Fatal(err)
				}
				hover, _ := result.(*protocol.Hover)

				if bazel && (offered || signed || hover != nil) {
					t.Errorf("%s offers %s: completion %v, signature %v, hover %v", name, fn, offered, signed, hover != nil)
				}
				if !bazel && (!offered || !signed || hover == nil) {
					t.Errorf("%s lost %s: completion %v, signature %v, hover %v", name, fn, offered, signed, hover != nil)
				}
			})
		}
	}
}

func TestBazelAPIArgumentModes(t *testing.T) {
	for _, tc := range []struct{ file, call, prefix, active string }{
		{"MODULE.bazel", "register_toolchains(|)", "register_toolchains(*toolchain_labels, dev_dependency", "*toolchain_labels"},
		{"MODULE.bazel", "register_execution_platforms(dev_dependency = |)", "register_execution_platforms(*platform_labels, dev_dependency", "dev_dependency"},
		{"MODULE.bazel", "bazel_dep(name = |)", "bazel_dep(*, name", "name"},
		{"MODULE.bazel", "bazel_dep(|)", "bazel_dep(*, name", ""},
		{"defs.bzl", "rule(|)", "rule(implementation: function, *, test", "implementation"},
		{"defs.bzl", "Label(|)", "Label(input: string | Label, /", "input"},
	} {
		got := signatureWith(t, tc.file, tc.call, false, true, newBundledServer)
		if got == nil || !strings.HasPrefix(got.Label, tc.prefix) || !strings.HasPrefix(got.Active, tc.active) ||
			(tc.active == "" && got.ActiveRaw != "null") {
			t.Errorf("%s: got %+v, want prefix %q and active %q", tc.call, got, tc.prefix, tc.active)
		}
	}
}

func TestBazelAPIEditorFeatures(t *testing.T) {
	for _, tc := range []struct{ file, name string }{
		{"defs.bzl", "rule"}, {"defs.bzl", "provider"}, {"defs.bzl", "depset"},
		{"MODULE.bazel", "bazel_dep"}, {"MODULE.bazel", "use_extension"}, {"MODULE.bazel", "flag_alias"},
	} {
		t.Run(tc.file+"/"+tc.name, func(t *testing.T) {
			uri := "file:///" + tc.file
			if got := hoverAt(t, newBundledServer(), uri, tc.name+"()", 0, 1); !strings.Contains(got, tc.name+"(") {
				t.Errorf("hover = %q", got)
			}
			if got := signatureWith(t, tc.file, tc.name+"(|)", false, false, newBundledServer); got == nil || !strings.HasPrefix(got.Label, tc.name+"(") || len(got.Params) == 0 {
				t.Errorf("signature = %+v", got)
			}
		})
	}
	s := newBundledServer()
	if got := labels(complete(t, s, "file:///defs.bzl", "attr.")); !slices.Contains(got, "label_list_dict") {
		t.Errorf("attr completion = %v", got)
	}
	if got := hoverAt(t, s, "file:///defs.bzl", "attr.label_list_dict()", 0, 8); !strings.Contains(got, "label_list_dict(") {
		t.Errorf("attr hover = %q", got)
	}
	if got := signatureWith(t, "defs.bzl", "attr.label_list_dict(|)", false, false, newBundledServer); got == nil || !strings.HasPrefix(got.Label, "label_list_dict(") || len(got.Params) == 0 {
		t.Errorf("attr signature = %+v", got)
	}
	if got := hoverAt(t, s, "file:///MODULE.bazel", "bazel_dep()", 0, 2); !strings.Contains(got, "repo_name") || !strings.Contains(got, "None") {
		t.Errorf("bazel_dep hover missing repo_name or None: %q", got)
	}
	for _, file := range []string{"main.star", "BUCK", "Tiltfile"} {
		if got := hoverAt(t, s, "file:///"+file, "bazel_dep()", 0, 2); got != "" {
			t.Errorf("%s: unexpected Bazel hover %q", file, got)
		}
		if got := signatureWith(t, file, "bazel_dep(|)", false, false, newBundledServer); got != nil {
			t.Errorf("%s: unexpected Bazel signature %+v", file, got)
		}
		if got := labels(complete(t, s, "file:///"+file, "attr.")); len(got) != 0 {
			t.Errorf("%s: unexpected attr completion %v", file, got)
		}
	}
	if got := hoverAt(t, s, "file:///defs.bzl", "attr = 1\nattr.label_list_dict()", 1, 8); got != "" {
		t.Errorf("shadowed attr hover = %q", got)
	}
	if got := labels(complete(t, s, "file:///defs.bzl", "attr = 1\nattr.")); len(got) != 0 {
		t.Errorf("shadowed attr completion = %v", got)
	}
	if got := signatureWith(t, "defs.bzl", "rule = 1\nrule(|)", false, false, newBundledServer); got != nil {
		t.Errorf("shadowed rule signature = %+v", got)
	}
	if got := hoverAt(t, s, "file:///defs.bzl", "rule = 1\nrule()", 1, 1); strings.Contains(got, "rule(") {
		t.Errorf("shadowed rule hover = %q", got)
	}
	if got := signatureWith(t, "defs.bzl", "attr = 1\nattr.label_list_dict(|)", false, false, newBundledServer); got != nil {
		t.Errorf("shadowed attr signature = %+v", got)
	}
}
