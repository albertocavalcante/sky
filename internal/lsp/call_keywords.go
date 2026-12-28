package lsp

import (
	"slices"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/members"
)

// callKeywords completes a name at the start of an argument, never an
// expression in its value. Replace the whole word, even after the cursor.
func (s *Server) callKeywords(snap *definitionSnapshot, line, offset int, prefix string, modules []builtins.TypeDef) ([]protocol.CompletionItem, error) {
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
	if err != nil {
		return nil, err
	}
	name := call.FunctionName
	var params callParameters
	if sig != nil {
		name = sig.Name
		params = parametersOf(sig)
	} else {
		if call.Positional != 0 {
			return nil, nil
		}
		params.params = s.ruleKeywords(doc, call, modules)
	}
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
			Detail:   "Keyword argument of " + name,
			TextEdit: protocol.Or_InsertReplaceEdit_TextEdit{Value: protocol.TextEdit{Range: word, NewText: insert}},
		})
	}
	return items, nil
}

// A rule has no function signature. Supply keyword-only candidates to the
// same argument and edit checks without changing signature help.
func (s *Server) ruleKeywords(doc *Document, call *callContext, modules []builtins.TypeDef) []builtins.Param {
	p, ok := s.providerFor(doc.URI).(builtins.EnvironmentProvider)
	if !ok {
		return nil
	}
	dialect, kind := s.getDialectAndKind(doc.URI)
	env, ok := p.Environment(dialect, kind)
	if !ok || env.RuleFactory.Name == "" || !strings.Contains(doc.Content, env.RuleFactory.Name) {
		return nil
	}
	src := withoutBOM(doc.Content)
	start := call.NameOffset - (len(doc.Content) - len(src))
	if start < 0 {
		return nil
	}
	span := syntax.Span{Start: start, End: start + len(call.FunctionName)}
	fields := members.RuleAttributes([]byte(src), span, env, modules)
	var params []builtins.Param
	for _, field := range fields {
		if !isValidIdentifier(field.Name) || (field.Name == "assert" && env.Syntax.ReservesAssert) {
			return nil
		}
		params = append(params, builtins.Param{Name: field.Name})
	}
	return params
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
