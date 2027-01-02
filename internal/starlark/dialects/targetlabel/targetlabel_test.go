package targetlabel

import (
	"strings"
	"testing"
)

func TestLabels(t *testing.T) {
	type read func(string) (Label, error)
	hosts := map[string]read{"bazel": Bazel, "buck2": Buck2}
	tests := []struct {
		label        string
		bazel, buck2 bool
	}{
		{"//:hello", true, true},
		{"//pkg/sub:hello", true, true},
		{"//pkg:sub/file.txt", true, true},
		{"//pkg:a+b", true, true},
		{"//pkg:a=b", true, true},
		{"//pkg:a~b@1,2!$", true, true},
		{"//pk+g:x", true, true},
		{"//pkg:-x", true, true},
		{"//pkg:....", true, true},
		{"//pkg:a/...", true, true}, // "..." is a pattern only in a package

		{"//pkg:a b", true, false},
		{"//pkg:a(b)", true, false},
		{"//pkg:a[b]", true, false}, // the output of a target in Buck2
		{"//pkg:é", true, false},
		{"//pkg:all", false, true},
		{"//pkg:all-targets", false, true},
		{"//pkg:*", false, false},
		{"cell//pkg:x", false, true},
		{"//é:x", false, false},

		{"", false, false},
		{"hello", false, false},
		{":hello", false, false},
		{"//pkg", false, false},
		{"//pkg:", false, false},
		{"//...", false, false},
		{"//pkg/...", false, false},
		{"//pkg/...:x", false, false},
		{"//pkg:...", false, false},
		{"//a/../b:c", false, false},
		{"//a//b:c", false, false},
		{"///a:c", false, false},
		{"//a/:c", false, false},
		{"//a:../c", false, false},
		{"//a:b/./c", false, false},
		{"//a:/b", false, false},
		{"//a:b/", false, false},
		{"//a:b/.", false, false},
		{"//a:b:c", false, false},
		{"//a:b //a:c", false, false},
		{`//a:b" + "//a:c`, false, false},
		{`//a:b\c`, false, false},
		{"//a:b\n", false, false},
		{"-c//a:b", false, false},
		{"@file", false, false},
		{"@repo//a:b", false, false},
		{"@//a:b", false, false},
		{"deps(//a:b)", false, false},
		{"//a:\xff", false, false},
	}
	for _, tc := range tests {
		for host, want := range map[string]bool{"bazel": tc.bazel, "buck2": tc.buck2} {
			label, err := hosts[host](tc.label)
			if (err == nil) != want {
				t.Errorf("%s %q: error %v, want valid %t", host, tc.label, err, want)
			}
			if err == nil && label.String() != tc.label {
				t.Errorf("%s %q: String() = %q", host, tc.label, label)
			}
		}
	}
}

func TestBazelProvider(t *testing.T) {
	for text, want := range map[string]bool{
		"//:rules.bzl%Info":        true,
		"//p/q:sub/rules.bzl%Info": true,
		"//p%q:rules.bzl%_Info2":   true,
		`//p:a"b.bzl%Info`:         false,
		`//p:a\b.bzl%Info`:         false,
		"//p:a\nb.bzl%Info":        false,
		"//p:\xff.bzl%Info":        false,
		"//:rules.bzl":             false,
		"//:rules.bzl%":            false,
		"//:rules.bzl%2":           false,
		"//:rules.bzl%a.b":         false,
		"//:rules.txt%Info":        false,
		"@r//:rules.bzl%Info":      false,
		"Info":                     false,
	} {
		if err := BazelProvider(text); (err == nil) != want {
			t.Errorf("%q: error %v, want valid %t", text, err, want)
		}
	}
}

func TestQuery(t *testing.T) {
	for text, want := range map[string]string{
		"//p_1/q.r:a-b": "//p_1/q.r:a-b",
		"//p:a+b":       `"//p:a+b"`,
		"//p:a=b":       `"//p:a=b"`,
	} {
		label, err := Buck2(text)
		if got := label.Query(); err != nil || got != want {
			t.Errorf("%s: got %s, %v, want %s", text, got, err, want)
		}
	}
}

// Whatever the parsers accept stays one word of a query.
func FuzzQuery(f *testing.F) {
	f.Add(`//a:b"+"//a:c`)
	f.Add("//pkg:a+b")
	f.Add("//pkg:sub/a-b_1.txt")
	f.Add("//pkg:a%&#!;<>?{|}`b")
	f.Fuzz(func(t *testing.T, text string) {
		for _, read := range []func(string) (Label, error){Bazel, Buck2} {
			label, err := read(text)
			if err != nil {
				continue
			}
			query := label.Query()
			if inner, quoted := strings.CutPrefix(query, `"`); quoted {
				if inner, quoted = strings.CutSuffix(inner, `"`); !quoted || inner != text || strings.Contains(inner, `"`) {
					t.Errorf("%q: query %q", text, query)
				}
			} else if query != text || strings.ContainsFunc(text, needsQuotes) {
				t.Errorf("%q: query %q needs quotes", text, query)
			}
		}
	})
}

// needsQuotes lists what is safe, so a character that nobody thought of needs quotes.
func needsQuotes(r rune) bool {
	switch {
	case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9':
		return false
	}
	return !strings.ContainsRune("_./:-", r)
}
