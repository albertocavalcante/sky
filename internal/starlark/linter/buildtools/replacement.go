package buildtools

import (
	"bytes"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
	"github.com/albertocavalcante/sky/internal/starlark/printer"
	"github.com/albertocavalcante/sky/internal/starlark/sametree"
)

// A buildtools fix is a list of syntax tree edits, not text: each
// warn.LinterReplacement stores New into the tree slot Old points to.
// Buildifier applies all of a finding's edits in order and reformats the
// file. A finding's edits only make sense together: attr-non-empty renames
// the keyword in one edit and negates the value in another.
//
// fixSynthesizer turns such an edit list into one text replacement on the
// original source. It applies the edits to the check's private tree, finds
// the top-level statements that changed, and replaces their source text
// with the formatted new statements, keeping the source's line endings. A
// fix is offered only if all of these hold, otherwise the finding is
// reported without one:
//
//   - the edited text parses to statements that format exactly like the
//     edited tree's;
//   - the statements it replaces formatted the same in the check's tree as
//     in the untouched shared tree (some checks shift a parsed call's
//     arguments in place while detecting a finding);
//   - every comment in the replaced text is still in the new text;
//   - unchanged statements between changed ones keep their exact text;
//   - a multi-line string literal does not move to another column (only its
//     first line would move);
//   - no edited line suppresses the rule;
//   - no removed load binding is a name that a native.* rewrite would start
//     using (the two fixes are computed independently and could be applied
//     in one pass);
//   - formatting the statements does not change the program, and the edited
//     ones parse with go.starlark.net if the source does.
//
// A fix is trimmed to the bytes that it changes, but holds the layout changes of
// its statements. Two such fixes for one statement must not be combined, even
// if their edits do not overlap: both remove the same blank line, but one may
// remove the line break above it and the other the one below. So the scope of
// a fix for statements that are not formatted is all of their source.
//
// The changed statements are found in one of two ways. The local way knows
// which top-level statement owns each edited slot, so it formats and parses
// only the changed statements. The full way formats every statement before
// and after the edits, compares them, and parses the whole edited file. It
// is the fallback when the local way cannot place an edit.
type fixSynthesizer struct {
	tree    *build.File // private tree the check ran on
	facts   *fileFacts
	content []byte
	// orig is a copy of the private tree's statements before the check.
	// mutated is its statement list after the check: it can hold nil
	// placeholders (see insertLoad in buildtools).
	orig    []build.Expr
	mutated []build.Expr

	// Computed on first use.
	indexed    bool
	localOK    bool                        // mutated is orig with nil placeholders inserted
	mutSlot    map[*build.Expr]int         // &mutated[i] -> i
	owner      map[*build.Expr]int         // slot inside mutated[i] -> i
	origBefore []int                       // number of orig statements in mutated[:i]
	origText   []string                    // formatted orig statements (full way only)
	pristine   map[int]string              // formatted shared-tree statements
	memo       map[*build.Expr][]memoEntry // keyed by repls[0].Old for O(1) lookup
	lineStarts []int                       // 0-based byte offsets of each line start
	layouts    map[[2]int]layout           // by the range of orig
}

// layout says how the formatter writes a run of statements.
type layout struct {
	start, end int  // the source of the statements
	formatted  bool // the formatter does not change it
	safe       bool // the formatter does not change the program
}

type memoEntry struct {
	repls []warn.LinterReplacement
	r     *linter.Replacement
}

func newFixSynthesizer(tree *build.File, facts *fileFacts, orig, mutated []build.Expr) *fixSynthesizer {
	return &fixSynthesizer{
		tree:     tree,
		facts:    facts,
		content:  facts.content,
		orig:     orig,
		mutated:  mutated,
		pristine: make(map[int]string),
		layouts:  make(map[[2]int]layout),
	}
}

// textEdit replaces content[start:end] with text. It covers whole
// statements orig[p:q]; removed lists the load bindings it removes.
type textEdit struct {
	p, q       int
	start, end int
	text       string
	removed    []string
}

