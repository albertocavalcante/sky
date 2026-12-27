package source

// IsReservedWord reports whether word is a Starlark keyword or reserved word
// rejected by go.starlark.net as an identifier. It intentionally omits "assert",
// which the Starlark specification reserves but go.starlark.net (and test
// frameworks such as skytest) accept as an identifier.
func IsReservedWord(word string) bool {
	return reservedWords[word]
}

var reservedWords = map[string]bool{
	"and":      true,
	"as":       true,
	"async":    true,
	"await":    true,
	"break":    true,
	"class":    true,
	"continue": true,
	"def":      true,
	"del":      true,
	"elif":     true,
	"else":     true,
	"except":   true,
	"finally":  true,
	"for":      true,
	"from":     true,
	"global":   true,
	"if":       true,
	"import":   true,
	"in":       true,
	"is":       true,
	"lambda":   true,
	"load":     true,
	"nonlocal": true,
	"not":      true,
	"or":       true,
	"pass":     true,
	"raise":    true,
	"return":   true,
	"try":      true,
	"while":    true,
	"with":     true,
	"yield":    true,
}
