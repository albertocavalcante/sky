package coverage

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html/template"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Reporter outputs coverage data in various formats.
type Reporter interface {
	// Report outputs the coverage report to the writer.
	Report(w io.Writer, report *Report) error
}

// -----------------------------------------------------------------------------
// Text Reporter
// -----------------------------------------------------------------------------

// TextReporter outputs coverage in human-readable text format.
type TextReporter struct {
	// Verbose enables detailed per-file output.
	Verbose bool

	// ShowMissing shows line numbers that weren't covered.
	ShowMissing bool
}

// Report implements Reporter.
func (r *TextReporter) Report(out io.Writer, report *Report) error {
	report = report.snapshot()
	w := &errWriter{w: out}

	// Header
	writef(w, "Coverage Report\n")
	writef(w, "===============\n\n")

	// Per-file details
	if r.Verbose {
		for _, path := range report.FilePaths() {
			fc := report.Files[path]
			pct := fc.Lines.Percentage()
			writef(w, "%-60s %6.1f%% (%d/%d lines)\n",
				truncatePath(path, 60),
				pct,
				fc.Lines.CoveredLines,
				fc.Lines.TotalLines,
			)

			if r.ShowMissing && fc.Lines.CoveredLines < fc.Lines.TotalLines {
				missing := r.getMissingLines(fc)
				if len(missing) > 0 {
					writef(w, "  Missing: %s\n", formatLineRanges(missing))
				}
			}
		}
		writef(w, "\n")
	}

	// Summary
	writef(w, "Total: %.1f%% (%d/%d lines)\n",
		report.Percentage(),
		report.CoveredLines,
		report.TotalLines,
	)

	return w.err
}

func (r *TextReporter) getMissingLines(fc *FileCoverage) []int {
	var missing []int
	for _, line := range fc.Lines.Lines() {
		if fc.Lines.Hits[line] == 0 {
			missing = append(missing, line)
		}
	}
	return missing
}

// formatLineRanges formats line numbers as ranges (e.g., "1-5, 10, 15-20").
func formatLineRanges(lines []int) string {
	if len(lines) == 0 {
		return ""
	}

	var parts []string
	start := lines[0]
	end := lines[0]

	for i := 1; i < len(lines); i++ {
		if lines[i] == end+1 {
			end = lines[i]
		} else {
			parts = append(parts, formatRange(start, end))
			start = lines[i]
			end = lines[i]
		}
	}
	parts = append(parts, formatRange(start, end))

	return strings.Join(parts, ", ")
}

func formatRange(start, end int) string {
	if start == end {
		return fmt.Sprintf("%d", start)
	}
	return fmt.Sprintf("%d-%d", start, end)
}

func truncatePath(path string, maxLen int) string {
	if len(path) <= maxLen {
		return path
	}
	start := len(path) - maxLen + 3
	for start < len(path) && !utf8.RuneStart(path[start]) {
		start++
	}
	return "..." + path[start:]
}

// -----------------------------------------------------------------------------
// JSON Reporter
// -----------------------------------------------------------------------------

// JSONReporter outputs coverage in JSON format.
type JSONReporter struct {
	// Pretty enables indented output.
	Pretty bool
}

// JSONReport is the JSON output structure.
type JSONReport struct {
	SchemaVersion int           `json:"schema_version"`
	Timestamp     string        `json:"timestamp"`
	TotalLines    int           `json:"total_lines"`
	CoveredLines  int           `json:"covered_lines"`
	Percentage    float64       `json:"percentage"`
	Files         []JSONFileCov `json:"files"`
}

// JSONFileCov is per-file coverage in JSON.
type JSONFileCov struct {
	Source       string      `json:"source,omitempty"`
	Path         string      `json:"path"`
	TotalLines   int         `json:"total_lines"`
	CoveredLines int         `json:"covered_lines"`
	Percentage   float64     `json:"percentage"`
	Lines        []int       `json:"missing_lines,omitempty"`
	Hits         map[int]int `json:"lines"`
}

