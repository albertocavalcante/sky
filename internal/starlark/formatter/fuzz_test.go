package formatter_test

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// Fuzz targets, one per engine. In a normal `go test` run each target runs
// its seed corpus (the seeds from properties_test.go plus anything under
// testdata/fuzz) as regular tests, so CI covers the seeds without -fuzz.
//
// Run one locally with, for example:
//
//	go test ./internal/starlark/formatter -run='^$' -fuzz=FuzzFormatBuildtools -fuzztime=90s -parallel=2
//
// Properties, with "parses" meaning the buildtools parser accepts the input as
// the selected kind:
//
//   - the engine never panics, for any input
//   - input that does not parse: buildtools returns an error (it uses the same
//     parser); the CST parser may accept a different syntax, so it must not panic
//   - input that parses: formatting succeeds, the output parses, and
//     formatting the output again returns it unchanged; buildtools may instead
//     reject output that its own parser cannot accept
//
// A failing input that is tracked by an issue belongs in knownFailures and in
// testdata/fuzz/<target>. Go's corpus file format cannot carry comments, so the
// corpus file name carries the issue number (for example
// index-tuple-comment-issue-160). Keep the corpus file after the fix as a
// regression seed (for example lone-single-quote-issue-157).

// compatReads returns nil if buildtools may format src although buildtools alone
// refuses it. Either src is Starlark, or buildtools reads it once the types and
// the reserved names are hidden, and each type is an expression. Elsewhere,
// buildtools is as lenient as it is for any file: it reads 01, for example.
func compatReads(path string, kind filekind.Kind, src []byte) error {
	_, starErr := annotation.Parse(&syntax.FileOptions{}, path, src, 0, annotation.Bazel)
	if starErr == nil {
		return nil
	}
	code := bytes.Clone(src)
	tokens, _ := lexer.Lex(src)
	for _, token := range tokens {
		if token.Text == "cast" || token.Text == "isinstance" {
			code[token.Span.Start] = '_'
		}
	}
	spans := annotation.Spans(src)
	for _, span := range slices.Backward(spans) {
		if err := annotation.CheckType(src[span.Start:span.End]); err != nil {
			return fmt.Errorf("type %q: %w", src[span.Start:span.End], err)
		}
		code = slices.Concat(code[:span.Start], []byte(" _ "), code[span.End:])
	}
	if _, err := oracleParse(code, path, kind); err != nil {
		return fmt.Errorf("%w; starlark: %w", err, starErr)
	}
	return nil
}

// fuzzKind maps a fuzz-provided byte onto one of propertyKinds.
func fuzzKind(i uint8) filekind.Kind {
	return propertyKinds[int(i)%len(propertyKinds)].kind
}

func addFuzzSeeds(f *testing.F) {
	f.Helper()
	kindIndex := map[filekind.Kind]uint8{}
	for i, k := range propertyKinds {
		kindIndex[k.kind] = uint8(i)
	}
	for _, s := range allSeeds(f) {
		f.Add(kindIndex[s.kind], []byte(s.src))
	}
	// #434: raw invalid UTF-8 in a string used to panic the buildtools printer.
	f.Add(kindIndex[filekind.KindBzl], []byte("a = 'single \"q\"'\nb = \"tab\\\xc4\xc6yt nl\\n bs\\\\ q\\\"\"\nc = '''triple\nline'''\nd = r'raw\\d'\ne = 'it\\'s'\n"))
	f.Add(kindIndex[filekind.KindBzl], []byte("x = \"\\雪\"\n"))
}

