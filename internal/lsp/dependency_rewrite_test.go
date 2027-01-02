package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
)

const rewriteKind = protocol.CodeActionKindRefactorRewrite

func rewriteServer(t *testing.T, root string, versioned bool, kinds ...protocol.CodeActionKind) (*Server, []protocol.CodeActionKind) {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	s, err := NewProjectServer(nil, dialects.NewProvider(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.StopBackground)
	var p protocol.InitializeParams
	if root != "" {
		p.RootUri = ptrString(pathToURI(root))
	}
	p.Capabilities.Workspace.WorkspaceEdit.DocumentChanges = versioned
	p.Capabilities.TextDocument.CodeAction.CodeActionLiteralSupport.CodeActionKind.ValueSet = kinds
	result, err := lspCall(t, s, "initialize", p)
	if err != nil {
		t.Fatal(err)
	}
	var init struct {
		Capabilities struct {
			CodeActionProvider protocol.CodeActionOptions
		}
	}
	if err := json.Unmarshal([]byte(mustJSON(t, result)), &init); err != nil {
		t.Fatal(err)
	}
	if _, err := lspCall(t, s, "initialized", struct{}{}); err != nil {
		t.Fatal(err)
	}
	return s, init.Capabilities.CodeActionProvider.CodeActionKinds
}

func rewriteCursor(t *testing.T, text, needle string) protocol.Range {
	t.Helper()
	offset := strings.Index(text, needle)
	if offset < 0 {
		t.Fatalf("missing %q in %q", needle, text)
	}
	line, col := offsetToPosition(text, offset)
	pos := protocol.Position{Line: line, Character: col}
	return protocol.Range{Start: pos, End: pos}
}

// Read the wire edit independently of the generated protocol unions.
func checkRewrite(t *testing.T, actions []protocol.CodeAction, uri string, version int32, title, before, after string) {
	t.Helper()
	if len(actions) != 1 || actions[0].Kind != rewriteKind || actions[0].Title != title ||
		len(actions[0].Diagnostics) != 0 || actions[0].IsPreferred || actions[0].Edit.Changes != nil {
		t.Fatalf("unexpected actions %s", mustJSON(t, actions))
	}
	var changes []struct {
		TextDocument protocol.OptionalVersionedTextDocumentIdentifier
		Edits        []protocol.TextEdit
	}
	wire := mustJSON(t, actions[0].Edit.DocumentChanges)
	if err := json.Unmarshal([]byte(wire), &changes); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].TextDocument.Uri != uri || changes[0].TextDocument.Version == nil ||
		*changes[0].TextDocument.Version != version || len(changes[0].Edits) != 1 || changes[0].Edits[0].NewText != "" {
		t.Fatalf("expected one versioned deletion for %s v%d, got %s", uri, version, wire)
	}
	edit := changes[0].Edits[0]
	if got := applyContentChange(before, contentChange{Range: &edit.Range, Text: edit.NewText}); got != after {
		t.Errorf("got %q, want %q", got, after)
	}
}