// NewJSONReport snapshots report in the versioned shared format.
func NewJSONReport(report *Report) JSONReport {
	report = report.snapshot()

	jr := JSONReport{
		SchemaVersion: 2,
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
		Files:         make([]JSONFileCov, 0),
		TotalLines:    report.TotalLines,
		CoveredLines:  report.CoveredLines,
		Percentage:    report.Percentage(),
	}

	for _, path := range report.FilePaths() {
		fc := report.Files[path]
		jfc := JSONFileCov{
			Source:       fc.Source,
			Path:         path,
			Hits:         fc.Lines.Hits,
			TotalLines:   fc.Lines.TotalLines,
			CoveredLines: fc.Lines.CoveredLines,
			Percentage:   fc.Lines.Percentage(),
		}

		// Include missing lines
		for _, line := range fc.Lines.Lines() {
			if fc.Lines.Hits[line] == 0 {
				jfc.Lines = append(jfc.Lines, line)
			}
		}

		jr.Files = append(jr.Files, jfc)
	}

	return jr
}

// Report implements Reporter.
func (r *JSONReporter) Report(w io.Writer, report *Report) error {
	jr := NewJSONReport(report)
	var data []byte
	var err error
	if r.Pretty {
		data, err = json.MarshalIndent(jr, "", "  ")
	} else {
		data, err = json.Marshal(jr)
	}
	if err != nil {
		return fmt.Errorf("encoding JSON: %w", err)
	}

	ew := &errWriter{w: w}
	_, _ = ew.Write(data)
	_, _ = ew.Write([]byte("\n"))
	return ew.err
}

// DecodeJSON accepts both legacy path-keyed skytest data and versioned or
// unversioned report arrays. Totals are recomputed from validated line hits.
func DecodeJSON(data []byte) (*Report, error) {
	var envelope struct {
		SchemaVersion int             `json:"schema_version"`
		Files         json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.Files) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Files), []byte("null")) {
		return nil, fmt.Errorf("coverage data is missing files")
	}
	if envelope.SchemaVersion != 0 && envelope.SchemaVersion != 2 {
		return nil, fmt.Errorf("unsupported coverage schema version %d", envelope.SchemaVersion)
	}
	if envelope.SchemaVersion == 2 && (len(envelope.Files) == 0 || envelope.Files[0] != '[') {
		return nil, fmt.Errorf("coverage schema version 2 requires a files array")
	}
	type fileData struct {
		Source string         `json:"source"`
		Lines  map[string]int `json:"lines"`
	}
	files := make(map[string]fileData)
	if len(envelope.Files) > 0 && envelope.Files[0] == '[' {
		var list []struct {
			Path string `json:"path"`
			fileData
		}
		if err := json.Unmarshal(envelope.Files, &list); err != nil {
			return nil, err
		}
		for _, file := range list {
			if file.Path == "" {
				return nil, fmt.Errorf("coverage entry has empty path")
			}
			if file.Lines == nil {
				return nil, fmt.Errorf("%s: missing lines", file.Path)
			}
			if _, exists := files[file.Path]; exists {
				return nil, fmt.Errorf("duplicate coverage path %q", file.Path)
			}
			files[file.Path] = file.fileData
		}
	} else if len(envelope.Files) > 0 {
		if err := json.Unmarshal(envelope.Files, &files); err != nil {
			return nil, err
		}
	}
	report := NewReport()
	for path, file := range files {
		fc := report.AddFile(path)
		fc.Source = file.Source
		for lineText, hits := range file.Lines {
			line, err := strconv.Atoi(lineText)
			if err != nil || line < 1 {
				return nil, fmt.Errorf("%s: invalid line key %q (must be a positive integer)", path, lineText)
			}
			if hits < 0 {
				return nil, fmt.Errorf("%s: line %q has negative hit count %d", path, lineText, hits)
			}
			fc.Lines.Hits[line] = hits
		}
	}
	report.Compute()
	return report, nil
}

// -----------------------------------------------------------------------------
// Cobertura XML Reporter
// -----------------------------------------------------------------------------

