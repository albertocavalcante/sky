package skyconfig

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// The decoder needs memory for the number of keys times their depth, so a small
// file could exhaust it. Real settings are three levels deep.
func TestTOMLNestingIsBounded(t *testing.T) {
	deep := func(open, inner, end string) string {
		return "x = " + strings.Repeat(open, 9) + inner + strings.Repeat(end, 9) + "\n"
	}
	const brackets = "[[[[[[[[[[{{{{{{{{{{a.b.c.d.e.f.g.h.i.j.k"
	for _, tc := range []struct {
		name, content string
		rejected      bool
	}{
		{"inline tables", deep("{a = ", "1", "}"), true},
		{"arrays", deep("[", "1", "]"), true},
		{"arrays over lines", deep("[\n", "1", "\n]"), true},
		{"mixed", "x = " + strings.Repeat("[{a = ", 5) + "1" + strings.Repeat("}]", 5), true},
		{"dotted key", "a.b.c.d.e.f.g.h.i.j = 1\n", true},
		{"dotted key with spaces and quotes", `a . "b" . 'c' . d . e . f . g . h . i . j = 1`, true},
		{"dotted key in a table", "x = {a.b.c.d.e.f.g.h.i.j = 1}\n", true},
		{"table header", "[a.b.c.d.e.f.g.h.i.j]\n", true},
		{"array of tables", "[[a.b.c.d.e.f.g.h.i.j]]\n", true},
		{"after an escaped quote", "s = \"\\\"\"\n" + deep("[", "1", "]"), true},
		{"after an escaped backslash", `s = "\\"` + "\n" + deep("[", "1", "]"), true},
		{"after quotes that end a string", `s = """a"""""` + "\n" + deep("[", "1", "]"), true},
		{"on the line of such a string", `x = ["""a"""", ` + deep("[", "1", "]")[4:], true},
		{"on the line of an escaped quote", `x = ["\"", ` + deep("[", "1", "]")[4:], true},
		{"on the line of a raw backslash", `x = ['\', ` + deep("[", "1", "]")[4:], true},
		{"next to closed values", "x = " + strings.Repeat("[[1], ", 9) + strings.Repeat("]", 9), true},
		{"after a comment", "# \" ''' \"\"\"\n" + deep("[", "1", "]"), true},

		{"comment", "# " + brackets + "\n[lint]\n", false},
		{"string", `[lint]` + "\ndisable = [\"" + brackets + "\", '" + brackets + "']\n", false},
		{"multiline strings", "[lint]\ndisable = [\"\"\"\n" + brackets + "\\\"\"\"\", '''\n" + brackets + "''']\n", false},
		{"many flat items", "[lint]\ndisable = [" + strings.Repeat("'a.b', ", 50) + "]\nenable = []\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sky.toml")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := LoadTOMLConfig(path)
			if tc.rejected != (err != nil && strings.Contains(err.Error(), "nested too deeply")) || !tc.rejected && err != nil {
				t.Errorf("error %v, want too deep: %v", err, tc.rejected)
			}
		})
	}
}

// Whatever the scan accepts must be shallow for the decoder too, however
// strings, comments and brackets are combined.
func TestNestingScanAgreesWithDecoder(t *testing.T) {
	tokens := []string{"a", "b", ".", ".", "=", " = ", "[", "[", "]", "{", "}", ",", "\n", "\n", "#", `"`, `'`, `"""`, `'''`, `\`, `\"`, `""`, "1", "x = [", "y = {z = ", "\r\n"}
	rng := rand.New(rand.NewPCG(1, 2))
	decoded := 0
	for range 200_000 {
		var b strings.Builder
		for range 1 + rng.IntN(14) {
			b.WriteString(tokens[rng.IntN(len(tokens))])
		}
		// A deep value after the random text: seen by both or by neither.
		text := b.String() + "\nq = " + strings.Repeat("[", maxNesting+1) + strings.Repeat("]", maxNesting+1) + "\n"
		var got map[string]any
		if _, err := toml.Decode(text, &got); err != nil {
			continue
		}
		decoded++
		if _, deep := got["q"]; deep && checkNesting(text) == nil {
			t.Fatalf("accepted a deep value in %q", text)
		} else if !deep && strings.Contains(fmt.Sprint(got), strings.Repeat("[", maxNesting+2)) && checkNesting(text) == nil {
			t.Fatalf("accepted a deep value in %q", text)
		}
	}
	if decoded < 1000 {
		t.Errorf("only %d inputs were valid TOML", decoded)
	}
}

func TestUnknownKeysReportsTopMost(t *testing.T) {
	keys := []string{"lint", "x", "x.y", "x.y.z", "lint.a", "xy", "lint.a.b", "x"}
	if got := strings.Join(unknownKeys(keys, KnownKeyPaths()), " "); got != "x lint.a xy x" {
		t.Errorf("unknown keys = %q", got)
	}
}

func TestCheckNestingExactBoundariesAndEOF(t *testing.T) {
	// Exactly maxNesting brackets and dots must be accepted.
	exactBrackets := "x = " + strings.Repeat("[", maxNesting) + "1" + strings.Repeat("]", maxNesting) + "\n"
	if err := checkNesting(exactBrackets); err != nil {
		t.Errorf("exact maxNesting brackets rejected: %v", err)
	}
	exactDots := strings.Repeat("a.", maxNesting) + "b = 1\n"
	if err := checkNesting(exactDots); err != nil {
		t.Errorf("exact maxNesting dots rejected: %v", err)
	}
	// Comment at EOF without trailing newline, and unterminated string at EOF must not panic.
	for _, src := range []string{
		"# trailing comment without newline",
		`x = "unterminated`,
		`x = """unterminated""`,
		`x = """ends with five quotes"""""`,
	} {
		if err := checkNesting(src); err != nil {
			t.Errorf("checkNesting(%q) = %v, want nil", src, err)
		}
	}
}
