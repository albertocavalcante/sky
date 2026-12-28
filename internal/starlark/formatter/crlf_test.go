package formatter_test

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// A file with the line breaks of Windows and continued lines is formatted like
// the same file with "\n". Line breaks in strings stay as they are.
func TestEnginesFormatCRLFContinuations(t *testing.T) {
	for _, src := range []string{
		"x = 1 + \\\n    2\n",
		"x=1 + \\\n    2\ny=a and \\\n    b\n",
		"def f():\n    return a or \\\n        b\n",
		"x = (a if b  # c\n    else d) + \\\n    e\n",
	} {
		crlf := strings.ReplaceAll(src, "\n", "\r\n")
		for _, k := range propertyKinds {
			for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
				want, err := engine.Format([]byte(src), k.path, k.kind)
				if err != nil {
					t.Fatalf("%q, %s, %s: %v", src, k.kind, engine.Name(), err)
				}
				got, err := engine.Format([]byte(crlf), k.path, k.kind)
				if err != nil {
					t.Errorf("%q, %s, %s: %v", crlf, k.kind, engine.Name(), err)
				} else if strings.ReplaceAll(string(got), "\r\n", "\n") != string(want) {
					t.Errorf("%q, %s, %s: got %q, want %q", crlf, k.kind, engine.Name(), got, want)
				}
			}
		}
	}
}

// The line continuation in the code changes nothing about how the line breaks in
// a string come out.
func TestEnginesKeepCRLFInStrings(t *testing.T) {
	const literal = "\"\"\"a\r\nb\\\r\nc\"\"\""
	for _, k := range propertyKinds {
		for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
			want, err := engine.Format([]byte("x = "+literal+" + d\r\n"), k.path, k.kind)
			if err != nil {
				t.Fatalf("%s, %s: %v", k.kind, engine.Name(), err)
			}
			got, err := engine.Format([]byte("x = "+literal+" + \\\r\n    d\r\n"), k.path, k.kind)
			value, _, _ := strings.Cut(string(want), " + ")
			if err != nil || !strings.HasPrefix(string(got), value+" + ") || !strings.Contains(value, "a\r\nb") {
				t.Errorf("%s, %s: got %q (%v), want the string of %q", k.kind, engine.Name(), got, err, want)
			}
		}
	}
}

// The default engine refuses these, or keeps what the string or comment says.
func TestBuildtoolsKeepsContentAfterLoneCR(t *testing.T) {
	for _, src := range []string{
		"x = \"a\r \\\r\nb\"\r\n",
		"# a\r b \\\r\nx=1\r\n",
	} {
		content := src[:strings.LastIndex(src, "\\\r\n")+1]
		for _, k := range propertyKinds {
			got, err := formatter.Buildtools.Format([]byte(src), k.path, k.kind)
			if err == nil && !strings.Contains(string(got), content) {
				t.Errorf("%q, %s: got %q", src, k.kind, got)
			}
		}
	}
}