// CoberturaReporter outputs coverage in Cobertura XML format.
// This is compatible with most CI systems (Jenkins, GitLab, etc.).
type CoberturaReporter struct {
	// SourceDir is the source directory for relative paths.
	SourceDir string
}

// Cobertura XML structures
type coberturaCoverage struct {
	XMLName         xml.Name          `xml:"coverage"`
	LineRate        string            `xml:"line-rate,attr"`
	BranchRate      string            `xml:"branch-rate,attr"`
	Version         string            `xml:"version,attr"`
	Timestamp       int64             `xml:"timestamp,attr"`
	LinesValid      int               `xml:"lines-valid,attr"`
	LinesCovered    int               `xml:"lines-covered,attr"`
	BranchesValid   int               `xml:"branches-valid,attr"`
	BranchesCovered int               `xml:"branches-covered,attr"`
	Complexity      int               `xml:"complexity,attr"`
	Sources         coberturaSources  `xml:"sources"`
	Packages        coberturaPackages `xml:"packages"`
}

type coberturaSources struct {
	Source []string `xml:"source"`
}

type coberturaPackages struct {
	Package []coberturaPackage `xml:"package"`
}

type coberturaPackage struct {
	Name       string           `xml:"name,attr"`
	LineRate   string           `xml:"line-rate,attr"`
	BranchRate string           `xml:"branch-rate,attr"`
	Complexity int              `xml:"complexity,attr"`
	Classes    coberturaClasses `xml:"classes"`
}

type coberturaClasses struct {
	Class []coberturaClass `xml:"class"`
}

type coberturaClass struct {
	Name       string         `xml:"name,attr"`
	Filename   string         `xml:"filename,attr"`
	LineRate   string         `xml:"line-rate,attr"`
	BranchRate string         `xml:"branch-rate,attr"`
	Complexity int            `xml:"complexity,attr"`
	Lines      coberturaLines `xml:"lines"`
}

type coberturaLines struct {
	Line []coberturaLine `xml:"line"`
}

type coberturaLine struct {
	Number int `xml:"number,attr"`
	Hits   int `xml:"hits,attr"`
}

// Report implements Reporter.
func (r *CoberturaReporter) Report(w io.Writer, report *Report) error {
	report = report.snapshot()

	cov := coberturaCoverage{
		LineRate:      fmt.Sprintf("%.4f", report.Percentage()/100.0),
		BranchRate:    "0",
		Version:       "1.0",
		Timestamp:     time.Now().Unix(),
		LinesValid:    report.TotalLines,
		LinesCovered:  report.CoveredLines,
		BranchesValid: 0,
		Complexity:    0,
	}

	if r.SourceDir != "" {
		cov.Sources.Source = []string{r.SourceDir}
	}

	// Group files by directory (package)
	packages := make(map[string][]string)
	for _, path := range report.FilePaths() {
		dir := filepath.ToSlash(filepath.Dir(r.relativePath(path)))
		packages[dir] = append(packages[dir], path)
	}

	pkgNames := make([]string, 0, len(packages))
	for name := range packages {
		pkgNames = append(pkgNames, name)
	}
	sort.Strings(pkgNames)

	for _, pkgName := range pkgNames {
		files := packages[pkgName]
		pkg := coberturaPackage{
			Name:       pkgName,
			BranchRate: "0",
			Complexity: 0,
		}

		var pkgTotal, pkgCovered int

		for _, path := range files {
			fc := report.Files[path]
			pkgTotal += fc.Lines.TotalLines
			pkgCovered += fc.Lines.CoveredLines

			class := coberturaClass{
				Name:       filepath.Base(path),
				Filename:   filepath.ToSlash(r.relativePath(path)),
				LineRate:   fmt.Sprintf("%.4f", fc.Lines.Percentage()/100.0),
				BranchRate: "0",
				Complexity: 0,
			}

			for _, line := range fc.Lines.Lines() {
				class.Lines.Line = append(class.Lines.Line, coberturaLine{
					Number: line,
					Hits:   fc.Lines.Hits[line],
				})
			}

			pkg.Classes.Class = append(pkg.Classes.Class, class)
		}

		if pkgTotal > 0 {
			pkg.LineRate = fmt.Sprintf("%.4f", float64(pkgCovered)/float64(pkgTotal))
		} else {
			pkg.LineRate = "1.0"
		}

		cov.Packages.Package = append(cov.Packages.Package, pkg)
	}

	ew := &errWriter{w: w}
	_, _ = ew.Write([]byte(xml.Header))
	enc := xml.NewEncoder(ew)
	enc.Indent("", "  ")
	if err := enc.Encode(cov); err != nil {
		return fmt.Errorf("encoding Cobertura XML: %w", err)
	}
	_, _ = ew.Write([]byte("\n"))
	return ew.err
}

