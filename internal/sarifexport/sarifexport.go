// Package sarifexport maps Starlark tool findings onto sarif-go results.
//
// Findings that cannot be represented are recorded as notifications by
// default. Callers may require every finding to be exported. A finding whose
// file or position sarif-go cannot represent degrades, per finding, to a
// coarser region or to a tool execution notification that names the file and
// line. Callers keep their own exit-code policy; nothing here changes it.
package sarifexport

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	sarif "github.com/albertocavalcante/sarif-go"
)

// LineModel describes how a tool numbers lines in its findings.
type LineModel int

const (
	// LFLines splits lines on '\n' only and counts '\r' as an ordinary
	// character, as buildtools does.
	LFLines LineModel = iota
	// UniversalLines treats "\r\n", "\r" and "\n" as one line break each, as
	// go.starlark.net and SARIF do.
	UniversalLines
)

// Finding is a tool finding in the tool's own coordinates: one-based lines in
// its LineModel and one-based code-point columns. Zero means unknown.
type Finding struct {
	// File is the path exactly as the tool read it.
	File                             string
	RuleID, Message, Level           string
	Line, Column, EndLine, EndColumn int
	// Fix is an optional suggested edit in the file's source snapshot.
	Fix *Replacement
}

// Replacement replaces the bytes [Start, End) of the source snapshot.
type Replacement struct {
	Start, End int
	Text       string
}

// Report collects findings and execution failures for one SARIF run.
type Report struct {
	root, resolvedRoot, rootURI string
	model                       LineModel
	sources                     map[string][]byte
	files                       map[string]*file
	findings                    []sarif.Finding
	notes                       []string
	omitted                     []string
	remark                      string
	requireComplete             bool
}

type file struct {
	path    string // repository-relative path; empty when unrepresentable
	reason  string // why path is empty
	content []byte
	known   bool // content holds the analyzed snapshot
	source  *sarif.Source
	starts  []int // byte offsets of line starts in the tool's line model
	breaks  []int // offsets just after each SARIF line break; built on demand
}

// New starts a report whose paths are relative to root, a native directory
// resolved from the working directory.
func New(root string, model LineModel) (*Report, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolving --sarif-root: %w", err)
	}
	uri, err := sarif.RootURI(abs)
	if err != nil {
		return nil, fmt.Errorf("resolving --sarif-root: %w", err)
	}
	r := &Report{root: abs, rootURI: uri, model: model, sources: map[string][]byte{}, files: map[string]*file{}}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != abs {
		r.resolvedRoot = resolved
	}
	return r, nil
}

// RequireCompleteFindings rejects output if any finding cannot be represented.
// Omitted suggested fixes still produce notifications without dropping findings.
func (r *Report) RequireCompleteFindings() { r.requireComplete = true }

// AddSource records the exact bytes the tool analyzed for file. Call it
// before adding that file's findings. Findings in files without a snapshot
// keep the tool's line and lose their columns.
func (r *Report) AddSource(file string, content []byte) {
	r.sources[file] = content
}

// Fail records a tool execution failure, such as a file that could not be
// read. The message should name the file.
func (r *Report) Fail(message string) {
	r.notes = append(r.notes, message)
}

// Note sets a remark about the run. Unlike a failure, it leaves the run successful. An
// empty message is none.
func (r *Report) Note(message string) { r.remark = message }

// Name returns how the text of a report names a file: relative to the root, like the
// results, or without its directories if it is not below the root. Reports are shared, so
// they should not tell where the checkout is.
func (r *Report) Name(file string) string {
	if rel, _ := r.relative(file); rel != "" {
		return rel
	}
	return filepath.Base(file)
}

// Add exports one finding, degrading it rather than dropping it.
func (r *Report) Add(f Finding) {
	fl := r.file(f.File)
	where := describe(f.File, f.Line)
	if fl.path == "" {
		note := notDisplayed(where, f, fl.reason)
		r.notes = append(r.notes, note)
		r.omitted = append(r.omitted, note)
		return
	}
	region, err := fl.region(f.Line, f.Column, f.EndLine, f.EndColumn)
	if err != nil {
		note := notDisplayed(where, f, err.Error())
		r.notes = append(r.notes, note)
		r.omitted = append(r.omitted, note)
		return
	}
	out := sarif.Finding{
		Path: fl.path, RuleID: f.RuleID, Message: f.Message, Level: f.Level,
		Line: region.Line, Column: region.Column, EndLine: region.EndLine, EndColumn: region.EndColumn,
	}
	if f.Fix != nil {
		edit, err := fl.edit(*f.Fix)
		if err != nil {
			r.notes = append(r.notes, fmt.Sprintf("%s: suggested fix for %s omitted from SARIF: %v", where, f.RuleID, err))
		} else {
			out.Fixes = []sarif.Fix{{Description: "Apply suggested fix", Edits: []sarif.Edit{edit}}}
		}
	}
	r.findings = append(r.findings, out)
}

