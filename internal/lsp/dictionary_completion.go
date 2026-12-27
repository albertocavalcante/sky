package lsp

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/members"
)

// dictionaryKeyCompletions edits only the contents of a closed, single-line
// index string. Keep ordinary strings and comments off the CST and HIR path.
func (s *Server) dictionaryKeyCompletions(doc *Document, start, cursor int) []protocol.CompletionItem {
	text := doc.Content
	if text[start] == '#' || !strings.HasSuffix(strings.TrimRightFunc(text[:start], unicode.IsSpace), "[") {
		return nil
	}
	quote := text[start : start+1]
	if strings.HasPrefix(text[start:], strings.Repeat(quote, 3)) {
		return nil
	}
	next, unfinished, _ := skipCompletionTrivia(text, start, len(text))
	if unfinished || next <= cursor || text[next-1] != text[start] || strings.ContainsAny(text[start:next], "\r\n") {
		return nil
	}
	// A split escape can decode on its own (for example, part of an octal
	// escape). Require both sides to reconstruct the original key.
	current, ok := syntax.Unquote(text[start:next])
	if !ok {
		return nil
	}
	prefix, ok := syntax.Unquote(text[start:cursor] + quote)
	if !ok {
		return nil
	}

	suffix, ok := syntax.Unquote(quote + text[cursor:next])
	if !ok || prefix+suffix != current {
		return nil
	}

	src := withoutBOM(text)
	keys := members.DictionaryKeys([]byte(src), start-(len(text)-len(src)), s.hostFor(doc.URI))
	if len(keys) == 0 {
		return nil
	}
	slices.Sort(keys)
	lines := doc.lineIndex()
	word := protocol.Range{Start: lines.position(start + 1), End: lines.position(next - 1)}
	var items []protocol.CompletionItem
	for _, key := range slices.Compact(keys) {
		// A completion label must be visible and fit on a single line.
		if strings.TrimSpace(key) == "" || !strings.HasPrefix(key, prefix) || !utf8.ValidString(key) || strings.IndexFunc(key, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			continue
		}
		value := strconv.Quote(key)
		value = value[1 : len(value)-1]
		if quote == "'" {
			value = strings.ReplaceAll(value, "'", "\\'")
		}
		items = append(items, protocol.CompletionItem{
			Label: key, Kind: protocol.CompletionItemKindValue,
			TextEdit: protocol.Or_InsertReplaceEdit_TextEdit{Value: protocol.TextEdit{Range: word, NewText: value}},
		})
	}
	return items
}
