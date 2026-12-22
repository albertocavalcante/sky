package formatter_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

var fstringKinds = []filekind.Kind{filekind.KindBzl, filekind.KindBUCK, filekind.KindBzlBuck, filekind.KindStarlark}

// The CST engine changes nothing in an f-string.
func TestCSTFStrings(t *testing.T) {
	for src, want := range map[string]string{
		"X = f\"a  {b}  \"   \n":                         "X = f\"a  {b}  \"\n",
		"X = f'''a  \n\n\n\n {b[\"c\"]}  \n'''  \n":      "X = f'''a  \n\n\n\n {b[\"c\"]}  \n'''\n",
		"X = 1   \nY = f\"{d[\"k\"]}\"\n":                "X = 1\nY = f\"{d[\"k\"]}\"\n",
		"X = f\"\"\"a {\"\"\"b  \n\n\n\n\"\"\"}\"\"\"\n": "X = f\"\"\"a {\"\"\"b  \n\n\n\n\"\"\"}\"\"\"\n",
	} {
		for _, kind := range fstringKinds {
			got, err := formatter.CST.Format([]byte(src), "a.bzl", kind)
			if err != nil || string(got) != want {
				t.Errorf("%s %q: got %q (%v), want %q", kind, src, got, err, want)
			}
		}
	}
}

// The CST parser ends an f-string in single quotes at a line break, also inside the
// braces, so it can take the rest for code. Then the engine must refuse the file.
func TestCSTRefusesToChangeFStrings(t *testing.T) {
	for _, src := range []string{
		"x(f'{ fr'{ a # }\n}'!=1}a !'  )\n",
		"x(  f'{ (a\n) # }\n}'  )\n", // the output has as many f-strings
	} {
		for _, kind := range []filekind.Kind{filekind.KindBzl, filekind.KindBUCK, filekind.KindBzlBuck} {
			got, err := formatter.CST.Format([]byte(src), "a.bzl", kind)
			if !errors.Is(err, formatter.ErrInvalidFormattedOutput) {
				t.Errorf("%s: %q: got %q (%v)", kind, src, got, err)
			}
		}
	}
}

func TestBuildtoolsRefusesFStrings(t *testing.T) {
	for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.Default} {
		for _, kind := range fstringKinds {
			_, err := engine.Format([]byte("X  =  f\"a\"\n"), "a.bzl", kind)
			if err == nil || !strings.Contains(err.Error(), "buildtools cannot read f-strings") {
				t.Errorf("%s %s: got %v", engine.Name(), kind, err)
			}
		}
	}
}
