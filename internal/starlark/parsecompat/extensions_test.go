package parsecompat

import (
	"strings"
	"testing"

	cstparser "github.com/albertocavalcante/starlark-cst-go/parser"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/bazel-contrib/buildtools/v10/build"
)

func TestExtensionCatalogMetadata(t *testing.T) {
	seenSyntax := map[string]bool{}
	for _, info := range SyntaxExtensions() {
		if info.Name == "" {
			t.Errorf("syntax extension %v has empty Name", info.Extension)
		}
		if seenSyntax[info.Name] {
			t.Errorf("duplicate syntax extension name %q", info.Name)
		}
		seenSyntax[info.Name] = true
		if info.Implementations == "" {
			t.Errorf("syntax extension %q has empty Implementations", info.Name)
		}
		if !strings.HasPrefix(info.Link, "https://") {
			t.Errorf("syntax extension %q has invalid Link %q", info.Name, info.Link)
		}
	}

	seenSemantic := map[string]bool{}
	for _, info := range SemanticExtensions() {
		if info.Name == "" {
			t.Error("semantic extension has empty Name")
		}
		if seenSemantic[info.Name] || seenSyntax[info.Name] {
			t.Errorf("duplicate extension name %q", info.Name)
		}
		seenSemantic[info.Name] = true
		if info.Implementations == "" {
			t.Errorf("semantic extension %q has empty Implementations", info.Name)
		}
		if !strings.HasPrefix(info.Link, "https://") {
			t.Errorf("semantic extension %q has invalid Link %q", info.Name, info.Link)
		}
	}
}

// TestParserExtensionsAreRegistered fails if either the CST parser or
// parsecompat.Parse accepts a non-spec Starlark syntax construct that is not
// listed in SyntaxExtensions, or if SyntaxExtensions contains an entry with no
// parser probe here.
func TestParserExtensionsAreRegistered(t *testing.T) {
	registered := map[cstsyntax.Extension]cstsyntax.ExtensionInfo{}
	for _, info := range SyntaxExtensions() {
		registered[info.Extension] = info
	}

	probes := []struct {
		name string
		src  string
		want cstsyntax.Extension
	}{
		{"type annotation", "def f(x: int) -> str:\n    return \"\"\n", cstsyntax.ExtensionTypes},
		{"ellipsis expression", "x = ...\n", cstsyntax.ExtensionEllipsis},
		{"f-string", "x = f\"{a}\"\n", cstsyntax.ExtensionFString},
		{"positional-only param", "def f(a, /, b):\n    return a + b\n", cstsyntax.ExtensionPositionalOnly},
		{"binary literal", "x = 0b101\n", cstsyntax.ExtensionNumbers},
		{"underscore literal", "x = 1_000\n", cstsyntax.ExtensionNumbers},
		{"tab indentation", "def f():\n\treturn 1\n", cstsyntax.ExtensionTabIndentation},
		{"unknown string escape", "x = \"\\d\"\n", cstsyntax.ExtensionEscapes},
		{"carriage return line ending", "x = 1\ry = 2\r", cstsyntax.ExtensionCarriageReturn},
		{"type alias", "type A = int\n", cstsyntax.ExtensionTypeAlias},
		{"lambda trailing comma", "f = lambda a,: a\n", cstsyntax.ExtensionLambdaComma},
		{"reserved name assert", "assert = 1\n", cstsyntax.ExtensionReservedNames},
		{"while statement", "def f():\n    while False:\n        pass\n", cstsyntax.ExtensionWhile},
	}

	covered := map[cstsyntax.Extension]bool{}
	for _, p := range probes {
		t.Run(p.name, func(t *testing.T) {
			if _, ok := registered[p.want]; !ok {
				t.Fatalf("expected extension %v is not listed in SyntaxExtensions()", p.want)
			}
			parsed := cstparser.ParseFile([]byte(p.src))
			hasErr := false
			for _, d := range parsed.Diagnostics() {
				if d.Severity == cstsyntax.SeverityError {
					hasErr = true
					break
				}
			}
			if hasErr {
				t.Fatalf("CST parser rejected probe %q with diagnostics: %+v", p.name, parsed.Diagnostics())
			}
			uses := cstsyntax.FindExtensions(parsed.Root())
			foundWant := false
			for _, u := range uses {
				if _, ok := registered[u.Extension]; !ok {
					t.Errorf("CST parser reported unlisted extension %v for %q", u.Extension, p.name)
				}
				if u.Extension == p.want {
					foundWant = true
				}
			}
			if !foundWant {
				t.Errorf("CST parser accepted %q without reporting extension %v (got %+v)", p.name, p.want, uses)
			}
			covered[p.want] = true

			// If buildtools/parsecompat also accepts this non-spec construct, it
			// must already be registered in SyntaxExtensions (verified above).
			if _, err := Parse(build.TypeDefault, "test.star", []byte(p.src)); err == nil {
				if _, ok := registered[p.want]; !ok {
					t.Errorf("parsecompat.Parse accepted unlisted extension %q", p.name)
				}
			}
		})
	}

	for ext, info := range registered {
		if !covered[ext] {
			t.Errorf("SyntaxExtensions entry %q (%v) is not exercised by TestParserExtensionsAreRegistered", info.Name, ext)
		}
	}
}