func TestDependencyRewrite(t *testing.T) {
	root := filepath.Join(t.TempDir(), "my project")
	const file = "lib/BUILD.bazel"
	const disk = "# the buffer has unsaved edits\n"
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", file: disk})
	s, _ := rewriteServer(t, root, true, rewriteKind)
	uri := pathToURI(filepath.Join(root, file))
	const text = "java_library(\r\n" +
		"    name = 'app', tags = ['😀'], deps = [':core'] + select({\r\n" +
		"        ':linux': [':extra', ':both'],\r\n" +
		"        '//conditions:default': [':both'],\r\n" +
		"    }),\r\n)\r\n" +
		"java_library(name = 'sibling', deps = [':both'])\r\n"
	openDocument(t, s, uri, text)
	for _, tc := range []struct{ needle, title, remove string }{
		{":core", "Remove //lib:core from //lib:app deps", "':core'"},
		{":both", "Remove //lib:both from //lib:app deps for //lib:linux", ", ':both'"},
	} {
		rng := rewriteCursor(t, text, tc.needle)
		want := strings.Replace(text, tc.remove, "", 1)
		for _, only := range [][]protocol.CodeActionKind{nil, {""}, {"refactor"}, {rewriteKind}, {"quickfix", rewriteKind}} {
			actions := requestCodeActions(t, s, uri, rng, only...)
			rewrites := slices.DeleteFunc(actions, func(a protocol.CodeAction) bool { return a.Kind == protocol.CodeActionKindQuickFix })
			checkRewrite(t, rewrites, uri, 1, tc.title, text, want)
		}
		for _, only := range []protocol.CodeActionKind{"quickfix", "refactor.extract", "refactor.rewrite.other", "source"} {
			for _, a := range requestCodeActions(t, s, uri, rng, only) {
				if a.Kind != only {
					t.Errorf("only=%s got %s", only, a.Kind)
				}
			}
		}
	}
	rng := rewriteCursor(t, text, "':both'],\r\n    })")
	rng.End.Character += uint32(len("':both'"))
	want := strings.Replace(text, "default': [':both']", "default': []", 1)
	checkRewrite(t, requestCodeActions(t, s, uri, rng, rewriteKind), uri, 1,
		"Remove //lib:both from //lib:app deps for //conditions:default", text, want)
	if data, err := os.ReadFile(uriToPath(uri)); err != nil || string(data) != disk || docContent(s, uri) != text {
		t.Fatalf("preview changed disk or buffer, disk=%q err=%v", data, err)
	}
}

const rewriteText = "java_library(name = 'app', deps = [':x'])\n"

func TestDependencyRewriteCapabilities(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", "BUILD": rewriteText})
	uri := pathToURI(filepath.Join(root, "BUILD"))
	for _, tc := range []struct {
		versioned bool
		kinds     []protocol.CodeActionKind
		want      bool
	}{
		{false, []protocol.CodeActionKind{rewriteKind}, false},
		{true, nil, false},
		{true, []protocol.CodeActionKind{"quickfix"}, false},
		{true, []protocol.CodeActionKind{"refactor"}, true},
		{true, []protocol.CodeActionKind{rewriteKind}, true},
	} {
		s, advertised := rewriteServer(t, root, tc.versioned, tc.kinds...)
		openDocument(t, s, uri, rewriteText)
		actions := requestCodeActions(t, s, uri, rewriteCursor(t, rewriteText, ":x"), rewriteKind)
		if !slices.Contains(advertised, protocol.CodeActionKindQuickFix) || slices.Contains(advertised, rewriteKind) != tc.want ||
			(len(actions) != 0) != tc.want {
			t.Errorf("client %+v, advertised %v, actions %v", tc, advertised, actions)
		}
	}
}

func TestDependencyRewriteRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, file, text, other, overlay string
	}{
		{"plain", "app.star", rewriteText, "", ""},
		{"extension", "app.bzl", rewriteText, "", ""},
		{"template", "app.BUILD", rewriteText, "", ""},
		{"conflicting host", "lib/BUILD", rewriteText, "lib/.buckconfig", ""},
		{"nested", "lib/BUILD", rewriteText, "lib/MODULE.bazel", ""},
		{"ambiguous", "BUILD", rewriteText, "BUILD.bazel", ""},
		{"unsaved competing BUILD", "BUILD", rewriteText, "", "BUILD.bazel"},
		{"unsaved exclusions", "BUILD", rewriteText, "", ".bazelignore"},
		{"case alias", "BUILD.bazel", rewriteText, "", "build.bazel"},
		{"case alias of directory", "lib/BUILD", rewriteText, "", "LIB/BUILD"},
		{"case alias of policy", "BUILD", rewriteText, "", ".BAZELIGNORE"},
		{"case alias of nested root", "lib/BUILD", rewriteText, "", "Lib/module.bazel"},
		{"protected", "BUILD", "java_library(name='app', deps=[\n    ':x',  # keep\n])\n", "", ""},
		{"computed", "BUILD", "java_library(name='app', deps=[':x'] + MORE)\n", "", ""},
		{"malformed", "BUILD", rewriteText + "bad(", "", ""},
		{"duplicate", "BUILD", "java_library(name='app', deps=[':x','//:x'])", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{"MODULE.bazel": "", tc.file: rewriteText})
			if tc.other != "" {
				createTestFile(t, root, tc.other, "")
			}
			s, _ := rewriteServer(t, root, true, rewriteKind)
			uri := pathToURI(filepath.Join(root, tc.file))
			openDocument(t, s, uri, tc.text)
			if tc.overlay != "" {
				openDocument(t, s, pathToURI(filepath.Join(root, tc.overlay)), "")
			}
			if got := requestCodeActions(t, s, uri, rewriteCursor(t, tc.text, ":x"), rewriteKind); len(got) != 0 {
				t.Errorf("unexpected rewrite %s", mustJSON(t, got))
			}
		})
	}
}