type editStatus int

const (
	editNotPlaced editStatus = iota // the local way cannot decide
	editReady
	editWithheld
)

// replacement returns the text edit that applies all of repls, or nil when
// there is nothing to apply or the edit cannot be offered safely. Findings
// that share an edit list (such as one load insertion) share the result.
func (s *fixSynthesizer) replacement(repls []warn.LinterReplacement) *linter.Replacement {
	if len(repls) == 0 {
		return nil
	}
	for _, r := range repls {
		if r.Old == nil {
			return nil
		}
	}
	if s.memo != nil {
		for _, m := range s.memo[repls[0].Old] {
			if slices.Equal(m.repls, repls) {
				return cloneReplacement(m.r)
			}
		}
	}
	r := s.compute(repls)
	if s.memo == nil {
		s.memo = make(map[*build.Expr][]memoEntry)
	}
	key := repls[0].Old
	s.memo[key] = append(s.memo[key], memoEntry{repls: repls, r: r})
	return cloneReplacement(r)
}

func cloneReplacement(r *linter.Replacement) *linter.Replacement {
	if r == nil {
		return nil
	}
	c := *r
	return &c
}

func (s *fixSynthesizer) compute(repls []warn.LinterReplacement) *linter.Replacement {
	stats.fixes.Add(1)
	s.index()
	if len(s.facts.pristine.Stmt) != len(s.orig) {
		return nil
	}
	e, status := s.localEdit(repls)
	if status == editNotPlaced {
		e, status = s.fullEdit(repls)
	}
	if status != editReady || !s.safe(e) {
		return nil
	}
	// No known rule or layout fails the next two checks. They are here in case the
	// formatter or a rule has a bug.
	layout := s.layoutOf(e.p, e.q)
	if e.text != "" && !layout.safe {
		return nil
	}
	if old := s.content[e.start:e.end]; !linter.KeepsProgram(s.tree.Path, old, []byte(e.text)) {
		return nil
	}
	start, end, text := trimCommon(s.content, e.start, e.end, e.text)
	if start == end && text == "" {
		return nil // the edits do not change the source
	}
	start, end, text = s.sortedLoadInsertion(start, end, text)
	last := start
	if end > start {
		last = end - 1
	}
	if s.facts.suppressedIn(s.lineOf(start), s.lineOf(last)) {
		return nil
	}
	r := &linter.Replacement{Content: text, Start: start, End: end}
	switch {
	case !layout.formatted || e.text == "":
		r.ScopeStart, r.ScopeEnd = layout.start, layout.end
	case e.p < e.q:
		r.ScopeStart, r.ScopeEnd = firstPlace(s.content, start, end, text), end
	}
	return r
}

// firstPlace returns the first offset where an edit that only inserts or only
// deletes text gives the same result. "f(a, a)" becomes "f(a)" without either
// argument, for example, and the diff does not say which one the fix removes.
// trimCommon returns the last such place. Any other edit has one place.
func firstPlace(content []byte, start, end int, text string) int {
	run := text
	if end > start {
		if text != "" {
			return start
		}
		run = string(content[start:end])
	}
	first := start
	for n := len(run); first > 0 && content[first-1] == run[n-1-(start-first)%n]; {
		first--
	}
	return first
}

// layoutOf compares the source of orig[p:q] with what the formatter writes.
func (s *fixSynthesizer) layoutOf(p, q int) layout {
	key := [2]int{p, q}
	l, ok := s.layouts[key]
	if !ok {
		l = s.computeLayout(p, q)
		s.layouts[key] = l
	}
	return l
}

func (s *fixSynthesizer) computeLayout(p, q int) layout {
	start, end, ok := sourceRange(s.content, s.orig, p, q)
	if !ok {
		return layout{end: len(s.content)}
	}
	if p == q {
		return layout{start: start, end: end, formatted: true, safe: true}
	}
	var before, after build.Expr
	if p > 0 {
		before = s.orig[p-1]
	}
	if q < len(s.orig) {
		after = s.orig[q]
	}
	l := layout{start: start, end: end}
	win, ok := s.window(before, s.orig[p:q], after)
	if !ok {
		return l
	}
	src, formatted := s.content[start:end], matchLineEndings(win.run(), s.content)
	l.formatted = string(src) == formatted
	l.safe = l.formatted || sameProgram(s.tree.Path, src, []byte(formatted))
	return l
}