// Write builds and writes the report. tool.RootURI is set from the root.
// Unrepresentable findings become notifications unless complete findings are
// required, in which case the report is rejected before writing.
func (r *Report) Write(w io.Writer, tool sarif.Tool) error {
	tool.RootURI = r.rootURI
	if r.requireComplete && len(r.omitted) > 0 {
		return fmt.Errorf("incomplete SARIF: %s", strings.Join(r.omitted, "; "))
	}
	report, err := sarif.Build(tool, r.findings, r.notes)
	if err != nil {
		var kept []sarif.Finding
		notes := append([]string(nil), r.notes...)
		for _, f := range r.findings {
			if _, err := sarif.Build(tool, []sarif.Finding{f}, nil); err != nil {
				if r.requireComplete {
					return fmt.Errorf("incomplete SARIF: %s:%d: %s: %w", f.Path, f.Line, f.RuleID, err)
				}
				notes = append(notes, fmt.Sprintf("%s:%d: %s %s not exported as a SARIF result (sarif-go rejected it: %v): %s", f.Path, f.Line, f.Level, f.RuleID, err, f.Message))
				continue
			}
			kept = append(kept, f)
		}
		if report, err = sarif.Build(tool, kept, notes); err != nil {
			return fmt.Errorf("building SARIF report: %w", err)
		}
	}
	if r.remark != "" {
		if err := report.Notify("note", r.remark); err != nil {
			return err
		}
	}
	var buf bytes.Buffer
	if err := sarif.Write(&buf, report); err != nil {
		return err
	}
	_, err = w.Write(buf.Bytes())
	return err
}

func (r *Report) file(name string) *file {
	if fl, ok := r.files[name]; ok {
		return fl
	}
	fl := &file{}
	fl.path, fl.reason = r.relative(name)
	if content, ok := r.sources[name]; ok {
		fl.content, fl.known = content, true
		if source, err := sarif.NewSource(content); err == nil {
			fl.source = source
		}
		fl.starts = lineStarts(content, r.model)
	}
	r.files[name] = fl
	return fl
}

// relative maps a native path to the repository-relative path sarif-go
// writes, or explains why it cannot. Symlinks are resolved on the root and on
// the file's directory only when the lexical paths disagree, so a symlinked
// working directory or root (macOS /var and /private/var) still matches, and
// a symlinked file keeps the name the checkout gives it.
func (r *Report) relative(name string) (string, string) {
	if name == "" {
		return "", "file path is empty"
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err.Error()
	}
	rel, err := sarif.RelativePath(r.root, abs)
	if err != nil {
		resolvedRoot := r.resolvedRoot
		if resolvedRoot == "" {
			resolvedRoot = r.root
		}
		if dir, derr := filepath.EvalSymlinks(filepath.Dir(abs)); derr == nil {
			if alt, aerr := sarif.RelativePath(resolvedRoot, filepath.Join(dir, filepath.Base(abs))); aerr == nil {
				rel, err = alt, nil
			}
		}
	}
	if err != nil {
		return "", fmt.Sprintf("file is outside --sarif-root %s", r.root)
	}
	if reason := Unrepresentable(rel); reason != "" {
		return "", reason
	}
	return rel, ""
}