func TestDependencyRewriteSelectionAndWorkspace(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", "BUILD": rewriteText})
	uri := pathToURI(filepath.Join(root, "BUILD"))
	cursor := rewriteCursor(t, rewriteText, ":x")
	for _, folder := range []string{"", t.TempDir()} {
		s, _ := rewriteServer(t, folder, true, rewriteKind)
		openDocument(t, s, uri, rewriteText)
		if got := requestCodeActions(t, s, uri, cursor, rewriteKind); len(got) != 0 {
			t.Errorf("offered an edit outside %q", folder)
		}
	}
	s, _ := rewriteServer(t, root, true, rewriteKind)
	openDocument(t, s, uri, rewriteText)
	for _, rng := range []protocol.Range{
		rewriteCursor(t, rewriteText, "deps"),
		{Start: cursor.Start, End: protocol.Position{Line: 1}},
		{Start: cursor.Start, End: protocol.Position{Character: 100}},
		{Start: cursor.Start, End: protocol.Position{Character: 1}},
	} {
		if got := requestCodeActions(t, s, uri, rng, rewriteKind); len(got) != 0 {
			t.Errorf("offered an edit for %v", rng)
		}
	}
	openDocument(t, s, strings.Replace(uri, "/BUILD", "/%42UILD", 1), rewriteText)
	if got := requestCodeActions(t, s, uri, cursor, rewriteKind); len(got) != 0 {
		t.Error("offered an edit for an ambiguous buffer")
	}
}

func TestDependencyRewriteDirectoryURI(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", "BUILD": rewriteText})
	uri := pathToURI(filepath.Join(root, "BUILD"))
	cursor := rewriteCursor(t, rewriteText, ":x")
	for _, suffix := range []string{"", "/", "%2F"} {
		s, _ := rewriteServer(t, root+string(filepath.Separator), true, rewriteKind)
		openDocument(t, s, uri+suffix, rewriteText)
		got := requestCodeActions(t, s, uri+suffix, cursor, rewriteKind)
		if (len(got) != 0) != (suffix == "") {
			t.Errorf("document suffix %q, got %d rewrites", suffix, len(got))
		}
	}
}