// relativePath strips SourceDir only when path is inside it. A relative path
// starts at the working directory.
func (r *CoberturaReporter) relativePath(path string) string {
	if r.SourceDir == "" {
		return path
	}
	source, sourceErr := filepath.Abs(r.SourceDir)
	absolute, pathErr := filepath.Abs(path)
	if sourceErr != nil || pathErr != nil {
		return path
	}
	// Resolve existing paths before checking containment, so a symlink
	// escaping the source directory cannot be reported as an in-tree file.
	// Fall back to lexical paths when a covered file no longer exists.
	originalPath, path := path, absolute
	resolvedSource, sourceErr := filepath.EvalSymlinks(source)
	resolvedPath, pathErr := filepath.EvalSymlinks(path)
	if sourceErr == nil && pathErr == nil {
		source, path = resolvedSource, resolvedPath
	}
	rel, err := filepath.Rel(source, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return originalPath
	}
	return rel
}

// -----------------------------------------------------------------------------
// HTML Reporter
// -----------------------------------------------------------------------------

// HTMLReporter outputs a single, offline HTML file.
type HTMLReporter struct {
	Title string
}

type htmlFile struct {
	Path             string
	Covered, Missing int
	Percentage       float64
	Open, HasSource  bool
	Lines            []htmlLine
}

type htmlLine struct {
	Number, Hits int
	Measured     bool
	Code         []fragment
}

type fragment struct {
	Kind, Text string
}

