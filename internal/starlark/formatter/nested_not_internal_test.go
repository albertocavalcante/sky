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
