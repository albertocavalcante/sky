package protocol

import (
	"encoding/json"
	"testing"
)

func TestOptionalStructFieldsOmittedWhenZero(t *testing.T) {
	tests := []struct {
		name      string
		val       any
		wantKeys  []string
		forbidKey []string
	}{
		{
			name: "CodeAction",
			val: CodeAction{
				Title: "Fix lint",
				Kind:  CodeActionKindQuickFix,
			},
			wantKeys:  []string{"title", "kind"},
			forbidKey: []string{"disabled", "edit", "command"},
		},
		{
			name: "CompletionItem",
			val: CompletionItem{
				Label: "print",
				Kind:  CompletionItemKindFunction,
			},
			wantKeys:  []string{"label", "kind"},
			forbidKey: []string{"labelDetails", "command"},
		},
		{
			name: "CompletionList",
			val: CompletionList{
				IsIncomplete: false,
				Items:        []CompletionItem{{Label: "len"}},
			},
			wantKeys:  []string{"isIncomplete", "items"},
			forbidKey: []string{"itemDefaults", "applyKind"},
		},
		{
			name: "Diagnostic",
			val: Diagnostic{
				Range: Range{
					Start: Position{Line: 1, Character: 0},
					End:   Position{Line: 1, Character: 5},
				},
				Message: "unused variable",
			},
			wantKeys:  []string{"range", "message"},
			forbidKey: []string{"codeDescription"},
		},
		{
			name: "Hover",
			val: Hover{
				Contents: Or_ArrMarkedString_MarkedString_MarkupContent{
					Value: MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: "doc",
					},
				},
			},
			wantKeys:  []string{"contents"},
			forbidKey: []string{"range"},
		},
		{
			name:      "CompletionClientCapabilities",
			val:       CompletionClientCapabilities{},
			forbidKey: []string{"completionItem", "completionItemKind", "completionList"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(tc.val)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatalf("json.Unmarshal(%s): %v", b, err)
			}
			for _, k := range tc.wantKeys {
				if _, ok := m[k]; !ok {
					t.Errorf("missing expected key %q in %s", k, b)
				}
			}
			for _, k := range tc.forbidKey {
				if raw, ok := m[k]; ok {
					t.Errorf("unexpected zero optional struct key %q=%s in %s", k, raw, b)
				}
			}
		})
	}
}

func TestOptionalStructFieldsEmittedWhenSet(t *testing.T) {
	tests := []struct {
		name     string
		val      any
		wantKeys []string
	}{
		{
			name: "CodeAction",
			val: CodeAction{
				Title:    "Fix lint",
				Disabled: CodeActionDisabled{Reason: "unsupported"},
				Edit: WorkspaceEdit{
					Changes: map[string][]TextEdit{
						"file:///a.bzl": {{NewText: "x"}},
					},
				},
				Command: Command{Title: "Run", Command: "sky.run"},
			},
			wantKeys: []string{"title", "disabled", "edit", "command"},
		},
		{
			name: "CompletionItem",
			val: CompletionItem{
				Label:        "print",
				LabelDetails: CompletionItemLabelDetails{Detail: "(x)"},
				Command:      Command{Title: "Trigger", Command: "editor.action.triggerParameterHints"},
			},
			wantKeys: []string{"label", "labelDetails", "command"},
		},
		{
			name: "CompletionList",
			val: CompletionList{
				ItemDefaults: CompletionItemDefaults{CommitCharacters: []string{"."}},
				ApplyKind:    CompletionItemApplyKinds{CommitCharacters: ApplyKindMerge},
				Items:        []CompletionItem{},
			},
			wantKeys: []string{"isIncomplete", "itemDefaults", "applyKind", "items"},
		},
		{
			name: "Diagnostic",
			val: Diagnostic{
				Message:         "unused",
				CodeDescription: CodeDescription{Href: "https://example.com/rule"},
			},
			wantKeys: []string{"range", "message", "codeDescription"},
		},
		{
			name: "Hover",
			val: Hover{
				Contents: Or_ArrMarkedString_MarkedString_MarkupContent{
					Value: MarkupContent{Kind: MarkupKindMarkdown, Value: "doc"},
				},
				Range: Range{
					Start: Position{Line: 0, Character: 0},
					End:   Position{Line: 0, Character: 3},
				},
			},
			wantKeys: []string{"contents", "range"},
		},
		{
			name: "CompletionClientCapabilities",
			val: CompletionClientCapabilities{
				CompletionItem: ClientCompletionItemOptions{SnippetSupport: true},
			},
			wantKeys: []string{"completionItem"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(tc.val)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatalf("json.Unmarshal(%s): %v", b, err)
			}
			for _, k := range tc.wantKeys {
				if _, ok := m[k]; !ok {
					t.Errorf("missing expected key %q in %s", k, b)
				}
			}
		})
	}
}
