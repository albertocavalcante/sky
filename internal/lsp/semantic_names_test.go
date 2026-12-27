package lsp

import (
	"slices"
	"testing"
)

// nameToken returns the only token at a position, with columns in UTF-16.
func nameToken(t *testing.T, tokens []SemanticToken, line, col uint32) SemanticToken {
	t.Helper()
	var found []SemanticToken
	for _, tok := range tokens {
		if tok.Line == line && tok.StartChar == col {
			found = append(found, tok)
		}
	}
	if len(found) != 1 {
		t.Fatalf("tokens at %d:%d = %+v, want one", line, col, found)
	}
	return found[0]
}

type wantToken struct{ line, col, typ, mods uint32 }

func checkTokens(t *testing.T, tokens []SemanticToken, want []wantToken) {
	t.Helper()
	for _, w := range want {
		if got := nameToken(t, tokens, w.line, w.col); got.Type != w.typ || got.Modifiers != w.mods {
			t.Errorf("%d:%d = type %s, modifiers %d; want %s, %d", w.line, w.col,
				TokenTypeNames[got.Type], got.Modifiers, TokenTypeNames[w.typ], w.mods)
		}
	}
}

func TestSemanticTokensNames(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		want         []wantToken
	}{
		{"type of the result", "def f(a: int, b: str) -> int:\n    return a\n", []wantToken{
			{0, 9, TokenFunction, ModDefaultLibrary},
			{0, 25, TokenFunction, ModDefaultLibrary},
		}},
		{"type of the result is outside the function", "def f(int) -> int:\n    return int\n", []wantToken{
			{0, 14, TokenFunction, ModDefaultLibrary},
			{1, 11, TokenParameter, 0},
		}},
		{"types in brackets", "def f(a: list[int], *b: dict[str, a.b[set]]) -> list[int] | None:\n    c: list[int] = a\n", []wantToken{
			{0, 9, TokenFunction, ModDefaultLibrary},
			{0, 14, TokenFunction, ModDefaultLibrary},
			{0, 24, TokenFunction, ModDefaultLibrary},
			{0, 29, TokenFunction, ModDefaultLibrary},
			{0, 34, TokenVariable, 0},
			{0, 36, TokenProperty, 0},
			{0, 38, TokenFunction, ModDefaultLibrary},
			{0, 48, TokenFunction, ModDefaultLibrary},
			{0, 53, TokenFunction, ModDefaultLibrary},
			{0, 60, TokenVariable, ModReadonly | ModDefaultLibrary},
			{1, 7, TokenFunction, ModDefaultLibrary},
			{1, 12, TokenFunction, ModDefaultLibrary},
		}},
		{"type alias", "type A = list[int]\ntype B[T] = dict[str, T]\nx = type(A)\n", []wantToken{
			{0, 0, TokenKeyword, 0},
			{0, 5, TokenVariable, ModDeclaration},
			{0, 9, TokenFunction, ModDefaultLibrary},
			{0, 14, TokenFunction, ModDefaultLibrary},
			{1, 0, TokenKeyword, 0},
			{1, 5, TokenVariable, ModDeclaration},
			{1, 7, TokenParameter, ModDeclaration},
			{1, 12, TokenFunction, ModDefaultLibrary},
			{1, 17, TokenFunction, ModDefaultLibrary},
			{1, 22, TokenParameter, 0},
			{2, 4, TokenFunction, ModDefaultLibrary},
			{2, 9, TokenVariable, 0},
		}},
		{"comments inside types", "def f(a: dict[\n    str,  # key\n    int]) -> list[\n    # item\n    int]:\n    b: list[  # one\n        int] = a\ntype A = dict[\n    str,  # k\n    int]\n", []wantToken{
			{1, 10, TokenComment, 0},
			{3, 4, TokenComment, 0},
			{5, 14, TokenComment, 0},
			{8, 10, TokenComment, 0},
		}},
		{"type parameters of a def", "def f[T, U](a: T) -> U:\n    b: T = a\n", []wantToken{
			{0, 6, TokenParameter, ModDeclaration},
			{0, 9, TokenParameter, ModDeclaration},
			{0, 15, TokenParameter, 0},
			{0, 21, TokenParameter, 0},
			{1, 7, TokenParameter, 0},
		}},
		// buildtools refuses these commas.
		{"trailing commas in types", "def f(a: list[\n    int,  # é\n]) -> dict[str, int,]:\n    b: list[int ,] = a\n    return b[1]\ntype A = list[int,\n    # c\n]\n", []wantToken{
			{0, 4, TokenFunction, ModDeclaration | ModDefinition},
			{0, 9, TokenFunction, ModDefaultLibrary},
			{1, 4, TokenFunction, ModDefaultLibrary},
			{1, 10, TokenComment, 0},
			{2, 6, TokenFunction, ModDefaultLibrary},
			{2, 16, TokenFunction, ModDefaultLibrary},
			{3, 4, TokenVariable, ModDeclaration},
			{4, 11, TokenVariable, 0},
			{5, 5, TokenVariable, ModDeclaration},
			{5, 14, TokenFunction, ModDefaultLibrary},
			{6, 4, TokenComment, 0},
		}},
		{"trailing comma behind a byte order mark", "\ufeffx: list[int,] = []\n", []wantToken{
			{0, 9, TokenFunction, ModDefaultLibrary},
		}},
		{"a type in brackets that a parameter hides", "def f(int, a: list[int]):\n    b: list[int] = a\n", []wantToken{
			{0, 19, TokenFunction, ModDefaultLibrary},
			{1, 12, TokenParameter, 0},
		}},
		{"every core function", "set([1])\nchr(1)\nord('a')\nx = set\n", []wantToken{
			{0, 0, TokenFunction, ModDefaultLibrary},
			{1, 0, TokenFunction, ModDefaultLibrary},
			{2, 0, TokenFunction, ModDefaultLibrary},
			{3, 4, TokenFunction, ModDefaultLibrary},
		}},
		{"constants", "x = None\nf(True)\n", []wantToken{
			{0, 4, TokenVariable, ModReadonly | ModDefaultLibrary},
			{1, 2, TokenVariable, ModReadonly | ModDefaultLibrary},
		}},
		{"only the first binding is a declaration", "x = 1\nx = 2\nfor x in y:\n    pass\n", []wantToken{
			{0, 0, TokenVariable, ModDeclaration},
			{1, 0, TokenVariable, 0},
			{2, 4, TokenVariable, 0},
		}},
		{"nested function", "def f(a):\n    def g(b = a):\n        a = b\n        return a\n    return g\n", []wantToken{
			{1, 14, TokenParameter, 0},
			{2, 8, TokenVariable, ModDeclaration},
			{3, 15, TokenVariable, 0},
			{4, 11, TokenFunction, 0},
		}},
		// One column for each UTF-16 unit, but two bytes for é and four for 😀.
		{"offsets behind other characters", "é = '😀'; b = 1\r\ndef f(a): return '😀', é, a, b\r\n", []wantToken{
			{0, 0, TokenVariable, ModDeclaration},
			{0, 10, TokenVariable, ModDeclaration},
			{1, 23, TokenVariable, 0},
			{1, 26, TokenParameter, 0},
			{1, 29, TokenVariable, 0},
		}},
		{"tabs", "def f(a):\n\tif a:\n\t\tb = a\n\treturn f\n", []wantToken{
			{2, 2, TokenVariable, ModDeclaration},
			{2, 6, TokenParameter, 0},
			{3, 8, TokenFunction, 0},
		}},
		// Byte order mark is stripped before buildtools parses, and line 0
		// tokens are shifted past it.
		{"byte order mark", "\ufeffx = 1\ndef f(a): return a\ny = f\n", []wantToken{
			{0, 1, TokenVariable, ModDeclaration},
			{1, 17, TokenParameter, 0},
			{2, 4, TokenFunction, 0},
		}},
		{"byte order mark before type alias", "\ufefftype A = int\n", []wantToken{
			{0, 6, TokenVariable, ModDeclaration},
			{0, 10, TokenFunction, ModDefaultLibrary},
		}},
		{"trailing comma in subscript outside annotation", "x = 1\ny = cast(list[int,], x)\n", []wantToken{
			{0, 0, TokenVariable, ModDeclaration},
			{1, 0, TokenVariable, ModDeclaration},
			{1, 9, TokenFunction, ModDefaultLibrary},
			{1, 14, TokenFunction, ModDefaultLibrary},
			{1, 21, TokenVariable, 0},
		}},
		// Another parser reads the text, and buildtools refuses this name.
		{"cast as a name", "cast = 1\nx = cast\n", []wantToken{
			{0, 0, TokenVariable, ModDeclaration},
			{1, 4, TokenVariable, 0},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkTokens(t, tokenizeContent(tc.source), tc.want)
		})
	}

	t.Run("byte order mark before comment", func(t *testing.T) {
		tokens := tokenizeContent("\ufeff# hello\n")
		want := []SemanticToken{{Line: 0, StartChar: 1, Length: 7, Type: TokenComment}}
		if !slices.Equal(tokens, want) {
			t.Errorf("tokens = %+v, want %+v", tokens, want)
		}
	})
}

