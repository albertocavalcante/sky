package lsp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

// buildtoolsLintSource is an ordinary BUILD file. buildtools' native-cc-library
// fix inserts a load for it, which used to crash the lint adapter; the server
// recovered the panic and published no diagnostics for the file.
const buildtoolsLintSource = "cc_library(name = \"x\")\n"

func newBazelLintServer() *Server {
	return NewServerWithDialect(nil, classifier.NewDefaultClassifier(), nil)
}

func openBuildtoolsLintDoc(t *testing.T, s *Server, uri string) {
	t.Helper()
	root := pathToURI(filepath.Dir(uriToPath(uri)))
	initialize, err := json.Marshal(protocol.InitializeParams{XInitializeParams: protocol.XInitializeParams{RootUri: ptrString(root)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []*Request{
		{Method: "initialize", ID: rawID(1), Params: initialize},
		{Method: "initialized", Params: json.RawMessage("{}")},
	} {
		if _, err := s.Handle(context.Background(), req); err != nil {
			t.Fatalf("%s: %v", req.Method, err)
		}
	}
	params, _ := json.Marshal(protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{Uri: uri, LanguageId: "starlark", Version: 1, Text: buildtoolsLintSource},
	})
	if _, err := s.Handle(context.Background(), &Request{Method: "textDocument/didOpen", Params: params}); err != nil {
		t.Fatalf("didOpen: %v", err)
	}
	s.mu.RLock()
	job := s.diagnosticJobs[uri]
	s.mu.RUnlock()
	if job != nil {
		waitDiagnosticTest(t, job.done)
	}
}

func TestDidOpenBuildFilePublishesBuildtoolsDiagnostics(t *testing.T) {
	s := newBazelLintServer()
	var out syncBuffer
	s.diagnosticDelay = 0
	conn := NewConn(&mockConn{Reader: strings.NewReader(""), Writer: &out}, s)
	out.conn = conn
	s.SetConn(conn)
	uri := pathToURI(filepath.Join(t.TempDir(), "BUILD"))
	openBuildtoolsLintDoc(t, s, uri)

	var codes []string
	for _, m := range decodeResponses(t, out.String()) {
		if string(m["method"]) != `"textDocument/publishDiagnostics"` {
			continue
		}
		var p protocol.PublishDiagnosticsParams
		if err := json.Unmarshal(m["params"], &p); err != nil {
			t.Fatal(err)
		}
		if string(p.Uri) != uri {
			continue
		}
		for _, d := range p.Diagnostics {
			raw, err := json.Marshal(d.Code)
			if err != nil {
				t.Fatal(err)
			}
			codes = append(codes, string(raw))
		}
	}
	if !strings.Contains(strings.Join(codes, ","), `"native-cc-library"`) {
		t.Errorf("published diagnostic codes = %v, want native-cc-library", codes)
	}
}

func TestCodeActionInsertsBuildtoolsLoad(t *testing.T) {
	s := newBazelLintServer()
	uri := pathToURI(filepath.Join(t.TempDir(), "BUILD"))
	openBuildtoolsLintDoc(t, s, uri)

	params, _ := json.Marshal(protocol.CodeActionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
		Range:        protocol.Range{End: protocol.Position{Line: 1}},
	})
	result, err := s.Handle(context.Background(), &Request{Method: "textDocument/codeAction", ID: rawID(2), Params: params})
	if err != nil {
		t.Fatal(err)
	}
	var fix *protocol.CodeAction
	for _, a := range result.([]protocol.CodeAction) {
		if a.Title == "Fix: native-cc-library" {
			fix = &a
		}
	}
	if fix == nil {
		t.Fatalf("no native-cc-library quick fix in %+v", result)
	}
	edits := fix.Edit.Changes[uri]
	if len(edits) != 1 {
		t.Fatalf("edits = %+v, want one", edits)
	}
	e := edits[0]
	if e.Range.Start != e.Range.End || e.Range.Start.Line != 0 || e.Range.Start.Character != 0 {
		t.Fatalf("edit range = %+v, want an insertion at the start", e.Range)
	}
	got := e.NewText + buildtoolsLintSource
	want := "load(\"@rules_cc//cc:cc_library.bzl\", \"cc_library\")\n\n" + buildtoolsLintSource
	if got != want {
		t.Errorf("fixed document =\n%s\nwant\n%s", got, want)
	}
}

func TestNoDuplicateUnusedDiagnosticsRegression(t *testing.T) {
	s, out := publishRecorder(t)
	const uri = "file:///tmp/example.star"
	s.publishDiagnostics(context.Background(), uri, "def f():\n    unused = 1\n    return None\n")
	var count int
	for _, m := range decodeResponses(t, out.String()) {
		var params protocol.PublishDiagnosticsParams
		if string(m["method"]) != `"textDocument/publishDiagnostics"` {
			continue
		}
		if err := json.Unmarshal(m["params"], &params); err != nil {
			t.Fatal(err)
		}
		for _, d := range params.Diagnostics {
			if code, ok := d.Code.Value.(string); ok && (code == "unused" || code == "unused-variable") && d.Range.Start.Line == 1 {
				count++
			}
		}
	}
	if count != 1 {
		t.Fatalf("expected one unused diagnostic, got %d", count)
	}
}

func TestDistinctUnusedBindingsOnSameLineRemainVisible(t *testing.T) {
	s, out := publishRecorder(t)
	const uri = "file:///tmp/two.star"
	s.publishDiagnostics(context.Background(), uri, "def f():\n    first = 1; second = 2\n    return None\n")
	positions := map[protocol.Position]bool{}
	for _, m := range decodeResponses(t, out.String()) {
		if string(m["method"]) != `"textDocument/publishDiagnostics"` {
			continue
		}
		var params protocol.PublishDiagnosticsParams
		if err := json.Unmarshal(m["params"], &params); err != nil {
			t.Fatal(err)
		}
		for _, d := range params.Diagnostics {
			if code, ok := d.Code.Value.(string); ok && (code == "unused" || code == "unused-variable") && d.Range.Start.Line == 1 {
				if positions[d.Range.Start] {
					t.Errorf("duplicate at %+v", d.Range.Start)
				}
				positions[d.Range.Start] = true
			}
		}
	}
	if len(positions) != 2 {
		t.Fatalf("expected two distinct unused bindings, got %v", positions)
	}
}

// TestUnusedLoadReportedOnce covers #374: skylint's "load" rule and skycheck's
// "unused" both report an unused loaded symbol at its local name.
func TestUnusedLoadReportedOnce(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []uint32 // columns of the findings on line 0
	}{
		{"plain", "load(\"//a:b.bzl\", \"unused_sym\")\n", []uint32{19}},
		{"alias", "load(\"//a:b.bzl\", local = \"sym\")\n", []uint32{18}},
		{"two symbols", "load(\"//a:b.bzl\", \"first\", \"second\")\n", []uint32{19, 28}},
		{"one used", "load(\"//a:b.bzl\", \"first\", \"second\")\nfirst()\n", []uint32{28}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewServer(nil)
			var got []uint32
			for _, d := range s.computeDiagnostics(context.Background(), "file:///tmp/does-not-exist-sky/x.bzl", tc.src) {
				code, ok := d.Code.Value.(string)
				if !ok || (code != "load" && code != "unused") {
					continue
				}
				if d.Source != "skylint" {
					t.Errorf("kept %s/%s, want skylint's diagnostic", d.Source, code)
				}
				if d.Range.Start.Line != 0 {
					t.Errorf("diagnostic on line %d, want 0", d.Range.Start.Line)
				}
				got = append(got, d.Range.Start.Character)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("unused load columns = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUnusedVariableComprehensionSource(t *testing.T) {
	s, out := publishRecorder(t)
	s.publishDiagnostics(context.Background(), "file:///tmp/comp.bzl", "def f(items, other):\n    return [items for items in items]\n")
	var unused []uint32
	for _, m := range decodeResponses(t, out.String()) {
		if string(m["method"]) != `"textDocument/publishDiagnostics"` {
			continue
		}
		var params protocol.PublishDiagnosticsParams
		if err := json.Unmarshal(m["params"], &params); err != nil {
			t.Fatal(err)
		}
		for _, d := range params.Diagnostics {
			if d.Code.Value == "unused-variable" || d.Code.Value == "unused" {
				unused = append(unused, d.Range.Start.Character)
			}
		}
	}
	if !slices.Equal(unused, []uint32{13}) {
		t.Fatalf("unused columns = %v, want only parameter other at 13", unused)
	}
}