// sameProgram reports whether two layouts of some statements have the same
// syntax tree. It is true if go.starlark.net cannot parse the first: buildtools
// parses extensions that it does not know.
func sameProgram(path string, a, b []byte) bool {
	parse := func(src []byte) ([]syntax.Stmt, bool) {
		f, err := annotation.Parse(&syntax.FileOptions{}, path, src, 0, annotation.Buck2)
		if err != nil {
			return nil, false
		}
		return f.Stmts, true
	}
	before, ok := parse(a)
	if !ok {
		return true
	}
	after, ok := parse(b)
	// The formatter indents docstrings again.
	return ok && sametree.Equal(before, after, sametree.Options{IgnoreStringStatementSpace: true})
}

// sortedLoadInsertion moves a single inserted load only when the formatter
// proves that it is the sole change to an already formatted file. This uses
// buildtools' own load ordering and leaves all existing bytes and comments in
// place. Other fixes retain their original placement.
func (s *fixSynthesizer) sortedLoadInsertion(start, end int, text string) (int, int, string) {
	if start != end || !strings.HasPrefix(text, "load(") ||
		!strings.HasSuffix(text, "\n") || strings.Contains(text, "\r") {
		return start, end, text
	}
	line := strings.TrimRight(text, "\n") + "\n"
	if strings.Count(line, "\n") != 1 {
		return start, end, text
	}
	original, err := parseAs(s.tree.Type, s.tree.Path, s.content)
	if err != nil || !bytes.Equal(printer.Format(original), s.content) {
		return start, end, text
	}
	modified := make([]byte, 0, len(s.content)+len(text))
	modified = append(modified, s.content[:start]...)
	modified = append(modified, text...)
	modified = append(modified, s.content[start:]...)
	fixed, err := parseAs(s.tree.Type, s.tree.Path, modified)
	if err != nil {
		return start, end, text
	}
	formatted := printer.Format(fixed)
	for offset := 0; offset <= len(formatted)-len(line); {
		i := bytes.Index(formatted[offset:], []byte(line))
		if i < 0 {
			break
		}
		i += offset
		if i <= len(s.content) && bytes.Equal(formatted[:i], s.content[:i]) &&
			bytes.Equal(formatted[i+len(line):], s.content[i:]) {
			return i, i, line
		}
		offset = i + 1
	}
	return start, end, text
}

// safe applies the checks that do not depend on how the edit was found.
func (s *fixSynthesizer) safe(e textEdit) bool {
	old := string(s.content[e.start:e.end])
	oldLit, newLit := scanLiterals(old), scanLiterals(e.text)
	if s.facts.rewritesComments() {
		if len(newLit.comments) < len(oldLit.comments) {
			return false
		}
	} else if !containsAll(newLit.comments, oldLit.comments) {
		return false
	}
	for _, col := range newLit.multiLineCols {
		if !slices.Contains(oldLit.multiLineCols, col) {
			return false
		}
	}
	for _, name := range e.removed {
		if s.facts.nativeRefs()[name] {
			return false
		}
	}
	return true
}

// index records how the check's statement list relates to the parsed one.
func (s *fixSynthesizer) index() {
	if s.indexed {
		return
	}
	s.indexed = true
	s.origBefore = make([]int, len(s.mutated)+1)
	k := 0
	for m, stmt := range s.mutated {
		s.origBefore[m] = k
		if stmt == nil {
			continue
		}
		if k >= len(s.orig) || stmt != s.orig[k] {
			return
		}
		k++
	}
	s.origBefore[len(s.mutated)] = k
	if k != len(s.orig) {
		return
	}
	s.mutSlot = make(map[*build.Expr]int, len(s.mutated))
	s.owner = make(map[*build.Expr]int)
	for m, stmt := range s.mutated {
		s.mutSlot[&s.mutated[m]] = m
		if stmt != nil {
			build.WalkPointers(stmt, func(x *build.Expr, _ []build.Expr) {
				s.owner[x] = m
			})
		}
	}
	s.localOK = true
}

