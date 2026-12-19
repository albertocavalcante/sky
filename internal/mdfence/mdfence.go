// Package mdfence chooses a Markdown code-fence delimiter that arbitrary text
// cannot terminate early.
package mdfence

import "strings"

// Fence returns a backtick fence for a fenced code block holding content: one
// backtick longer than the longest backtick run in content, and at least
// three, so that content (for example a failure message that itself contains
// ```) cannot close the block and leak into the surrounding Markdown.
func Fence(content string) string {
	longest, run := 0, 0
	for _, r := range content {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}