func fuzzFormat(t *testing.T, e formatter.Engine, ki uint8, data []byte) {
	t.Helper()
	kind := fuzzKind(ki)
	path := kindPath(kind)
	// Invalid UTF-8 is not Starlark source. Both engines must reject it
	// before their parsers or printers process arbitrary bytes.
	if !utf8.Valid(data) {
		out, panicked, err := safeFormat(e, data, path, kind)
		if panicked != nil || err == nil || out != nil {
			t.Fatalf("%s/%s: invalid UTF-8: output %q, panic %v, error %v\ninput: %q", e.Name(), kind, out, panicked, err, data)
		}
		return
	}
	_, perr := oracleParse(data, path, kind)
	if e == formatter.CST && perr == nil {
		// Buildtools' permissive lexer also accepts invalid Unicode
		// identifiers, such as a leading combining mark. Independently
		// validate the Starlark grammar before requiring CST acceptance.
		// Dialect-specific examples remain covered by the oracle corpus.
		options := syntax.FileOptions{Types: syntax.TypesParseOnly}
		_, perr = options.Parse(path, data, 0)
		if perr == nil && bytes.IndexByte(data, 0) >= 0 {
			// Both oracles stop reading at a NUL in a comment, so they say
			// nothing about the rest of the file.
			perr = errors.New("NUL byte")
		}
	}

	if perr != nil {
		if isKnownFailure(e, kind, "no-panic", data) {
			return
		}
		out, p, err := safeFormat(e, data, path, kind)
		if p != nil && isKnownPanic(p) {
			return
		}
		if p != nil {
			t.Fatalf("%s/%s: panic on unparsable input: %v\ninput: %q", e.Name(), kind, p, data)
		}
		if e == formatter.Buildtools && err == nil {
			// Buildtools uses parsecompat to accept valid Starlark/Bazel syntax
			// that raw buildtools v10 rejects (such as cast/isinstance as names
			// and arbitrary expressions in type annotations, e.g. "A:(0)"). Only
			// treat acceptance as a failure when compatReads refuses the input;
			// otherwise still check idempotence and that the output passes too.
			if readErr := compatReads(path, kind, data); readErr != nil {
				t.Fatalf("%s/%s: accepted input the parser rejects (%v; %v)\ninput: %q\noutput: %q", e.Name(), kind, perr, readErr, data, out)
			}
			formatted, idemErr := checkIdempotent(t, e, data, kind)
			if idemErr != nil {
				t.Fatalf("%s/%s: formatted output failed idempotence (%v)\ninput: %q\noutput: %q", e.Name(), kind, idemErr, data, out)
			}
			outErr := compatReads(path, kind, formatted)
			if _, starErr := annotation.Parse(&syntax.FileOptions{}, path, data, 0, annotation.Bazel); starErr == nil {
				// Starlark must stay Starlark.
				_, outErr = annotation.Parse(&syntax.FileOptions{}, path, formatted, 0, annotation.Bazel)
			}
			if outErr != nil {
				t.Fatalf("%s/%s: output does not parse: %v\ninput: %q\noutput: %q", e.Name(), kind, outErr, data, formatted)
			}
		}
		return
	}

	if isKnownFailure(e, kind, "idempotent", data) {
		return
	}
	out, err := checkIdempotent(t, e, data, kind)
	if err != nil && strings.Contains(err.Error(), "invalid non-ASCII escape") {
		options := syntax.FileOptions{Types: syntax.TypesParseOnly}
		if _, parseErr := options.Parse(path, data, 0); parseErr != nil {
			return // buildtools accepts an escape the Starlark parser rejects
		}
	}
	if e == formatter.Buildtools && errors.Is(err, formatter.ErrInvalidFormattedOutput) {
		return
	}
	if err != nil {
		t.Fatalf("%s/%s: rejected input that parses: %v\ninput: %q", e.Name(), kind, err, data)
	}
	if !isKnownFailure(e, kind, "parses", data) {
		checkOutputParses(t, e, data, out, kind)
	}
}

func FuzzFormatBuildtools(f *testing.F) {
	addFuzzSeeds(f)
	f.Fuzz(func(t *testing.T, ki uint8, data []byte) {
		fuzzFormat(t, formatter.Buildtools, ki, data)
	})
}

func FuzzFormatCST(f *testing.F) {
	addFuzzSeeds(f)
	f.Fuzz(func(t *testing.T, ki uint8, data []byte) {
		fuzzFormat(t, formatter.CST, ki, data)
	})
}
