package lsp

import (
	"slices"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// nameKind is what highlighting needs to know about a name.
type nameKind int

const (
	otherName     nameKind = iota // a variable, a loaded name, or unknown
	declaration                   // the first place that binds a variable
	parameter                     // a use of a parameter
	function                      // a use of a function of this file
	coreConstant                  // such as None
	coreFunction                  // such as len
	hostNamespace                 // such as native
)

// documentNames tells what the names of a document refer to. The answers come from
// starlark-hir-go, which reads the text with its own parser. Both parsers count
// bytes, so a name has one offset. Only a byte order mark is part of the first name
// for buildtools, and unknown to the other parser, which gets the text behind it.
type documentNames struct {
	lines *lineIndex
	rules builtins.SemanticRules
	model *hir.Model
	bom   int // the size of the byte order mark
}

func newDocumentNames(content string, host hir.Host, rules builtins.SemanticRules, lines *lineIndex) *documentNames {
	model, bom := documentModel(content, host)
	return &documentNames{lines, rules, model, bom}
}

func documentModel(content string, host hir.Host) (*hir.Model, int) {
	text := withoutBOM(content)
	tree := parser.ParseFile([]byte(text))
	file, _ := ast.AsFile(tree.Root())
	return hir.New(file, "", host), len(content) - len(text)
}

func (n *documentNames) kind(ident *build.Ident) nameKind {
	at := max(ident.NamePos.Byte-n.bom, 0)
	symbol, known := n.model.SymbolAt(syntax.Span{Start: at, End: at})
	if known && symbol.Kind != hir.SymbolBuiltin {
		if first, ok := n.model.Definition(symbol); ok && first.Span.Start == at {
			return declaration
		}
		switch symbol.Kind {
		case hir.SymbolParam:
			return parameter
		case hir.SymbolFunction:
			return function
		}
		return otherName
	}
	switch {
	case known && builtins.IsCoreConstant(ident.Name):
		return coreConstant
	case known && builtins.IsCoreFunction(ident.Name):
		return coreFunction
	case slices.Contains(n.rules.Namespaces, ident.Name):
		return hostNamespace
	}
	return otherName
}
