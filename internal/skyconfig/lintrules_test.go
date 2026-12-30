package skyconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadTOMLText(t *testing.T, text string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), ConfigTOML)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadTOMLConfig(path)
}

func TestLintRuleSeverity(t *testing.T) {
	config, err := loadTOMLText(t, "[lint.rules.print]\nseverity = \"error\"\n[lint.rules.\"acme/no-genrule\"]\nseverity = \"hint\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := config.Lint.Rules["print"].Severity; got != "error" {
		t.Errorf("print severity = %q", got)
	}
	if got := config.Lint.Rules["acme/no-genrule"].Severity; got != "hint" {
		t.Errorf("policy severity = %q", got)
	}
}

// Every way of writing a setting that would do nothing is an error.
func TestLintRuleMistakes(t *testing.T) {
	for _, test := range []struct{ text, want string }{
		{"[lint.rules.print]\nseverty = \"error\"\n", "severty"},
		{"[lint.rules.print]\nSeverity = \"error\"\n", "Severity"},
		{"[lint.rules.print]\nseverity = \"fatal\"\n", "fatal"},
		{"[lint.rules.print]\n", "severity"},
		{"[lint.rules.print]\nseverity = \"error\"\noptions = { max = 1 }\n", "options"},
		{"[lint.rules]\nprint = \"error\"\n", "print"},
		{"[lint]\nrules = \"error\"\n", "table"},
		{"[lint.rules.print.severity]\n", "severity"},
	} {
		_, err := loadTOMLText(t, test.text)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: error = %v, want one naming %q", test.text, err, test.want)
		}
	}
}
