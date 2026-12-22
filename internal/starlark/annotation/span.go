package annotation

// Span is a range of bytes in a source.
type Span struct{ Start, End int }

// Spans returns the types of the parameters, results and assignments in src, in
// source order. Like [First], it looks at tokens only, so src need not be valid.
func Spans(src []byte) []Span {
	var spans []Span
	for _, a := range find(src, Bazel) {
		switch a.site {
		case parameter, result, assignment:
			spans = append(spans, Span{a.start, a.end})
		}
	}
	return spans
}
