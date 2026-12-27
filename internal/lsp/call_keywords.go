package lsp

import (
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/protocol"
)

// callKeywords completes a name at the start of an argument, never an
// expression in its value. Replace the whole word, even after the cursor.
func (s *Server) callKeywords(snap *definitionSnapshot, line, offset int, prefix string) ([]protocol.CompletionItem, error) {
	doc := snap.caller
	text := doc.Content
	call := callContextAt(text, offset)
	if call == nil || call.HasReceiver {
		return nil, nil
	}
	if call.ArgumentIndex != call.Positional+len(call.Keywords) {
		// An earlier *args or **kwargs can fill otherwise available parameters.
		return nil, nil
	}
	start := call.Offset - len(prefix)
	if skipBlank(text, call.ArgumentStart, call.Offset) != start {
		return nil, nil
	}
	end := len(text) - len(strings.TrimLeftFunc(text[call.Offset:], isIdentRune))
	next := skipBlank(text, end, len(text))
	hasEquals := next < len(text) && text[next] == '=' && !strings.HasPrefix(text[next:], "==")
	// At the start of an existing value, don't replace it with a keyword.
	if !hasEquals && start == offset && end > offset {
		return nil, nil
	}
	if !hasEquals && next < len(text) && text[next] != ',' && text[next] != ')' {
		return nil, nil
	}
	later, ok := laterKeywords(text, next)
	if !ok {
		return nil, nil
	}
	sig, _, err := s.sourceCallee(snap, call, line)
	if err != nil || sig == nil {
		return nil, err
	}

	params := parametersOf(sig)
	lines := doc.lineIndex()
	word := protocol.Range{Start: lines.position(start), End: lines.position(end)}
	var items []protocol.CompletionItem
	for i, p := range params.params {
		if i < params.positionalOnly || (i < params.positional && i < call.Positional) ||
			p.Variadic || p.KWArgs || !strings.HasPrefix(p.Name, prefix) ||
			slices.Contains(call.Keywords, p.Name) || slices.Contains(later, p.Name) {
			continue
		}
		label := p.Name + "="
		insert := label
		if hasEquals {
			insert = p.Name
		}
		items = append(items, protocol.CompletionItem{
			Label:    label,
			Kind:     protocol.CompletionItemKindField,
			Detail:   "Keyword argument of " + sig.Name,
			TextEdit: protocol.Or_InsertReplaceEdit_TextEdit{Value: protocol.TextEdit{Range: word, NewText: insert}},
		})
	}
	return items, nil
}

// laterKeywords stops at this call's closing paren. Inserting a keyword
// before a positional argument would make the call invalid. Unpacking can
// also supply names that aren't visible here.
func laterKeywords(text string, start int) ([]string, bool) {
	var names []string
	var stack []byte
	lambda := false
	for i := start; i < len(text); {
		if next, _, trivia := skipCompletionTrivia(text, i, len(text)); trivia {
			i = next
			continue
		}
		if len(stack) == 0 {
			if n := lambdaAt(text, i, len(text)); n > 0 {
				lambda = true
				i += n
				continue
			}
		}
		switch ch := text[i]; ch {
		case '(', '[', '{':
			stack = append(stack, closingBracket(ch))
		case ')', ']', '}':
			if len(stack) == 0 {
				return names, ch == ')'
			}
			if stack[len(stack)-1] != ch {
				return nil, false
			}
			stack = stack[:len(stack)-1]
		case ':':
			if len(stack) == 0 {
				lambda = false
			}
		case ',':
			if len(stack) == 0 && !lambda {
				j := skipBlank(text, i+1, len(text))
				if j == len(text) || text[j] == ')' {
					return names, true
				}
				name, _ := argumentStart(text, j, len(text))
				if name == "" {
					return nil, false
				}
				names = append(names, name)
			}
		}
		i++
	}
	return names, len(stack) == 0
}
