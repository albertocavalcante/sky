package annotation_test

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
)

func TestCheckType(t *testing.T) {
	for _, text := range []string{`int`, `[..., None]`, `"\303\251"`, `"a\d"`, `"\""`, `r"\""`, `'\''`, `"\\"`, "\"a\\\nb\"", "\"\"\"a\\d\n\"\"\""} {
		if err := annotation.CheckType([]byte(text)); err != nil {
			t.Errorf("CheckType(%q) = %v", text, err)
		}
	}
	for _, text := range []string{``, `01`, `[01]`, `a, b`, `"a`, `"a'`, `r'a`, `"a\"`, `"`, `"\`, `"""a`} {
		if annotation.CheckType([]byte(text)) == nil {
			t.Errorf("CheckType(%q) = nil, want an error", text)
		}
	}
}