// Unrepresentable explains why sarif-go v0.1.0 cannot write rel, a
// slash-separated repository-relative path, as the URI of that exact file. It
// returns "" when the path is safe.
func Unrepresentable(rel string) string {
	switch {
	case !utf8.ValidString(rel):
		return "file name is not valid UTF-8"
	case strings.ContainsRune(rel, 0):
		return "file name contains NUL"
	case strings.Contains(rel, ":"):
		return `file name contains ":", which sarif-go rejects`
	case filepath.Separator != '\\' && strings.Contains(rel, `\`):
		return `file name contains "\", which sarif-go would rewrite to "/" and so name a different file`
	case rel == "." || path.Clean(rel) != rel || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/"):
		return "path is not a clean repository-relative path"
	}
	return ""
}

func lineStarts(content []byte, model LineModel) []int {
	starts := []int{0}
	for i := 0; i < len(content); i++ {
		switch {
		case content[i] == '\n':
			starts = append(starts, i+1)
		case content[i] == '\r' && model == UniversalLines:
			if i+1 < len(content) && content[i+1] == '\n' {
				i++
			}
			starts = append(starts, i+1)
		}
	}
	return starts
}

// lineEnd returns the byte offset where the tool's one-based line ends,
// excluding its terminator.
func (fl *file) lineEnd(line int) int {
	if line < len(fl.starts) {
		end := fl.starts[line] - 1
		if end > fl.starts[line-1] && fl.content[end] == '\n' && fl.content[end-1] == '\r' {
			end--
		}
		return end
	}
	return len(fl.content)
}

// offset converts a tool position to a byte offset in the snapshot.
func (fl *file) offset(line, column int) (int, error) {
	if line < 1 || line > len(fl.starts) {
		return 0, fmt.Errorf("line %d is outside the file", line)
	}
	at, end := fl.starts[line-1], fl.lineEnd(line)
	for n := 1; n < column; n++ {
		if at >= end {
			return 0, fmt.Errorf("column %d is outside line %d", column, line)
		}
		_, size := utf8.DecodeRune(fl.content[at:end])
		at += size
	}
	return at, nil
}

// sarifLine returns the one-based SARIF line ("\r\n", "\r" and "\n" breaks)
// containing offset. It works on bytes, so it also serves files that are not
// valid UTF-8. The break table is built once per file and searched, so many
// findings in one large file stay linear.
func (fl *file) sarifLine(offset int) int {
	if fl.breaks == nil {
		fl.breaks = []int{}
		for i, c := range fl.content {
			// A "\r\n" pair counts once, at its '\r'.
			if c == '\r' || (c == '\n' && (i == 0 || fl.content[i-1] != '\r')) {
				fl.breaks = append(fl.breaks, i+1)
			}
		}
	}
	// Count the breaks whose byte lies before offset.
	return 1 + sort.SearchInts(fl.breaks, offset+1)
}

// region maps a tool range to SARIF coordinates. It falls back to the start
// alone when the end does not map, and to a line-only region when the column
// does not map or the file is not valid UTF-8. It fails only when the line is
// outside the file.
func (fl *file) region(line, column, endLine, endColumn int) (sarif.Region, error) {
	if !fl.known {
		if line < 1 {
			return sarif.Region{}, fmt.Errorf("line %d is unknown", line)
		}
		return sarif.Region{Line: line}, nil
	}
	if line < 1 || line > len(fl.starts) {
		return sarif.Region{}, fmt.Errorf("line %d is outside the file", line)
	}
	lineOnly := func() sarif.Region { return sarif.Region{Line: fl.sarifLine(fl.starts[line-1])} }
	if fl.source == nil || column < 1 {
		return lineOnly(), nil
	}
	start, err := fl.offset(line, column)
	if err != nil {
		return lineOnly(), nil
	}
	l, c, err := fl.source.At(start)
	if err != nil {
		return lineOnly(), nil
	}
	out := sarif.Region{Line: l, Column: c}
	if endLine > 0 && endColumn > 0 {
		if end, err := fl.offset(endLine, endColumn); err == nil {
			if el, ec, err := fl.source.At(end); err == nil && (el > l || (el == l && ec > c)) {
				out.EndLine, out.EndColumn = el, ec
			}
		}
	}
	return out, nil
}

func (fl *file) edit(fix Replacement) (sarif.Edit, error) {
	switch {
	case fl.source == nil && fl.known:
		return sarif.Edit{}, errors.New("source is not valid UTF-8")
	case fl.source == nil:
		return sarif.Edit{}, errors.New("source snapshot unavailable")
	case !utf8.ValidString(fix.Text):
		return sarif.Edit{}, errors.New("replacement text is not valid UTF-8")
	}
	region, err := fl.source.Region(fix.Start, fix.End)
	if err != nil {
		return sarif.Edit{}, err
	}
	return sarif.Edit{Path: fl.path, Region: region, Text: fix.Text}, nil
}

func describe(name string, line int) string {
	if !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		name = strconv.Quote(name)
	}
	if line > 0 {
		return fmt.Sprintf("%s:%d", name, line)
	}
	return name
}

func notDisplayed(where string, f Finding, reason string) string {
	return fmt.Sprintf("%s: %s %s not exported as a SARIF result (%s): %s", where, f.Level, f.RuleID, reason, f.Message)
}