var highlightKeywords = map[string]bool{
	"and": true, "break": true, "continue": true, "def": true, "elif": true,
	"else": true, "for": true, "if": true, "in": true, "lambda": true,
	"load": true, "not": true, "or": true, "pass": true, "return": true,
	"True": true, "False": true, "None": true,
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// scanStringLiteral returns the end offset of a closed single- or triple-quoted
// Starlark string starting at source[i], or -1 if unclosed.
func scanStringLiteral(source string, i int) int {
	q := source[i]
	if i+2 < len(source) && source[i+1] == q && source[i+2] == q {
		j := i + 3
		for j < len(source) {
			if source[j] == '\\' && j+1 < len(source) {
				j += 2
				continue
			}
			if source[j] == q && j+2 < len(source) && source[j+1] == q && source[j+2] == q {
				return j + 3
			}
			j++
		}
		return -1
	}
	j := i + 1
	for j < len(source) && source[j] != '\n' {
		if source[j] == '\\' && j+1 < len(source) {
			j += 2
			continue
		}
		if source[j] == q {
			return j + 1
		}
		j++
	}
	return -1
}

// Highlight just strings, comments and control words. Keep all source as
// untrusted plain text for html/template, including the unmatched gaps.
func highlight(source string) [][]fragment {
	lines := [][]fragment{nil}
	appendText := func(kind, text string) {
		for {
			part, rest, more := strings.Cut(text, "\n")
			if part != "" {
				i := len(lines) - 1
				lines[i] = append(lines[i], fragment{kind, part})
			}
			if !more {
				return
			}
			lines = append(lines, nil)
			text = rest
		}
	}

	plainStart := 0
	for i := 0; i < len(source); {
		c := source[i]
		switch {
		case c == '#':
			appendText("", source[plainStart:i])
			end := i + 1
			for end < len(source) && source[end] != '\n' {
				end++
			}
			appendText("comment", source[i:end])
			i = end
			plainStart = i

		case c == '"' || c == '\'':
			if end := scanStringLiteral(source, i); end > 0 {
				appendText("", source[plainStart:i])
				appendText("string", source[i:end])
				i = end
				plainStart = i
				continue
			}
			i++

		case isWordByte(c):
			end := i + 1
			for end < len(source) && isWordByte(source[end]) {
				end++
			}
			if highlightKeywords[source[i:end]] {
				appendText("", source[plainStart:i])
				appendText("keyword", source[i:end])
				plainStart = end
			}
			i = end

		default:
			i++
		}
	}
	appendText("", source[plainStart:])
	return lines
}

func htmlLines(fc *FileCoverage) ([]htmlLine, bool) {
	numbers := fc.Lines.Lines()
	// Never look up a path from a profile. If a snapshot is incomplete,
	// keep all measured lines, even sparse numbers beyond the end of the file.
	source := strings.ReplaceAll(fc.Source, "\r\n", "\n")
	source = strings.TrimSuffix(source, "\n")
	if source != "" && len(numbers) > 0 && numbers[len(numbers)-1] <= 1+strings.Count(source, "\n") {
		code := highlight(source)
		lines := make([]htmlLine, len(code))
		for i, parts := range code {
			hits, measured := fc.Lines.Hits[i+1]
			lines[i] = htmlLine{Number: i + 1, Hits: hits, Measured: measured, Code: parts}
		}
		return lines, true
	}
	lines := make([]htmlLine, len(numbers))
	for i, n := range numbers {
		lines[i] = htmlLine{Number: n, Hits: fc.Lines.Hits[n], Measured: true}
	}
	return lines, false
}

// Report implements Reporter.
func (r *HTMLReporter) Report(w io.Writer, report *Report) error {
	report = report.snapshot()
	data := struct {
		Title                   string
		Percentage              float64
		Covered, Total, Missing int
		Files                   []htmlFile
	}{
		Title:      r.Title,
		Percentage: report.Percentage(),
		Covered:    report.CoveredLines,
		Total:      report.TotalLines,
		Missing:    report.TotalLines - report.CoveredLines,
	}
	if data.Title == "" {
		data.Title = "Line coverage"
	}
	opened := false
	for _, path := range report.FilePaths() {
		fc := report.Files[path]
		lines, hasSource := htmlLines(fc)
		missing := fc.Lines.TotalLines - fc.Lines.CoveredLines
		open := !opened && (missing > 0 || data.Missing == 0 && len(lines) > 0)
		opened = opened || open
		data.Files = append(data.Files, htmlFile{
			Path: path, Covered: fc.Lines.CoveredLines, Missing: missing,
			Percentage: fc.Lines.Percentage(), Open: open, HasSource: hasSource, Lines: lines,
		})
	}
	ew := &errWriter{w: w}
	if err := htmlTemplate.Execute(ew, data); err != nil {
		return err
	}
	return ew.err
}

var htmlTemplate = template.Must(template.New("coverage").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<style>
:root {
  color-scheme: light dark;
  --paper: #fff; --ink: #1c2632; --sub: #536172; --rule: #d8dfe5; --wash: #f5f7f9;
  --hit: #12644d; --bar: #168161; --miss: #ab321d; --tint: #fff0ea;
  --accent: #145abe; --string: #12644d; --keyword: #7433a3;
  --mono: ui-monospace, "SFMono-Regular", Consolas, "Liberation Mono", monospace;
}
@media (prefers-color-scheme:dark) {
  :root {
    --paper: #15191e; --ink: #eef2f6; --sub: #adb9c7; --rule: #39434e; --wash: #20262e;
    --hit: #81d9bd; --bar: #59c3a1; --miss: #ffab92; --tint: #392422;
    --accent: #89bcff; --string: #90d5c0; --keyword: #d1aeff;
  }
}
* { box-sizing: border-box }
body { margin: 0; background: var(--paper); color: var(--ink); font: 1rem/1.5 system-ui, sans-serif; font-variant-numeric: tabular-nums }
main { max-width: 62rem; margin: auto; padding: clamp(1rem, 5vw, 3.5rem) clamp(.75rem, 4vw, 2rem); overflow-wrap: anywhere }
header, .total { display: flex; flex-wrap: wrap; gap: .25rem 1rem; align-items: baseline; justify-content: space-between }
h1, p { margin: 0 }
h1 { font-size: 1.4rem; font-weight: 650; letter-spacing: -.025em }
h1 span { color: var(--sub); font-weight: 450 }
.total { font-size: .9375rem; color: var(--sub) }
.total strong { color: var(--ink); font-size: 1.4rem }
.meter { display: flex; height: .3125rem; background: var(--miss); margin: .75rem 0 1.75rem }
.meter span { background: var(--bar) }
.columns, summary { display: grid; grid-template-columns: minmax(0,1fr) repeat(3, 7rem); align-items: baseline; text-align: right; padding: .75rem 1rem; gap: .5rem }
.columns, .note { color: var(--sub); font-size: .875rem }
.columns { padding-block: .5rem; border-bottom: 1px solid var(--rule) }
.columns :first-child, .path { text-align: left }
details { border-bottom: 1px solid var(--rule) }
summary { list-style: none; cursor: pointer; font-weight: 500 }
summary::-webkit-details-marker { display: none }
summary:hover, details[open] summary { background: var(--wash) }
summary:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px }
.path { display: flex; align-items: baseline; gap: .875rem; font: 600 .9375rem/1.5 var(--mono) }
.path::before { content: ""; flex: none; width: .43rem; height: .43rem; border-right: 2px solid; border-bottom: 2px solid; transform: translateY(-.1rem) rotate(-45deg); color: var(--sub) }
details[open] .path::before { transform: translateY(-.18rem) rotate(45deg) }
.miss { color: var(--miss); font-weight: 600 }
.lines { padding-block: .625rem; font: .9375rem/1.75 var(--mono) }
.line { display: grid; grid-template-columns: 4ch 6ch minmax(0,1fr); padding-inline: 1rem; border-left: 3px solid transparent }
.num, .hits { text-align: right; color: var(--sub); user-select: none }
.hits { padding-right: 1ch }
.line code, .state { padding-left: 1.5ch; border-left: 1px solid var(--rule); white-space: pre-wrap; font: inherit; tab-size: 4 }
.line-covered .hits { color: var(--hit) }
.line-uncovered { background: var(--tint); border-left-color: var(--miss) }
.line-uncovered .hits, .line-uncovered .state { color: var(--miss); font-weight: 700 }
.comment { color: var(--sub) }
.keyword { color: var(--keyword); font-weight: 600 }
.string { color: var(--string) }
.note { margin: .875rem 1rem }
.sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%) }
@media (max-width: 40rem) {
  .columns { display: none }
  .meter { margin-bottom: 1rem }
  summary { display: flex; flex-wrap: wrap; gap: .25rem 1rem; padding-inline: .625rem; font-size: .875rem }
  .path { flex-basis: 100% }
  summary .sr { position: static; clip-path: none; width: auto; height: auto; color: inherit }
  .line { padding-inline: .25rem; grid-template-columns: 3ch 5ch minmax(0,1fr) }
  .lines { font-size: .875rem }
  .line code, .state { padding-left: 1ch }
}
</style>
</head>
<body>
<main>
<header>
<h1><span>Sky / </span>{{.Title}}</h1>
{{if .Total}}<p class="total"><span>{{.Covered}} of {{.Total}} lines covered</span><strong>{{printf "%.1f" .Percentage}}%</strong></p>{{end}}
</header>
{{if .Total}}
<div class="meter" aria-hidden="true"><span style="width: {{.Percentage}}%"></span></div>
<div class="columns" aria-hidden="true"><span>File</span><span>Covered</span><span>Missing</span><span>Coverage</span></div>
{{range .Files}}
<details{{if .Open}} open{{end}}>
<summary>
<span class="path">{{.Path}}</span>
<span>{{.Covered}}<span class="sr"> covered</span></span>
<span{{if .Missing}} class="miss"{{end}}>{{.Missing}}<span class="sr"> missing</span></span>
<span>{{if .Lines}}{{printf "%.1f" .Percentage}}%{{else}}—{{end}}<span class="sr"> coverage</span></span>
</summary>
{{if .Lines}}
{{if not .HasSource}}<p class="note">No source saved for this file. Run the tests with <code>-coverage -coverage-source</code> to include it.</p>{{end}}
<div class="lines">
{{range .Lines}}
<div class="line{{if .Measured}}{{if .Hits}} line-covered{{else}} line-uncovered{{end}}{{end}}">
<span class="num"><span class="sr">Line </span>{{.Number}}</span>
<span class="hits">{{if .Measured}}{{.Hits}}×{{end}}</span>
{{if .Code}}<code>{{range .Code}}{{if .Kind}}<span class="{{.Kind}}">{{.Text}}</span>{{else}}{{.Text}}{{end}}{{end}}</code>{{else if .Measured}}<span class="state">{{if .Hits}}Covered{{else}}Missed{{end}}</span>{{else}}<code></code>{{end}}
</div>
{{end}}
</div>
{{else}}<p class="note">No lines measured.</p>{{end}}
</details>
{{end}}
<p class="note">Counts show how often each line ran. <strong class="miss">0×</strong> means the line never ran. A blank count means Sky didn’t measure it.</p>
{{else}}<p class="note">No lines measured. Run a test that executes a Starlark statement with coverage enabled.</p>{{end}}
</main>
</body>
</html>
`))

// -----------------------------------------------------------------------------
// LCOV Reporter
// -----------------------------------------------------------------------------

// LCOVReporter outputs coverage in LCOV tracefile format.
// This is compatible with genhtml and many IDE extensions.
type LCOVReporter struct{}

// Report implements Reporter.
func (r *LCOVReporter) Report(out io.Writer, report *Report) error {
	report = report.snapshot()
	// LCOV has no escaping for record delimiters. Reject unsafe fields before
	// writing anything so filenames or function names cannot forge records.
	for _, path := range report.FilePaths() {
		if strings.ContainsAny(path, "\x00\r\n") {
			return fmt.Errorf("invalid LCOV source path %q: contains a record delimiter", path)
		}
		var names []string
		for name := range report.Files[path].Functions {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if strings.ContainsAny(name, "\x00\r\n") {
				return fmt.Errorf("invalid LCOV function name %q in %q: contains a record delimiter", name, path)
			}
		}
	}
	w := &errWriter{w: out}

	for _, path := range report.FilePaths() {
		fc := report.Files[path]

		// Test name (TN:)
		writef(w, "TN:\n")

		// Source file (SF:)
		writef(w, "SF:%s\n", path)

		// Function coverage (FN:, FNDA:, FNF:, FNH:)
		fnTotal := len(fc.Functions)
		fnHit := 0
		fnNames := make([]string, 0, len(fc.Functions))
		for name := range fc.Functions {
			fnNames = append(fnNames, name)
		}
		sort.Strings(fnNames)
		for _, name := range fnNames {
			fn := fc.Functions[name]
			writef(w, "FN:%d,%s\n", fn.StartLine, name)
			writef(w, "FNDA:%d,%s\n", fn.Hits, name)
			if fn.Hits > 0 {
				fnHit++
			}
		}
		writef(w, "FNF:%d\n", fnTotal)
		writef(w, "FNH:%d\n", fnHit)

		// Line coverage (DA:, LF:, LH:)
		for _, line := range fc.Lines.Lines() {
			writef(w, "DA:%d,%d\n", line, fc.Lines.Hits[line])
		}
		writef(w, "LF:%d\n", fc.Lines.TotalLines)
		writef(w, "LH:%d\n", fc.Lines.CoveredLines)

		// End of record
		writef(w, "end_of_record\n")
	}

	return w.err
}

// errWriter remembers the first write error and turns short writes into
// io.ErrShortWrite, so reporters can write freely and return the error once.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n, err := e.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	e.err = err
	return n, err
}

// writef formats to w; the error is kept in w and reported by the caller.
func writef(w *errWriter, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}