// Hosts differ in the core names that they have and in what a name means before the
// file binds it.
func TestSemanticTokensFollowHost(t *testing.T) {
	const source = "bytes(1)\nx = len([])\nlen = 1\ny = len\n"
	bundled := newBundledServer()
	for _, tc := range []struct {
		uri  string
		want []wantToken
	}{
		{"file:///w/a.star", []wantToken{ // a use sees every binding of the file
			{0, 0, TokenFunction, ModDefaultLibrary},
			{1, 4, TokenFunction, 0},
			{3, 4, TokenVariable, 0},
		}},
		{"file:///w/a.bzl", []wantToken{{0, 0, TokenFunction, 0}, {1, 4, TokenFunction, 0}}},
		{"file:///w/BUILD", []wantToken{ // statements run in order
			{0, 0, TokenFunction, 0},
			{1, 4, TokenFunction, ModDefaultLibrary},
			{3, 4, TokenVariable, 0},
		}},
		{"file:///w/BUCK", []wantToken{{0, 0, TokenFunction, ModDefaultLibrary}, {1, 4, TokenFunction, 0}}},
	} {
		t.Run(tc.uri, func(t *testing.T) {
			checkTokens(t, bundled.tokenizeDocument(tc.uri, source, false), tc.want)
		})
	}

	// This one comes from a dialect file, which leaves out set.
	s, _, _, uri := deployProject(t)
	checkTokens(t, s.tokenizeDocument(uri, "set(1)\nlen(1)\nservice(1)\n", false), []wantToken{
		{0, 0, TokenFunction, 0},
		{1, 0, TokenFunction, ModDefaultLibrary},
		{2, 0, TokenFunction, 0},
	})
}