// localEdit builds the edit from the statements that own the edited slots.
func (s *fixSynthesizer) localEdit(repls []warn.LinterReplacement) (textEdit, editStatus) {
	if !s.localOK {
		return textEdit{}, editNotPlaced
	}
	touched := make(map[int]bool, len(repls))
	lo, hi := len(s.mutated), 0
	for _, r := range repls {
		m, ok := s.mutSlot[r.Old]
		if !ok {
			if m, ok = s.owner[r.Old]; !ok {
				return textEdit{}, editNotPlaced
			}
		}
		touched[m] = true
		lo, hi = min(lo, m), max(hi, m+1)
	}
	p, q := s.origBefore[lo], s.origBefore[hi]

	var (
		want   []string
		bound  []string
		win    window
		ok     bool
		kept   [][2]int // in-place statements: orig index, index in the new run
		before build.Expr
		after  build.Expr
	)
	if p > 0 {
		before = s.orig[p-1]
	}
	if q < len(s.orig) {
		after = s.orig[q]
	}
	s.withEdits(repls, func() {
		var fixed []build.Expr
		for m := lo; m < hi; m++ {
			stmt := s.mutated[m]
			if stmt == nil {
				continue
			}
			if !touched[m] {
				kept = append(kept, [2]int{s.origBefore[m], len(fixed)})
			}
			fixed = append(fixed, stmt)
		}
		want = formatEach(s.tree.Type, fixed)
		bound = loadBindings(fixed)
		win, ok = s.window(before, fixed, after)
	})
	if !ok || !s.undamaged(p, q, nil) {
		return textEdit{}, editWithheld
	}
	e, ok := s.sourceEdit(p, q, win, s.orig[p:q], bound)
	if !ok || !s.keptVerbatim(kept, win) {
		return textEdit{}, editWithheld
	}
	if !s.verifyLocal(e, q == len(s.orig), want) {
		return textEdit{}, editNotPlaced
	}
	return e, editReady
}

// fullEdit builds the edit by formatting and comparing every statement.
func (s *fixSynthesizer) fullEdit(repls []warn.LinterReplacement) (textEdit, editStatus) {
	if s.origText == nil {
		s.origText = formatEach(s.tree.Type, s.orig)
	}
	var (
		want    []string
		bound   []string
		win     window
		ok      bool
		kept    [][2]int
		p, q, r int
	)
	s.withEdits(repls, func() {
		fixed := nonNil(s.mutated)
		want = formatEach(s.tree.Type, fixed)
		p, q, r = changedRange(s.origText, want)
		at := make(map[build.Expr]int, r-p)
		for j, stmt := range fixed[p:r] {
			at[stmt] = j
		}
		for k := p; k < q; k++ {
			if j, ok := at[s.orig[k]]; ok && s.origText[k] == want[p+j] {
				kept = append(kept, [2]int{k, j})
			}
		}
		var before, after build.Expr
		if p > 0 {
			before = fixed[p-1]
		}
		if r < len(fixed) {
			after = fixed[r]
		}
		bound = loadBindings(fixed[p:r])
		win, ok = s.window(before, fixed[p:r], after)
	})
	if !ok || !s.undamaged(p, q, s.origText) {
		return textEdit{}, editWithheld
	}
	e, ok := s.sourceEdit(p, q, win, s.orig[p:q], bound)
	if !ok || !s.keptVerbatim(kept, win) || !s.verifyFull(e, want) {
		return textEdit{}, editWithheld
	}
	return e, editReady
}

