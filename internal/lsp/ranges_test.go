package lsp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestFoldingRangesNestedAndBranchesRegression(t *testing.T) {
	content := "load(\n    \":defs.bzl\",\n    \"thing\",\n)\nitems = [\n    {\"a\":\n        [\n            1,\n        ],\n    },\n]\ndef f(x):\n    if x:\n        return [\n            1,\n        ]\n    elif x == 2:\n        pass\n    else:\n        return {\n            \"k\": 1,\n        }\nx = outer(\n    inner(\n        1,\n    ),\n)\n"
	server := NewServer(nil)
	uri := "file:///test.bzl"
	openDoc(server, uri, content)
	params, _ := json.Marshal(protocol.FoldingRangeParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}})
	result, err := server.handleFoldingRange(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	ranges := result.([]protocol.FoldingRange)
	for _, want := range [][2]uint32{{0, 3}, {4, 10}, {5, 9}, {6, 8}, {11, 21}, {12, 15}, {13, 15}, {16, 17}, {18, 21}, {19, 21}, {22, 26}, {23, 25}} {
		found := false
		for _, r := range ranges {
			if r.StartLine == want[0] && r.EndLine == want[1] {
				found = true
			}
		}
		if !found {
			t.Errorf("missing fold %v in %+v", want, ranges)
		}
	}
	for _, r := range ranges {
		if r.StartLine == 12 && r.EndLine > 15 || r.StartLine == 16 && r.EndLine > 17 {
			t.Errorf("fold hides a later branch: %+v", r)
		}
	}
}

func TestDocumentSymbolExactUTF16RangesRegression(t *testing.T) {
	content := "def 𝒇oo(x):\r\n    return \"😀\"\r\n𝒗alue = [\r\n    \"😀\",\r\n]\r\n"
	server := NewServer(nil)
	uri := "file:///test.star"
	openDoc(server, uri, content)
	params, _ := json.Marshal(protocol.DocumentSymbolParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}})
	result, err := server.handleDocumentSymbol(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	symbols := result.([]protocol.DocumentSymbol)
	want := map[string]struct{ full, selection protocol.Range }{
		"𝒇oo":   {protocol.Range{Start: protocol.Position{Line: 0, Character: 0}, End: protocol.Position{Line: 1, Character: 15}}, protocol.Range{Start: protocol.Position{Line: 0, Character: 4}, End: protocol.Position{Line: 0, Character: 8}}},
		"𝒗alue": {protocol.Range{Start: protocol.Position{Line: 2, Character: 0}, End: protocol.Position{Line: 4, Character: 1}}, protocol.Range{Start: protocol.Position{Line: 2, Character: 0}, End: protocol.Position{Line: 2, Character: 6}}},
	}
	for _, symbol := range symbols {
		if expected, ok := want[symbol.Name]; ok {
			if symbol.Range != expected.full || symbol.SelectionRange != expected.selection {
				t.Errorf("%s: full=%+v selection=%+v", symbol.Name, symbol.Range, symbol.SelectionRange)
			}
			delete(want, symbol.Name)
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing symbols: %v, got %+v", want, symbols)
	}
}

func TestFoldingElseNestedIfRegression(t *testing.T) {
	content := "def f(x):\n    if x:\n        pass\n    else:\n        if x:\n            pass\n"
	server := NewServer(nil)
	uri := "file:///test.star"
	openDoc(server, uri, content)
	params, _ := json.Marshal(protocol.FoldingRangeParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}})
	result, err := server.handleFoldingRange(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	ranges := result.([]protocol.FoldingRange)
	for _, want := range [][2]uint32{{1, 2}, {3, 5}, {4, 5}} {
		found := false
		for _, r := range ranges {
			if r.StartLine == want[0] && r.EndLine == want[1] {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %v in %+v", want, ranges)
		}
	}
}
