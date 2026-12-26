package lsp

import (
	"github.com/albertocavalcante/sky/internal/protocol"
)

// Semantic token types - indices into the legend.
// Order matters! These are encoded as integers in LSP responses.
const (
	TokenNamespace uint32 = iota // module names in load()
	TokenType                    // type names
	TokenClass                   // rule definitions
	TokenFunction                // function/macro definitions
	TokenMethod                  // methods on objects
	TokenProperty                // struct fields, rule attributes
	TokenVariable                // local variables
	TokenParameter               // function parameters
	TokenKeyword                 // def, if, for, load, etc.
	TokenString                  // string literals
	TokenNumber                  // numeric literals
	TokenOperator                // +, -, *, /, etc.
	TokenComment                 // # comments
	TokenMacro                   // macro invocations
	TokenDecorator               // @decorator (if applicable)
	TokenLabel                   // host labels
)

// TokenTypeNames maps token types to their LSP legend names (protocol types).
var TokenTypeNames = []string{
	string(protocol.SemanticTokenTypesNamespace),
	string(protocol.SemanticTokenTypesType),
	string(protocol.SemanticTokenTypesClass),
	string(protocol.SemanticTokenTypesFunction),
	string(protocol.SemanticTokenTypesMethod),
	string(protocol.SemanticTokenTypesProperty),
	string(protocol.SemanticTokenTypesVariable),
	string(protocol.SemanticTokenTypesParameter),
	string(protocol.SemanticTokenTypesKeyword),
	string(protocol.SemanticTokenTypesString),
	string(protocol.SemanticTokenTypesNumber),
	string(protocol.SemanticTokenTypesOperator),
	string(protocol.SemanticTokenTypesComment),
	string(protocol.SemanticTokenTypesMacro),
	"decorator", // Custom - not in protocol
	"label",     // Custom type for host labels
}

// Semantic token modifiers - bit flags that can be combined.
const (
	ModDeclaration    uint32 = 1 << iota // where symbol is defined
	ModDefinition                        // def statement
	ModReadonly                          // constants, immutable
	ModStatic                            // module-level
	ModDeprecated                        // marked deprecated
	ModModification                      // assignment target
	ModDocumentation                     // docstrings
	ModDefaultLibrary                    // builtin functions/types
)

// TokenModifierNames maps modifier bits to their LSP legend names (protocol types).
var TokenModifierNames = []string{
	string(protocol.SemanticTokenModifiersDeclaration),
	string(protocol.SemanticTokenModifiersDefinition),
	string(protocol.SemanticTokenModifiersReadonly),
	string(protocol.SemanticTokenModifiersStatic),
	string(protocol.SemanticTokenModifiersDeprecated),
	string(protocol.SemanticTokenModifiersModification),
	string(protocol.SemanticTokenModifiersDocumentation),
	string(protocol.SemanticTokenModifiersDefaultLibrary),
}

// SemanticToken represents a single semantic token before encoding.
type SemanticToken struct {
	Line      uint32 // 0-based line number
	StartChar uint32 // 0-based character offset (in UTF-16 code units for LSP)
	Length    uint32 // token length in characters
	Type      uint32 // token type (index into TokenTypeNames)
	Modifiers uint32 // bitfield of modifiers
}