// undamaged reports whether orig[p:q] formats as the shared tree's
// statements do. text, when given, holds the formatted orig statements.
func (s *fixSynthesizer) undamaged(p, q int, text []string) bool {
	for k := p; k < q; k++ {
		got := ""
		if text != nil {
			got = text[k]
		} else {
			got = formatStmts(s.tree.Type, []build.Expr{s.orig[k]})
		}
		want, ok := s.pristine[k]
		if !ok {
			want = formatStmts(s.tree.Type, []build.Expr{s.facts.pristine.Stmt[k]})
			s.pristine[k] = want
		}
		if got != want {
			return false
		}
	}
	return true
}

// keptVerbatim reports whether every unchanged statement that the edit
// spans is already written exactly as the formatter would write it, so the
// edit does not reformat it. Blank lines after a statement are not compared.
func (s *fixSynthesizer) keptVerbatim(kept [][2]int, win window) bool {
	for _, kj := range kept {
		k, j := kj[0], kj[1]
		end := len(s.content)
		if k+1 < len(s.orig) {
			end = stmtStart(s.orig[k+1])
		}
		raw := strings.TrimRight(string(s.content[stmtStart(s.orig[k]):end]), " \t\r\n")
		formatted := strings.TrimRight(win.text[win.cuts[j]:win.cuts[j+1]], " \t\n")
		if raw != strings.TrimRight(matchLineEndings(formatted, s.content), " \t\r\n") {
			return false
		}
	}
	return true
}

// withEdits applies repls to the tree, calls fn, and rolls the edits back
// in reverse order.
func (s *fixSynthesizer) withEdits(repls []warn.LinterReplacement, fn func()) {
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
	fn()
}

// window is the formatted text of a run of new statements, with the start
// offset of each statement in cuts and the end of the run as the last cut.
type window struct {
	text string
	cuts []int
}

func (w window) run() string { return w.text[w.cuts[0]:w.cuts[len(w.cuts)-1]] }

// window formats the new statements with their unchanged neighbours, so the
// blank lines around them follow buildifier's rules. An empty run has no
// text.
func (s *fixSynthesizer) window(before build.Expr, stmts []build.Expr, after build.Expr) (window, bool) {
	if len(stmts) == 0 {
		return window{cuts: []int{0, 0}}, true
	}
	all := make([]build.Expr, 0, len(stmts)+2)
	first := 0
	if before != nil {
		all = append(all, before)
		first = 1
	}
	all = append(all, stmts...)
	if after != nil {
		all = append(all, after)
	}
	w := &build.File{Type: s.tree.Type, Stmt: all}
	if after == nil {
		w.After = s.tree.After
	}
	text := string(printer.FormatWithoutRewriting(w))
	parsed, err := parseAs(s.tree.Type, "", []byte(text))
	if err != nil || len(parsed.Stmt) != len(all) {
		return window{}, false
	}
	cuts := make([]int, 0, len(stmts)+1)
	for j := range stmts {
		cuts = append(cuts, stmtStart(parsed.Stmt[first+j]))
	}
	if after != nil {
		cuts = append(cuts, stmtStart(parsed.Stmt[len(all)-1]))
	} else {
		cuts = append(cuts, len(text))
	}
	for i := 1; i < len(cuts); i++ {
		if cuts[i] < cuts[i-1] {
			return window{}, false
		}
	}
	return window{text: text, cuts: cuts}, true
}

// sourceEdit replaces the source of the statements old = orig[p:q] with the
// new run. When the new run is empty the statements' lines are deleted,
// keeping their leading comments.
func (s *fixSynthesizer) sourceEdit(p, q int, win window, old []build.Expr, bound []string) (textEdit, bool) {
	removed := subtract(loadBindings(old), bound)
	if win.run() == "" && q > p {
		start, end, text, ok := deletion(s.content, s.orig, p, q)
		return textEdit{p: p, q: q, start: start, end: end, text: matchLineEndings(text, s.content), removed: removed}, ok
	}
	start, end, ok := sourceRange(s.content, s.orig, p, q)
	if !ok {
		return textEdit{}, false
	}
	return textEdit{p: p, q: q, start: start, end: end, text: matchLineEndings(win.run(), s.content), removed: removed}, true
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
	got, err := parseAs(s.tree.Type, s.tree.Path, []byte(e.text))
	if err != nil || len(got.Before) > 0 {
		return false
	}
	var after []build.Comment
	if toEOF && e.text != "" {
		after = s.tree.After
	}
	return commentsText(s.tree.Type, got.After) == commentsText(s.tree.Type, after) &&
		sameStatements(s.tree.Type, got.Stmt, want)
}

