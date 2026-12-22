package formatter_test

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// Every rewrite of the default engine, in files of Bazel and in others. In the
// others a load runs where it stands, and only the layout may change.
func TestRewritesOutsideBazel(t *testing.T) {
	for _, tc := range []struct {
		name, src    string
		plain, bazel string // the same as src if empty
	}{
		{"loadTop", "a()\n\nload(\"m\", \"b\")\n\nb()\n", "", "load(\"m\", \"b\")\n\na()\n\nb()\n"},
		{"loadTop in Tiltfile", "repo(name = \"mine\")\nload(\"ext://foo\", \"foo\")\nfoo()\n", "repo(name = \"mine\")\n\nload(\"ext://foo\", \"foo\")\n\nfoo()\n", "load(\"ext://foo\", \"foo\")\n\nrepo(name = \"mine\")\n\nfoo()\n"},
		{"sortLoadStatements", "load(\"n\", \"b\")\nload(\"m\", \"a\")\n", "", "load(\"m\", \"a\")\nload(\"n\", \"b\")\n"},
		{"sameOriginLoad", "load(\"m\", \"a\")\nload(\"n\", \"b\")\nload(\"m\", \"c\")\n", "", "load(\"m\", \"a\", \"c\")\nload(\"n\", \"b\")\n"},
		{"loadsort", "load(\"m\", \"b\", \"a\", d = \"c\")\n", "", "load(\"m\", \"a\", \"b\", d = \"c\")\n"},
		{"listsort", "x = [\n    # keep sorted\n    \"b\",\n    \"a\",\n    \"b\",\n]\n", "", "x = [\n    # keep sorted\n    \"a\",\n    \"b\",\n]\n"},
		{"reorderarguments", "f(*a(), b = c())\n", "", "f(b = c(), *a())\n"},
		{"callsort", "f(b = c(), a = d())\n", "", ""},
		{"label", "f(deps = [\"//a:a\", \"//b\" + \":c\"])\n", "", ""},
		{"listsort of an argument", "f(deps = [\"b\", \"a\"])\n", "", ""},
		{"removeParens", "x = (a)\n", "", ""},
		{"multiplus", "x = a + [\n    b,\n] + c\n", "", ""},
		{"useRepoPositionalsSort", "use_repo(e, \"b\", \"a\")\n", "", ""},
		{"formatdocstrings", "def f():\n  \"\"\"a\n\n  b\n    c\n  \"\"\"\n", "def f():\n    \"\"\"a\n\n    b\n      c\n    \"\"\"\n", "def f():\n    \"\"\"a\n\n    b\n      c\n    \"\"\"\n"},
		{"editoctal", "x = 0644\n", "x = 0o644\n", "x = 0o644\n"},
		{"editfloat", "x = [.5, 1.5E+3, 00.5]\n", "x = [0.5, 1.5e3, 00.5]\n", "x = [0.5, 1.5e3, 00.5]\n"},
		{"collapseEmpty", "f(\n)\n", "f()\n", "f()\n"},
		{"elif", "if a:\n    b()\nelse:\n    if c:\n        d()\n    else:\n        if e:\n            f()\n", "if a:\n    b()\nelif c:\n    d()\nelif e:\n    f()\n", "if a:\n    b()\nelif c:\n    d()\nelif e:\n    f()\n"},
		{"elif with else", "if a:\n    b()\nelse:\n    if c:\n        d()\n    else:\n        e()\n", "if a:\n    b()\nelif c:\n    d()\nelse:\n    e()\n", "if a:\n    b()\nelif c:\n    d()\nelse:\n    e()\n"},
		{"else if", "if a:\n    b()\nelse if c:\n    d()\n", "if a:\n    b()\nelif c:\n    d()\n", "if a:\n    b()\nelif c:\n    d()\n"},
		{"comment between else and if", "if a:\n    b()\nelse:\n    # why\n    if c:\n        d()\n", "", ""},
		{"comment after else", "if a:\n    b()\nelse:  # why\n    if c:\n        d()\n", "", ""},
		{"docstring after def", "def f(): \"\"\"a\n  b\"\"\"\n", "def f():\n    \"\"\"a\nb\"\"\"\n", "def f():\n    \"\"\"a\nb\"\"\"\n"},
		{"suites on one line", "if a: b(); c();\nelse: pass\n", "if a:\n    b()\n    c()\nelse:\n    pass\n", "if a:\n    b()\n    c()\nelse:\n    pass\n"},
		{"continued line with CRLF", "local(\"\"\"docker build \\\r\n  .\"\"\")\r\n", "local(\"\"\"docker build \\\n  .\"\"\")\n", "local(\"\"\"docker build \\\n  .\"\"\")\n"},
		{"string in a suite on one line", "if a: \"%s  %s\" % f()\n", "if a:\n    \"%s  %s\" % f()\n", "if a:\n    \"%s  %s\" % f()\n"},
		{"string in a suite that is not a docstring", "if a:\"\"\"d\n\td\"\"\"\n", "if a:\n    \"\"\"d\n\td\"\"\"\n", "if a:\n    \"\"\"d\n\td\"\"\"\n"},
		{"docstring with a joined line", "def f():\n  \"\"\"D.\n\n  a \\\n  b\n  \"\"\"\n", "def f():\n    \"\"\"D.\n\n    a \\\n    b\n    \"\"\"\n", "def f():\n    \"\"\"D.\n\n    a \\\n    b\n    \"\"\"\n"},
		{"quotes and commas", "x = ['a',\n 1]\n", "x = [\n    \"a\",\n    1,\n]\n", "x = [\n    \"a\",\n    1,\n]\n"},
		{"not", "x = not a in b\ny = not not a not  in b\n", "x = not a in b\ny = not not a not in b\n", "x = not a in b\ny = not not a not in b\n"},
		{"division", "x = a / b // c\n", "", ""},
		{"unused load", "load(\"m\", \"a\")\n", "", ""},
		{"statements on a line", "a(); b()\n", "a()\nb()\n", "a()\nb()\n"},
	} {
		for kind, want := range map[filekind.Kind]string{
			filekind.KindStarlark: tc.plain,
			filekind.KindSkyI:     tc.plain,
			filekind.KindUnknown:  tc.plain,
			filekind.KindBzl:      tc.bazel,
			filekind.KindScl:      tc.bazel,
			filekind.KindBzlBuck:  tc.bazel,
		} {
			t.Run(tc.name+"/"+string(kind), func(t *testing.T) {
				if want == "" {
					want = tc.src
				}
				out, err := checkIdempotent(t, formatter.Buildtools, []byte(tc.src), kind)
				if err != nil || string(out) != want {
					t.Fatalf("got\n%s(%v)\nwant\n%s", out, err, want)
				}
			})
		}
	}
}
