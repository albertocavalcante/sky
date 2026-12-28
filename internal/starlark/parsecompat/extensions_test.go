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

// TestParserExtensionsAreRegistered checks the listed CST extension probes.
// It cannot detect a new construct that is absent from this finite corpus.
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
		})
	}

	for ext, info := range registered {
		if !covered[ext] {
			t.Errorf("SyntaxExtensions entry %q (%v) is not exercised by TestParserExtensionsAreRegistered", info.Name, ext)
		}
	}
}

// TestKnownNonSpecSyntax uses examples independent of the CST detector. A
// parser accepting a listed non-spec construct requires matching metadata.
// This finite corpus does not discover new grammar on its own.
func TestKnownNonSpecSyntax(t *testing.T) {
	registered := map[string]bool{}
	for _, info := range SyntaxExtensions() {
		registered[info.Name] = true
	}
	for _, info := range SupplementalSyntaxExtensions() {
		if info.Name == "" || registered[info.Name] || info.Status == "" || info.Implementations == "" || !strings.HasPrefix(info.Link, "https://") {
			t.Errorf("invalid supplemental metadata: %+v", info)
		}
		registered[info.Name] = true
	}
	probes := []struct {
		name      string
		src       string
		extension string
	}{
		{"line joining", "x = 1 + \\\n    2\n", "line-joining"},
		{"type annotation", "def f(x: int):\n    pass\n", "types"},
		{"f-string", "x = f\"{a}\"\n", "f-strings"},
		{"positional-only parameter", "def f(a, /):\n    pass\n", "positional-only-parameters"},
		{"tab indentation", "def f():\n\tpass\n", "tab-indentation"},
		{"unsupported class statement", "class A:\n    pass\n", ""},
		{"unsupported import statement", "import os\n", ""},
	}
	for _, p := range probes {
		t.Run(p.name, func(t *testing.T) {
			parsed := cstparser.ParseFile([]byte(p.src))
			cstAccepted := true
			for _, d := range parsed.Diagnostics() {
				if d.Severity == cstsyntax.SeverityError {
					cstAccepted = false
				}
			}
			_, err := Parse(build.TypeDefault, "test.star", []byte(p.src))
			for parser, accepted := range map[string]bool{"CST": cstAccepted, "parsecompat": err == nil} {
				if p.name == "line joining" && !accepted {
					t.Errorf("%s unexpectedly rejected line joining", parser)
				}
				if accepted && (p.extension == "" || !registered[p.extension]) {
					t.Errorf("%s accepted unregistered non-spec syntax %q (extension %q)", parser, p.name, p.extension)
				}
			}
		})
	}
}
