// Package source holds shared source-text boundary helpers.
package source

import "bytes"

// WithoutBOM removes one leading UTF-8 byte-order mark. Other bytes,
// including byte-order marks inside strings or comments, are unchanged.
func WithoutBOM(src []byte) []byte {
	return bytes.TrimPrefix(src, []byte("\xef\xbb\xbf"))
}
