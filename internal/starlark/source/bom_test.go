package source

import (
	"bytes"
	"testing"
)

func TestWithoutBOM(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"\xef\xbb\xbfabc\xef\xbb\xbf", "abc\xef\xbb\xbf"},
		{"abc\xef\xbb\xbf", "abc\xef\xbb\xbf"},
		{"\xef\xbb\xbf\xef\xbb\xbf", "\xef\xbb\xbf"},
		{"\xef\xbb", "\xef\xbb"},
		{"", ""},
	} {
		if got := WithoutBOM([]byte(tc.input)); !bytes.Equal(got, []byte(tc.want)) {
			t.Errorf("%q -> %q, want %q", tc.input, got, tc.want)
		}
	}
}
