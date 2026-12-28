package lsp

import (
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/mdfence"
	"github.com/albertocavalcante/sky/internal/protocol"
)

type keywordDoc struct{ text, example string }

// keywordDocs summarizes the statement keywords as the Starlark spec has them:
// https://github.com/bazelbuild/starlark/blob/master/spec.md#statements
var keywordDocs = map[syntax.Kind]keywordDoc{
	syntax.KindDef: {
		"Defines a function and binds it to a name. The indented block is its body.",
		"def greet(name, punctuation = \"!\"):\n    return \"Hello, \" + name + punctuation",
	},
	syntax.KindIf: {
		"Runs a block only when a condition is true. `elif` and `else` add other branches. " +
			"`if` also filters a comprehension and chooses between two values, as in `a if ok else b`.\n\n" +
			"The Starlark spec allows the statement only inside a function. Some hosts also accept it at top level.",
		"def sign(x):\n    if x < 0:\n        return -1\n    elif x > 0:\n        return 1\n    else:\n        return 0",
	},
	syntax.KindFor: {
		"Repeats a block once for each element of an iterable, assigning the element to the loop variables. " +
			"`for` also builds lists and dicts in comprehensions.\n\n" +
			"The Starlark spec allows the statement only inside a function. Some hosts also accept it at top level.",
		"def total(pairs):\n    result = 0\n    for _, count in pairs:\n        result += count\n    return result",
	},
	syntax.KindReturn: {
		"Ends a function call and gives a value to the caller. Without a value the result is `None`. " +
			"Several values separated by commas are returned as a tuple.",
		"def bounds(items):\n    return min(items), max(items)",
	},
	syntax.KindBreak: {
		"Ends the innermost `for` loop. It is an error outside a loop.",
		"def first_negative(items):\n    found = None\n    for x in items:\n        if x < 0:\n            found = x\n            break\n    return found",
	},
	syntax.KindContinue: {
		"Skips to the next iteration of the innermost `for` loop. It is an error outside a loop.",
		"def positives(items):\n    result = []\n    for x in items:\n        if x <= 0:\n            continue\n        result.append(x)\n    return result",
	},
	syntax.KindPass: {
		"Does nothing. Use it where a statement is required, such as an empty function body.",
		"def noop():\n    pass",
	},
	syntax.KindLoad: {
		"Imports names from another module. The first string names the module, and the host application " +
			"decides what it means. Each following string names a value to import, and `local = \"name\"` " +
			"imports it under another name. Names that start with `_` cannot be loaded, " +
			"and `load` cannot appear inside a function.",
		"load(\"lib.star\", \"greet\", hi = \"hello\")",
	},
}

// keywordHover describes the statement keyword under the cursor. It reads only
// tokens, so it also answers while the file does not parse.
func keywordHover(doc *Document, word string, pos protocol.Position) *protocol.Hover {
	offset := positionToOffset(doc.Content, int(pos.Line), int(pos.Character))
	start := len(strings.TrimRightFunc(doc.Content[:offset], isIdentRune))
	src := withoutBOM(doc.Content)
	bom := len(doc.Content) - len(src)

	tokens, _ := lexer.Lex([]byte(src))
	var previous syntax.Kind
	for _, token := range tokens {
		help, ok := keywordDocs[token.Kind]
		if ok && token.Span.Start == start-bom && token.Text == word && previous != syntax.KindDot {
			lines := doc.lineIndex()
			return markdownHover(mdfence.Starlark(word)+"\n"+help.text+"\n\n"+mdfence.Starlark(help.example),
				protocol.Range{Start: lines.position(start), End: lines.position(start + len(word))})
		}
		previous = token.Kind
	}
	return nil
}