// verifyFull parses the edited source and checks that every statement formats
// exactly like the corresponding statement of the edited tree, and that
// file-level comments are unchanged.
func (s *fixSynthesizer) verifyFull(e textEdit, want []string) bool {
	edited := make([]byte, 0, len(s.content)-(e.end-e.start)+len(e.text))
	edited = append(edited, s.content[:e.start]...)
	edited = append(edited, e.text...)
	edited = append(edited, s.content[e.end:]...)

	got, err := parseAs(s.tree.Type, s.tree.Path, edited)
	if err != nil {
		return false
	}
	return commentsText(s.tree.Type, got.Before) == commentsText(s.tree.Type, s.tree.Before) &&
		commentsText(s.tree.Type, got.After) == commentsText(s.tree.Type, s.tree.After) &&
		sameStatements(s.tree.Type, got.Stmt, want)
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

// lineOf returns the 1-based line of a byte offset using a precomputed line
// index so synthesizing thousands of fixes stays O(log L) instead of O(L).
func (s *fixSynthesizer) lineOf(offset int) int {
	if s.lineStarts == nil {
		s.lineStarts = computeLineStarts(s.content)
	}
	offset = max(0, min(offset, len(s.content)))
	return sort.SearchInts(s.lineStarts, offset+1)
}

func computeLineStarts(content []byte) []int {
	starts := []int{0}
	for i, b := range content {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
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

// deletion returns the edit that deletes the lines holding stmts[p:q] but
// keeps the leading comments of stmts[p]. Kept comments would then precede
// the next statement, so they are followed by a blank line to stay detached
// from it; if they hold a suppression directive, which would start applying
// to the next statement, there is no safe edit. Without kept comments, the
// blank lines after the statements go too when the line before them is
// blank (or they start the file), so one separating blank line remains.
func deletion(content []byte, stmts []build.Expr, p, q int) (start, end int, text string, ok bool) {
	first, _ := stmts[p].Span()
	start = lineStartOf(content, first.Byte)
	if len(bytes.TrimSpace(content[start:first.Byte])) != 0 {
		return 0, 0, "", false
	}
	last := stmts[q-1]
	_, stop := last.Span()
	e := stop.Byte
	for _, c := range last.Comment().Suffix {
		if _, ce := c.Span(); ce.Byte > e {
			e = ce.Byte
		}
	}
	if e > len(content) {
		return 0, 0, "", false
	}
	end = nextLine(content, e)
	if len(bytes.TrimSpace(content[e:end])) != 0 {
		return 0, 0, "", false
	}
	kept := stmts[p].Comment().Before
	for _, c := range kept {
		if isDirective(c.Token) {
			return 0, 0, "", false
		}
	}
	if len(kept) == 0 && start != 0 && !isBlank(content[lineStartOf(content, start-1):start]) {
		return start, end, "", true
	}
	for end < len(content) {
		next := nextLine(content, end)
		if !isBlank(content[end:next]) {
			break
		}
		end = next
	}
	if len(kept) > 0 && end < len(content) {
		text = "\n"
	}
	return start, end, text, true
}

// isDirective reports whether a comment holds a suppression directive of
// skylint, buildifier or buildozer.
func isDirective(comment string) bool {
	c := strings.ToLower(comment)
	return strings.Contains(c, "skylint:") || strings.Contains(c, "buildifier:") || strings.Contains(c, "buildozer:")
}

func lineStartOf(content []byte, offset int) int {
	return bytes.LastIndexByte(content[:offset], '\n') + 1
}

// nextLine returns the offset after the newline that ends the line holding
// offset, or the end of content.
func nextLine(content []byte, offset int) int {
	if i := bytes.IndexByte(content[offset:], '\n'); i >= 0 {
		return offset + i + 1
	}
	return len(content)
}

func isBlank(line []byte) bool { return len(bytes.TrimSpace(line)) == 0 }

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

// loadBindings returns the names bound by the load statements in stmts.
func loadBindings(stmts []build.Expr) []string {
	var names []string
	for _, stmt := range stmts {
		if load, ok := stmt.(*build.LoadStmt); ok {
			for _, to := range load.To {
				names = append(names, to.Name)
			}
		}
	}
	return names
}

// subtract returns the elements of a that are not in b.
func subtract(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// containsAll reports whether have holds every element of want, counting
// repeats.
func containsAll(have, want []string) bool {
	count := make(map[string]int, len(have))
	for _, h := range have {
		count[h]++
	}
	for _, w := range want {
		if count[w] == 0 {
			return false
		}
		count[w]--
	}
	return true
}

// literals holds the comments of a source text and the start columns of its
// string literals that span several lines.
type literals struct {
	comments      []string
	multiLineCols []int
}

// scanLiterals finds comments and multi-line string literals in Starlark
// source that starts outside any literal. A "#" inside a string is not a
// comment.
func scanLiterals(src string) literals {
	var out literals
	for i := 0; i < len(src); {
		switch c := src[i]; c {
		case '#':
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = len(src) - i
			}
			out.comments = append(out.comments, strings.TrimSpace(src[i:i+end]))
			i += end
		case '"', '\'':
			start := i
			if strings.HasPrefix(src[i:], strings.Repeat(string(c), 3)) {
				i += 3
				for i < len(src) && !strings.HasPrefix(src[i:], strings.Repeat(string(c), 3)) {
					if src[i] == '\\' {
						i++
					}
					i++
				}
				i += 3
			} else {
				i++
				for i < len(src) && src[i] != c && src[i] != '\n' {
					if src[i] == '\\' {
						i++
					}
					i++
				}
				i++
			}
			i = min(i, len(src))
			if strings.Contains(src[start:i], "\n") {
				out.multiLineCols = append(out.multiLineCols, start-(strings.LastIndexByte(src[:start], '\n')+1))
			}
		default:
			i++
		}
	}
	return out
}

// formatEach formats every statement on its own. FormatWithoutRewriting is
// used because printer.Format rewrites (sorts, normalizes) the tree in place.
func formatEach(t build.FileType, stmts []build.Expr) []string {
	out := make([]string, len(stmts))
	for i, stmt := range stmts {
		out[i] = formatStmts(t, []build.Expr{stmt})
	}
	return out
}

func formatStmts(t build.FileType, stmts []build.Expr) string {
	return string(printer.FormatWithoutRewriting(&build.File{Type: t, Stmt: stmts}))
}

// commentsText formats file-level comments.
func commentsText(t build.FileType, comments []build.Comment) string {
	return string(printer.FormatWithoutRewriting(&build.File{Type: t, Comments: build.Comments{After: comments}}))
}

// parseAs parses data as a file of type t. The buildtools parser does not
// depend on the file type; it only selects formatting rules.
func parseAs(t build.FileType, path string, data []byte) (*build.File, error) {
	return parsecompat.Parse(t, path, data)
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
	trimStart, trimEnd := start+pre, end-suf
	trimmed := text[pre : len(text)-suf]
	// Preserve CRLF pairs even when the original edit itself starts or ends
	// between the two bytes. Expanding the edit keeps its output identical.
	if trimStart > 0 && trimStart < len(content) && content[trimStart-1] == '\r' && content[trimStart] == '\n' {
		trimStart--
		trimmed = "\r" + trimmed
	}
	if trimEnd > 0 && trimEnd < len(content) && content[trimEnd-1] == '\r' && content[trimEnd] == '\n' {
		trimEnd++
		trimmed += "\n"
	}
	return trimStart, trimEnd, trimmed
}
