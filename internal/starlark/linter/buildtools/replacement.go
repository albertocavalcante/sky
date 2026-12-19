package buildtools

import (
	"bytes"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bazelbuild/buildtools/build"
	"github.com/bazelbuild/buildtools/warn"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// A buildtools fix is a list of syntax tree edits, not text: each
// warn.LinterReplacement stores New into the tree slot Old points to.
// Buildifier applies all of a finding's edits in order and reformats the
// file. A finding's edits only make sense together: attr-non-empty renames
// the keyword in one edit and negates the value in another.
//
// fixSynthesizer turns such an edit list into one text replacement on the
// original source. It applies the edits, finds the top-level statements that
// changed, and replaces their source text with the formatted new statements,
// keeping the source's line endings. The edit is then checked by parsing the
// edited text: its statements must format exactly like the edited tree's. If
// any step fails, the finding gets no autofix rather than a wrong one.
//
// The changed statements are found in one of two ways. The local way knows
// which top-level statement owns each edited slot, so it formats and parses
// only the changed statements. It needs every edited slot to be a top-level
// statement slot or a slot of the parsed tree. The full way formats every
// statement before and after the edits, compares them, and parses the whole
// edited file. It is the fallback when the local way cannot decide.
//
// The tree is shared with the other rules of the same lint pass. Edits are
// rolled back before returning, and statement placeholders that buildtools
// inserts while detecting findings (see insertLoad in buildtools) are removed
// by the caller.
type fixSynthesizer struct {
	file    *build.File
	content []byte
	// orig is a copy of the statement list as parsed. mutated is the list
	// the replacements point into: it can hold nil placeholders, and it can
	// share its array with the file's statement list.
	orig    []build.Expr
	mutated []build.Expr

	// Computed on first use.
	owner    map[*build.Expr]int // slot in the parsed tree -> index in orig
	topSlots map[*build.Expr]bool
	origText []string // formatted orig statements (full way only)
}

func newFixSynthesizer(f *build.File, content []byte, orig, mutated []build.Expr) *fixSynthesizer {
	return &fixSynthesizer{file: f, content: content, orig: slices.Clone(orig), mutated: mutated}
}

// textEdit replaces content[start:end] with text.
type textEdit struct {
	start, end int
	text       string
}

// replacement returns the text edit that applies all of repls, or nil when
// there is nothing to apply or the edit cannot be expressed safely.
func (s *fixSynthesizer) replacement(repls []warn.LinterReplacement) *linter.Replacement {
	if len(repls) == 0 {
		return nil
	}
	for _, r := range repls {
		if r.Old == nil {
			return nil
		}
	}
	e, ok := s.localEdit(repls)
	if !ok {
		e, ok = s.fullEdit(repls)
	}
	if !ok {
		return nil
	}
	start, end, text := trimCommon(s.content, e.start, e.end, e.text)
	if start == end && text == "" {
		return nil // the edits do not change the source
	}
	return &linter.Replacement{Content: text, Start: start, End: end}
}

// localEdit builds the edit from the statements that own the edited slots.
func (s *fixSynthesizer) localEdit(repls []warn.LinterReplacement) (textEdit, bool) {
	dirty, ok := s.ownerStatements(repls)
	if !ok {
		return textEdit{}, false
	}
	var (
		want    []string
		window  string
		p, q, r int // changed statements: orig[p:q] become the new [p:r]
	)
	s.withEdits(repls, func(fixed []build.Expr) {
		p, q, r = identityRange(s.orig, fixed)
		for _, d := range dirty {
			p, q, r = addToRange(p, q, r, d)
		}
		want = formatEach(s.file.Type, fixed[p:r])
		window, ok = s.window(fixed, p, r)
	})
	if !ok {
		return textEdit{}, false
	}
	e, ok := s.sourceEdit(p, q, window)
	if !ok || !s.verifyLocal(e, q == len(s.orig), want) {
		return textEdit{}, false
	}
	return e, true
}

// fullEdit builds the edit by formatting and comparing every statement.
func (s *fixSynthesizer) fullEdit(repls []warn.LinterReplacement) (textEdit, bool) {
	if s.origText == nil {
		s.origText = formatEach(s.file.Type, s.orig)
	}
	var (
		want    []string
		window  string
		ok      bool
		p, q, r int
	)
	s.withEdits(repls, func(fixed []build.Expr) {
		want = formatEach(s.file.Type, fixed)
		p, q, r = changedRange(s.origText, want)
		window, ok = s.window(fixed, p, r)
	})
	if !ok {
		return textEdit{}, false
	}
	e, ok := s.sourceEdit(p, q, window)
	if !ok || !s.verifyFull(e, want) {
		return textEdit{}, false
	}
	return e, true
}

// ownerStatements returns the indices of the parsed statements that own the
// edited slots. Edits of top-level statement slots need no owner: they show
// up as a changed statement identity. ok is false when a slot is neither, for
// example a slot of a node created by an earlier edit.
func (s *fixSynthesizer) ownerStatements(repls []warn.LinterReplacement) (dirty []int, ok bool) {
	if s.owner == nil {
		s.owner = make(map[*build.Expr]int)
		for i, stmt := range s.orig {
			build.WalkPointers(stmt, func(x *build.Expr, _ []build.Expr) {
				s.owner[x] = i
			})
		}
		s.topSlots = make(map[*build.Expr]bool, len(s.mutated))
		for i := range s.mutated {
			s.topSlots[&s.mutated[i]] = true
		}
	}
	for _, r := range repls {
		if s.topSlots[r.Old] {
			continue
		}
		i, ok := s.owner[r.Old]
		if !ok {
			return nil, false
		}
		dirty = append(dirty, i)
	}
	return dirty, true
}

// withEdits applies repls to the tree, calls fn with the resulting non-nil
// top-level statements, and rolls the edits back in reverse order.
func (s *fixSynthesizer) withEdits(repls []warn.LinterReplacement, fn func(fixed []build.Expr)) {
	olds := make([]build.Expr, 0, len(repls))
	defer func() {
		for i := len(olds) - 1; i >= 0; i-- {
			*repls[i].Old = olds[i]
		}
	}()
	for _, r := range repls {
		olds = append(olds, *r.Old)
		*r.Old = r.New
	}
	fn(nonNil(s.mutated))
}

// window returns the formatted text of the new statements fixed[p:r]. They
// are formatted with one unchanged neighbour on each side, so the blank
// lines between them and the next statement follow buildifier's rules.
func (s *fixSynthesizer) window(fixed []build.Expr, p, r int) (string, bool) {
	lo, hi := max(p-1, 0), min(r+1, len(fixed))
	formatted := formatWindow(s.file, fixed[lo:hi], hi == len(fixed))
	return sliceWindow(formatted, s.file.Type, hi-lo, p-lo, r-lo)
}

// sourceEdit replaces the source of orig[p:q] with window.
func (s *fixSynthesizer) sourceEdit(p, q int, window string) (textEdit, bool) {
	start, end, ok := sourceRange(s.content, s.orig, p, q)
	if !ok {
		return textEdit{}, false
	}
	return textEdit{start: start, end: end, text: matchLineEndings(window, s.content)}, true
}

// verifyLocal checks an edit that replaces whole top-level statements. Such
// an edit starts and ends at line starts and its text ends with a newline,
// so the text is lexed the same way alone as inside the file. It must parse
// alone into the wanted statements; file comments may only appear when the
// edit reaches the end of the file, and then must match the file's.
func (s *fixSynthesizer) verifyLocal(e textEdit, toEOF bool, want []string) bool {
	if !atLineStart(s.content, e.start) || !atLineStart(s.content, e.end) ||
		(e.text != "" && !strings.HasSuffix(e.text, "\n")) {
		return false
	}
	got, err := parseAs(s.file.Type, s.file.Path, []byte(e.text))
	if err != nil || len(got.Before) > 0 {
		return false
	}
	var after []build.Comment
	if toEOF {
		after = s.file.After
	}
	return commentsText(s.file.Type, got.After) == commentsText(s.file.Type, after) &&
		sameStatements(s.file.Type, got.Stmt, want)
}

// verifyFull parses the edited source and checks that every statement formats
// exactly like the corresponding statement of the edited tree, and that
// file-level comments are unchanged.
func (s *fixSynthesizer) verifyFull(e textEdit, want []string) bool {
	edited := make([]byte, 0, len(s.content)-(e.end-e.start)+len(e.text))
	edited = append(edited, s.content[:e.start]...)
	edited = append(edited, e.text...)
	edited = append(edited, s.content[e.end:]...)

	got, err := parseAs(s.file.Type, s.file.Path, edited)
	if err != nil {
		return false
	}
	return commentsText(s.file.Type, got.Before) == commentsText(s.file.Type, s.file.Before) &&
		commentsText(s.file.Type, got.After) == commentsText(s.file.Type, s.file.After) &&
		sameStatements(s.file.Type, got.Stmt, want)
}

func sameStatements(t build.FileType, got []build.Expr, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i, stmt := range got {
		if formatStmts(t, []build.Expr{stmt}) != want[i] {
			return false
		}
	}
	return true
}

func atLineStart(content []byte, offset int) bool {
	return offset == 0 || offset == len(content) || content[offset-1] == '\n'
}

// identityRange returns the bounds of the statements that are not the same
// objects before and after the edits: before[p:q] corresponds to after[p:r].
func identityRange(before, after []build.Expr) (p, q, r int) {
	for p < len(before) && p < len(after) && before[p] == after[p] {
		p++
	}
	q, r = len(before), len(after)
	for q > p && r > p && before[q-1] == after[r-1] {
		q--
		r--
	}
	return p, q, r
}

// addToRange extends the changed range before[p:q] / after[p:r] to cover
// before[d], a statement with unchanged identity whose contents were edited.
func addToRange(p, q, r, d int) (int, int, int) {
	if p == q && p == r {
		return d, d + 1, d + 1 // the range was empty
	}
	if d < p {
		p = d
	}
	if d >= q {
		shift := d + 1 - q
		q += shift
		r += shift
	}
	return p, q, r
}

// changedRange compares formatted statement lists and returns the bounds of
// the differing middle: before[p:q] corresponds to after[p:r].
func changedRange(before, after []string) (p, q, r int) {
	for p < len(before) && p < len(after) && before[p] == after[p] {
		p++
	}
	q, r = len(before), len(after)
	for q > p && r > p && before[q-1] == after[r-1] {
		q--
		r--
	}
	return p, q, r
}

// sourceRange returns the source bytes holding stmts[p:q], from the start of
// stmts[p] (including its leading comments) to the start of stmts[q], or to
// the end of the source when q == len(stmts). When p == q it is the empty
// range where new statements are inserted.
func sourceRange(content []byte, stmts []build.Expr, p, q int) (start, end int, ok bool) {
	start, end = len(content), len(content)
	if p < len(stmts) {
		start = stmtStart(stmts[p])
	}
	if q < len(stmts) {
		end = stmtStart(stmts[q])
	}
	return start, end, 0 <= start && start <= end && end <= len(content)
}

// sliceWindow returns the text of statements [from, to) of a formatted
// window of n statements, up to the start of statement to (or the end of the
// window).
func sliceWindow(window string, t build.FileType, n, from, to int) (string, bool) {
	parsed, err := parseAs(t, "", []byte(window))
	if err != nil || len(parsed.Stmt) != n || from > to || to > n {
		return "", false
	}
	start, end, ok := sourceRange([]byte(window), parsed.Stmt, from, to)
	if !ok {
		return "", false
	}
	return window[start:end], true
}

// stmtStart returns the byte offset where a statement begins, counting its
// leading comments.
func stmtStart(stmt build.Expr) int {
	start, _ := stmt.Span()
	offset := start.Byte
	if before := stmt.Comment().Before; len(before) > 0 {
		if c, _ := before[0].Span(); c.Byte < offset {
			offset = c.Byte
		}
	}
	return offset
}

// formatWindow formats a run of top-level statements. File-level trailing
// comments are included when the window reaches the end of the file.
func formatWindow(f *build.File, stmts []build.Expr, atEnd bool) string {
	w := &build.File{Type: f.Type, Stmt: stmts}
	if atEnd {
		w.After = f.After
	}
	return string(build.FormatWithoutRewriting(w))
}

// formatEach formats every statement on its own. FormatWithoutRewriting is
// used because build.Format rewrites (sorts, normalizes) the tree in place.
func formatEach(t build.FileType, stmts []build.Expr) []string {
	out := make([]string, len(stmts))
	for i, stmt := range stmts {
		out[i] = formatStmts(t, []build.Expr{stmt})
	}
	return out
}

func formatStmts(t build.FileType, stmts []build.Expr) string {
	return string(build.FormatWithoutRewriting(&build.File{Type: t, Stmt: stmts}))
}

// commentsText formats file-level comments.
func commentsText(t build.FileType, comments []build.Comment) string {
	return string(build.FormatWithoutRewriting(&build.File{Type: t, Comments: build.Comments{After: comments}}))
}

// parseAs parses data as a file of type t. The buildtools parser does not
// depend on the file type; it only selects formatting rules.
func parseAs(t build.FileType, path string, data []byte) (*build.File, error) {
	f, err := build.ParseDefault(path, data)
	if err != nil {
		return nil, err
	}
	f.Type = t
	return f, nil
}

func nonNil(stmts []build.Expr) []build.Expr {
	out := make([]build.Expr, 0, len(stmts))
	for _, stmt := range stmts {
		if stmt != nil {
			out = append(out, stmt)
		}
	}
	return out
}

// matchLineEndings converts the formatter's LF line endings to CRLF when the
// source uses CRLF (judged by its first line ending). String literals keep
// their source bytes, so a CRLF inside one is not doubled.
func matchLineEndings(text string, content []byte) string {
	i := bytes.IndexByte(content, '\n')
	if i <= 0 || content[i-1] != '\r' {
		return text
	}
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
}

// trimCommon shrinks the edit content[start:end] -> text by the prefix and
// suffix it shares with the source, so an edit to an already formatted file
// touches only what changes. It never splits a UTF-8 sequence.
func trimCommon(content []byte, start, end int, text string) (int, int, string) {
	old := string(content[start:end])
	pre := 0
	for pre < len(old) && pre < len(text) {
		_, n := utf8.DecodeRuneInString(old[pre:])
		_, m := utf8.DecodeRuneInString(text[pre:])
		if n != m || old[pre:pre+n] != text[pre:pre+m] {
			break
		}
		pre += n
	}
	suf := 0
	for suf < len(old)-pre && suf < len(text)-pre {
		_, n := utf8.DecodeLastRuneInString(old[pre : len(old)-suf])
		_, m := utf8.DecodeLastRuneInString(text[pre : len(text)-suf])
		if n != m || old[len(old)-suf-n:len(old)-suf] != text[len(text)-suf-m:len(text)-suf] {
			break
		}
		suf += n
	}
	return start + pre, end - suf, text[pre : len(text)-suf]
}
