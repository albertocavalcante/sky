package dialectfile

import (
	"slices"
	"strings"
)

// Implementation is a Starlark interpreter. A host cannot change what it lacks.
type Implementation struct {
	Name string

	// NoSyntax are the options of the setting "syntax" that it never has.
	NoSyntax []string

	// NoBytes says that it has no literals such as b"abc", NoTabs that a line cannot
	// be indented with tabs, ReservesAssert that assert is a keyword and never a name,
	// and NoNames which core names of go.starlark.net it does not have.
	NoBytes        bool
	NoTabs         bool
	ReservesAssert bool
	NoNames        []string
}

// implementations are the interpreters that a dialect can name. The first one is the
// default. The facts are read from the source and not run:
//
//	go    go.starlark.net at the version in go.mod, syntax/options.go
//	java  Bazel 9.3.2, src/main/java/net/starlark/java
//	      while              syntax/Lexer.java 597, a word that the parser never uses
//	      assert             syntax/Lexer.java 571, reserved keyword
//	      top_level_control  syntax/Resolver.java 758 and 853
//	      tabs               syntax/Lexer.java 220
//	      bytes              no token for it in syntax/TokenKind.java
//	      names              not among the methods of eval/MethodLibrary.java
//	rust  starlark-rust 103793e9, starlark_syntax/src/lexer.rs
//	      while              1285, a reserved word
//	      assert             Token::Reserved
//	      tabs               224
var implementations = []Implementation{
	{Name: "go"},
	{
		Name: "java", NoSyntax: []string{"while", "top_level_control"},
		NoBytes: true, NoTabs: true, ReservesAssert: true, NoNames: []string{"bytes", "chr", "ord"},
	},
	{Name: "rust", NoSyntax: []string{"while"}, NoTabs: true, ReservesAssert: true},
}

func findImplementation(name string) (Implementation, bool) {
	i := slices.IndexFunc(implementations, func(im Implementation) bool { return im.Name == name })
	if i < 0 {
		return Implementation{}, false
	}
	return implementations[i], true
}

func implementationNames() string {
	names := make([]string, len(implementations))
	for i, im := range implementations {
		names[i] = im.Name
	}
	return strings.Join(names, ", ")
}
