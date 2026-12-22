package formatter

import (
	"errors"
	"testing"
)

func TestVerifyNotBindings(t *testing.T) {
	for _, op := range []string{
		"in", "not in", "==", "!=", "<", ">", "<=", ">=",
		"|", "^", "&", "<<", ">>", "+", "-", "*", "/", "//", "%",
	} {
		src := []byte("x = not not a " + op + " b\n")
		for _, same := range []string{"x = not (not a " + op + " b)\n", "x = not (not (a " + op + " b))\n"} {
			if err := verifyNotBindings(src, []byte(same), "x.star"); err != nil {
				t.Errorf("%q -> %q: %v", src, same, err)
			}
		}
		changed := []byte("x = not (not a) " + op + " b\n")
		if err := verifyNotBindings(src, changed, "x.star"); !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%q -> %q: got error %v, want ErrInvalidFormattedOutput", src, changed, err)
		}
	}
}

// The check does not need the values of strings, so it reads files with escapes
// that only Buck2 accepts.
func TestVerifyNotBindingsBuck2Escapes(t *testing.T) {
	for _, value := range []string{`'\d'`, `'\x85'`, `'\377'`, `b'\d'`} {
		src := []byte("x = (not a) == " + value + "\n")
		if err := verifyNotBindings(src, []byte("x = ((not a) == "+value+")\n"), "BUCK"); err != nil {
			t.Errorf("%s: %v", value, err)
		}
		if err := verifyNotBindings(src, []byte("x = not a == "+value+"\n"), "BUCK"); !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%s: a changed operand gives %v", value, err)
		}
	}
}
