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
		Lines map[string]int `json:"lines"`
	}
	files := make(map[string]fileData)
	if len(envelope.Files) > 0 && envelope.Files[0] == '[' {
		var list []struct {
			Path  string         `json:"path"`
			Lines map[string]int `json:"lines"`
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
			files[file.Path] = fileData{Lines: file.Lines}
		}
	} else if len(envelope.Files) > 0 {
		if err := json.Unmarshal(envelope.Files, &files); err != nil {
			return nil, err
		}
	}
	report := NewReport()
	for path, file := range files {
		fc := report.AddFile(path)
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

// HTMLReporter outputs coverage as an HTML report.
// Generates a single-file HTML report with embedded CSS.
type HTMLReporter struct {
	// Title is the report title (default: "Coverage Report").
	Title string
}

// htmlTemplateData is the data passed to the HTML template.
type htmlTemplateData struct {
	Title        string
	Percentage   float64
	CoveredLines int
	TotalLines   int
	FileCount    int
	Files        []htmlFileData
	Timestamp    string
}

// htmlFileData is per-file data for the HTML template.
type htmlFileData struct {
	Path         string
	Percentage   float64
	CoveredLines int
	TotalLines   int
	BadgeClass   string
	Lines        []htmlLineData
}

// htmlLineData is per-line data for the HTML template.
type htmlLineData struct {
	Number int
	Hits   int
	Class  string
}

// Report implements Reporter.
func (r *HTMLReporter) Report(w io.Writer, report *Report) error {
	report = report.snapshot()

	title := r.Title
	if title == "" {
		title = "Coverage Report"
	}

	// Build template data
	data := htmlTemplateData{
		Title:        title,
		Percentage:   report.Percentage(),
		CoveredLines: report.CoveredLines,
		TotalLines:   report.TotalLines,
		FileCount:    len(report.Files),
		Timestamp:    time.Now().Format(time.RFC1123),
	}

	for _, path := range report.FilePaths() {
		fc := report.Files[path]
		filePct := fc.Lines.Percentage()

		badgeClass := "badge-good"
		if filePct < 50 {
			badgeClass = "badge-bad"
		} else if filePct < 80 {
			badgeClass = "badge-warn"
		}

		fileData := htmlFileData{
			Path:         path,
			Percentage:   filePct,
			CoveredLines: fc.Lines.CoveredLines,
			TotalLines:   fc.Lines.TotalLines,
			BadgeClass:   badgeClass,
		}

		for _, lineNum := range fc.Lines.Lines() {
			hits := fc.Lines.Hits[lineNum]
			lineClass := "line-covered"
			if hits == 0 {
				lineClass = "line-uncovered"
			}
			fileData.Lines = append(fileData.Lines, htmlLineData{
				Number: lineNum,
				Hits:   hits,
				Class:  lineClass,
			})
		}

		data.Files = append(data.Files, fileData)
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
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>{{.Title}}</title>
<style>
:root {
  --bg: #1a1a2e;
  --bg-card: #16213e;
  --text: #eee;
  --text-muted: #888;
  --covered: #4ade80;
  --uncovered: #f87171;
  --partial: #fbbf24;
  --border: #333;
}
* { box-sizing: border-box; margin: 0; padding: 0; }
body {
  font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.6;
  padding: 2rem;
}
.container { max-width: 1200px; margin: 0 auto; }
h1 { margin-bottom: 0.5rem; }
.summary {
  background: var(--bg-card);
  border-radius: 8px;
  padding: 1.5rem;
  margin-bottom: 2rem;
  display: flex;
  gap: 2rem;
  flex-wrap: wrap;
}
.stat { text-align: center; }
.stat-value { font-size: 2rem; font-weight: bold; }
.stat-label { color: var(--text-muted); font-size: 0.875rem; }
.progress-bar {
  width: 200px;
  height: 8px;
  background: var(--border);
  border-radius: 4px;
  overflow: hidden;
  margin-top: 0.5rem;
}
.progress-fill {
  height: 100%;
  background: var(--covered);
  transition: width 0.3s;
}
.files { margin-top: 1rem; }
.file {
  background: var(--bg-card);
  border-radius: 8px;
  margin-bottom: 1rem;
  overflow: hidden;
}
.file-header {
  padding: 1rem;
  display: flex;
  justify-content: space-between;
  align-items: center;
  cursor: pointer;
  border-bottom: 1px solid var(--border);
}
.file-header:hover { background: rgba(255,255,255,0.05); }
.file-name { font-family: monospace; font-weight: 500; }
.file-stats { display: flex; gap: 1rem; align-items: center; }
.badge {
  padding: 0.25rem 0.75rem;
  border-radius: 9999px;
  font-size: 0.75rem;
  font-weight: 600;
}
.badge-good { background: rgba(74, 222, 128, 0.2); color: var(--covered); }
.badge-warn { background: rgba(251, 191, 36, 0.2); color: var(--partial); }
.badge-bad { background: rgba(248, 113, 113, 0.2); color: var(--uncovered); }
.file-lines {
  display: none;
  font-family: monospace;
  font-size: 0.875rem;
  max-height: 400px;
  overflow-y: auto;
}
.file.open .file-lines { display: block; }
.line {
  display: flex;
  padding: 0 1rem;
  border-left: 3px solid transparent;
}
.line-num {
  width: 50px;
  text-align: right;
  padding-right: 1rem;
  color: var(--text-muted);
  user-select: none;
}
.line-hits {
  width: 40px;
  text-align: right;
  padding-right: 1rem;
  color: var(--text-muted);
}
.line-covered { background: rgba(74, 222, 128, 0.1); border-left-color: var(--covered); }
.line-uncovered { background: rgba(248, 113, 113, 0.1); border-left-color: var(--uncovered); }
.timestamp { color: var(--text-muted); font-size: 0.75rem; margin-top: 2rem; }
</style>
</head>
<body>
<div class="container">
<h1>{{.Title}}</h1>
<div class="summary">
  <div class="stat">
    <div class="stat-value">{{printf "%.1f" .Percentage}}%</div>
    <div class="stat-label">Line Coverage</div>
    <div class="progress-bar"><div class="progress-fill" style="width: {{printf "%.1f" .Percentage}}%"></div></div>
  </div>
  <div class="stat">
    <div class="stat-value">{{.CoveredLines}}</div>
    <div class="stat-label">Lines Covered</div>
  </div>
  <div class="stat">
    <div class="stat-value">{{.TotalLines}}</div>
    <div class="stat-label">Total Lines</div>
  </div>
  <div class="stat">
    <div class="stat-value">{{.FileCount}}</div>
    <div class="stat-label">Files</div>
  </div>
</div>
<div class="files">
{{range .Files}}
  <div class="file">
    <div class="file-header" onclick="this.parentElement.classList.toggle('open')">
      <span class="file-name">{{.Path}}</span>
      <div class="file-stats">
        <span>{{.CoveredLines}}/{{.TotalLines}} lines</span>
        <span class="badge {{.BadgeClass}}">{{printf "%.1f" .Percentage}}%</span>
      </div>
    </div>
    <div class="file-lines">
{{range .Lines}}
      <div class="line {{.Class}}"><span class="line-num">{{.Number}}</span><span class="line-hits">{{.Hits}}x</span></div>
{{end}}
    </div>
  </div>
{{end}}
</div>
<div class="timestamp">Generated: {{.Timestamp}}</div>
</div>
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