func TestDependencyRewriteSnapshot(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", "BUILD": rewriteText})
	s, _ := rewriteServer(t, root, true, rewriteKind)
	uri := pathToURI(filepath.Join(root, "BUILD"))
	cursor := rewriteCursor(t, rewriteText, ":x")
	id := protocol.TextDocumentIdentifier{Uri: uri}
	pending := func() *Request {
		req := &Request{Method: "textDocument/codeAction", ID: rawID(8), Params: json.RawMessage(mustJSON(t, protocol.CodeActionParams{
			TextDocument: id, Range: cursor, Context: protocol.CodeActionContext{Only: []protocol.CodeActionKind{rewriteKind}},
		}))}
		s.PrepareRequest(req)
		return req
	}
	stale := func(req *Request) {
		t.Helper()
		got, err := s.Handle(t.Context(), req)
		if e, ok := err.(*ResponseError); !ok || e.Code != CodeContentModified || got != nil {
			t.Fatalf("expected ContentModified, got %v, %v", got, err)
		}
	}
	req := pending()
	if _, err := lspCall(t, s, "textDocument/didOpen", protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{Uri: uri, Version: 0, Text: rewriteText},
	}); err != nil {
		t.Fatal(err)
	}
	stale(req)
	first := requestCodeActions(t, s, uri, cursor, rewriteKind)
	req = pending()
	next := strings.Replace(rewriteText, ":x", ":y", 1)
	sendDidChange(t, s, uri, 7, mustJSON(t, []contentChange{{Text: next}}))
	stale(req)
	want := strings.Replace(rewriteText, "':x'", "", 1)
	checkRewrite(t, first, uri, 0, "Remove //:x from //:app deps", rewriteText, want)
	checkRewrite(t, requestCodeActions(t, s, uri, cursor, rewriteKind), uri, 7, "Remove //:y from //:app deps", next, want)
	if docContent(s, uri) != next {
		t.Fatal("lost changed text")
	}

	for _, name := range []string{"MODULE.bazel", ".bazelignore", "BUILD.bazel", "build", "repo.bazel", ".BAZELIGNORE"} {
		req = pending()
		if _, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{
			"uri": pathToURI(filepath.Join(root, name)), "type": 2,
		}}}); err != nil {
			t.Fatal(err)
		}
		stale(req)
	}

	// Closing a competing unsaved BUILD makes the same cursor eligible
	// again, but only a request made after the close may receive the edit.
	other := pathToURI(filepath.Join(root, "BUILD.bazel"))
	req = pending()
	openDocument(t, s, other, rewriteText)
	stale(req)
	if got := requestCodeActions(t, s, uri, cursor, rewriteKind); len(got) != 0 {
		t.Fatal("rewrite while competing BUILD is open")
	}
	req = pending()
	if _, err := lspCall(t, s, "textDocument/didClose", protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: other},
	}); err != nil {
		t.Fatal(err)
	}
	stale(req)
	checkRewrite(t, requestCodeActions(t, s, uri, cursor, rewriteKind), uri, 7, "Remove //:y from //:app deps", next, want)
	req = pending()
	if _, err := lspCall(t, s, "textDocument/didClose", protocol.DidCloseTextDocumentParams{TextDocument: id}); err != nil {
		t.Fatal(err)
	}
	stale(req)
	if got := requestCodeActions(t, s, uri, cursor, rewriteKind); len(got) != 0 {
		t.Error("rewrite after close")
	}
}

func TestDependencyRewriteRequiresReliableVersion(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", "BUILD": rewriteText})
	uri := pathToURI(filepath.Join(root, "BUILD"))
	for _, missing := range []bool{false, true} {
		s, _ := rewriteServer(t, root, true, rewriteKind)
		if missing {
			if _, err := lspCall(t, s, "textDocument/didOpen", map[string]any{"textDocument": map[string]string{
				"uri": uri, "text": rewriteText,
			}}); err != nil {
				t.Fatal(err)
			}
		} else {
			openDocument(t, s, uri, "# old\n")
			sendDidChange(t, s, uri, 1, mustJSON(t, []contentChange{{Text: rewriteText}}))
		}
		got := requestCodeActions(t, s, uri, rewriteCursor(t, rewriteText, ":x"), rewriteKind)
		if len(got) != 0 || docContent(s, uri) != rewriteText {
			t.Errorf("missing=%v, actions=%v", missing, got)
		}
	}
}

func TestDependencyRewriteKeepsQuickFixDiagnostics(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"MODULE.bazel": "", "BUILD": buildtoolsLintSource})
	uri := pathToURI(filepath.Join(root, "BUILD"))
	s, _ := rewriteServer(t, root, true, rewriteKind, protocol.CodeActionKindQuickFix)
	openDocument(t, s, uri, buildtoolsLintSource)
	rng := protocol.Range{End: protocol.Position{Line: 1}}
	fixes := requestCodeActions(t, s, uri, rng, protocol.CodeActionKindQuickFix)
	all := requestCodeActions(t, s, uri, rng)
	if len(fixes) == 0 || mustJSON(t, fixes) != mustJSON(t, all) {
		t.Fatalf("quick fixes changed: %v vs %v", fixes, all)
	}
	for _, action := range all {
		if action.Kind != protocol.CodeActionKindQuickFix || len(action.Diagnostics) == 0 || len(action.Edit.Changes[uri]) == 0 {
			t.Errorf("missing diagnostic or edit in %s", mustJSON(t, action))
		}
	}
}
