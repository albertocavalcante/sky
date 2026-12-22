package skyconfig

import (
	"fmt"
	"strings"
)

// maxNesting bounds nested values, and separately the dots in one key. Settings
// need three levels.
const maxNesting = 8

// checkNesting rejects TOML that is nested too deeply, in time linear in its
// size. The decoder stores the full path of every key, so without a limit 32 KB
// of nested tables take it gigabytes. It does not check anything else: for text
// that is not valid TOML the decoder stops at the first error.
func checkNesting(data string) error {
	depth, dots := 0, 0
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '#':
			end := strings.IndexAny(data[i:], "\r\n")
			if end < 0 {
				return nil
			}
			i += end - 1
		case '"', '\'':
			i = stringEnd(data, i) - 1
		case '[', '{':
			depth++
			dots = 0
		case ']', '}':
			depth = max(depth-1, 0)
			dots = 0
		case '.':
			dots++
		case '=', ',', '\r', '\n':
			dots = 0
		}
		if depth > maxNesting || dots > maxNesting {
			return fmt.Errorf("nested too deeply (limit %d levels)", maxNesting)
		}
	}
	return nil
}

// stringEnd returns the index after the string that starts at i.
func stringEnd(data string, i int) int {
	quote := data[i]
	multiline := strings.HasPrefix(data[i:], strings.Repeat(string(quote), 3))
	if multiline {
		i += 3
	} else {
		i++
	}
	for ; i < len(data); i++ {
		switch c := data[i]; {
		case c == '\\' && quote == '"':
			i++
		case c == quote && !multiline:
			return i + 1
		case c == quote:
			// Up to two quotes may come right before the closing three.
			run := 1
			for run < 5 && i+run < len(data) && data[i+run] == quote {
				run++
			}
			if i += run - 1; run >= 3 {
				return i + 1
			}
		case (c == '\n' || c == '\r') && !multiline:
			return i // an error for the decoder
		}
	}
	return len(data)
}
