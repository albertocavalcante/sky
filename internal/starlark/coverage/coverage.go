// Package coverage provides code coverage tracking for Starlark execution.
//
// The tester records compiler-emitted statement entries through the
// starlark-go-x instrumentation API. Reports aggregate hits by source line.
package coverage

import (
	"maps"
	"sort"
	"sync"
	"unicode/utf8"
)

// LineCoverage tracks execution counts for lines in a file.
type LineCoverage struct {
	// Hits maps line numbers (1-based) to execution counts.
	Hits map[int]int

	// TotalLines is the total number of executable lines.
	TotalLines int

	// CoveredLines is the number of lines executed at least once.
	CoveredLines int
}

// NewLineCoverage creates a new LineCoverage instance.
func NewLineCoverage() *LineCoverage {
	return &LineCoverage{
		Hits: make(map[int]int),
	}
}

// RecordHit records an execution of the given line.
func (lc *LineCoverage) RecordHit(line int) {
	lc.Hits[line]++
}

// Register marks a line as executable without recording an execution, so
// that never-executed lines count towards TotalLines.
func (lc *LineCoverage) Register(line int) {
	if _, ok := lc.Hits[line]; !ok {
		lc.Hits[line] = 0
	}
}

// Compute calculates TotalLines and CoveredLines from Hits.
func (lc *LineCoverage) Compute() {
	lc.TotalLines = len(lc.Hits)
	lc.CoveredLines = 0
	for _, count := range lc.Hits {
		if count > 0 {
			lc.CoveredLines++
		}
	}
}

// Percentage returns the coverage percentage (0-100).
func (lc *LineCoverage) Percentage() float64 {
	if lc.TotalLines == 0 {
		return 100.0 // No lines = 100% covered
	}
	return float64(lc.CoveredLines) / float64(lc.TotalLines) * 100.0
}

// Lines returns sorted list of all line numbers.
func (lc *LineCoverage) Lines() []int {
	lines := make([]int, 0, len(lc.Hits))
	for line := range lc.Hits {
		lines = append(lines, line)
	}
	sort.Ints(lines)
	return lines
}

// FileCoverage contains coverage data for a single file.
type FileCoverage struct {
	// Path is the file path (absolute or relative).
	Path string

	// Source is the captured source text, if explicitly requested and unambiguous.
	Source         string
	sourceRecorded bool
	sourceConflict bool

	// Lines contains line-level coverage data.
	Lines *LineCoverage

	// Functions contains function-level coverage (optional).
	Functions map[string]*FunctionCoverage
}

// NewFileCoverage creates a new FileCoverage for the given path.
func NewFileCoverage(path string) *FileCoverage {
	return &FileCoverage{
		Path:      path,
		Lines:     NewLineCoverage(),
		Functions: make(map[string]*FunctionCoverage),
	}
}

// FunctionCoverage contains coverage data for a single function.
type FunctionCoverage struct {
	// Name is the function name.
	Name string

	// StartLine is the first line of the function.
	StartLine int

	// EndLine is the last line of the function.
	EndLine int

	// Hits is the number of times the function was called.
	Hits int
}

// Report contains aggregated coverage data for multiple files.
type Report struct {
	mu sync.RWMutex

	// Files maps file paths to their coverage data.
	Files map[string]*FileCoverage

	// TotalLines is the sum of all executable lines.
	TotalLines int

	// CoveredLines is the sum of all covered lines.
	CoveredLines int
}

// NewReport creates a new empty coverage report.
func NewReport() *Report {
	return &Report{
		Files: make(map[string]*FileCoverage),
	}
}

// AddFile adds or returns existing file coverage.
func (r *Report) AddFile(path string) *FileCoverage {
	r.mu.Lock()
	defer r.mu.Unlock()

	if fc, ok := r.Files[path]; ok {
		return fc
	}

	fc := NewFileCoverage(path)
	r.Files[path] = fc
	return fc
}

// GetFile returns file coverage or nil if not found.
func (r *Report) GetFile(path string) *FileCoverage {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.Files[path]
}

// Compute calculates aggregate statistics.
func (r *Report) Compute() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.computeLocked()
}

func (r *Report) computeLocked() {
	r.TotalLines = 0
	r.CoveredLines = 0

	for _, fc := range r.Files {
		fc.Lines.Compute()
		r.TotalLines += fc.Lines.TotalLines
		r.CoveredLines += fc.Lines.CoveredLines
	}
}

// Percentage returns the overall coverage percentage.
func (r *Report) Percentage() float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.TotalLines == 0 {
		return 100.0
	}
	return float64(r.CoveredLines) / float64(r.TotalLines) * 100.0
}

// FilePaths returns sorted list of all file paths.
func (r *Report) FilePaths() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	paths := make([]string, 0, len(r.Files))
	for path := range r.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// snapshot returns an independent copy with computed totals.
func (r *Report) snapshot() *Report {
	r.mu.RLock()
	defer r.mu.RUnlock()
	copyReport := NewReport()
	for path, source := range r.Files {
		copyFC := NewFileCoverage(path)
		copyFC.Source = source.Source
		copyFC.sourceRecorded = source.sourceRecorded || source.Source != ""
		copyFC.sourceConflict = source.sourceConflict
		for line, hits := range source.Lines.Hits {
			copyFC.Lines.Hits[line] = hits
		}
		for name, fn := range source.Functions {
			copyFn := *fn
			copyFC.Functions[name] = &copyFn
		}
		copyReport.Files[path] = copyFC
	}
	copyReport.computeLocked()
	return copyReport
}

// Merge combines another report into this one.
func (r *Report) Merge(other *Report) {
	if other == nil || other == r {
		return
	}
	files := other.snapshot().Files

	r.mu.Lock()
	defer r.mu.Unlock()
	r.mergeFilesLocked(files)
	r.computeLocked()
}

// mergeFilesLocked adds files. It does not update the totals.
func (r *Report) mergeFilesLocked(files map[string]*FileCoverage) {
	for path, otherFC := range files {
		fc, ok := r.Files[path]
		otherHas := otherFC.sourceRecorded || otherFC.Source != ""
		if !ok {
			fc = NewFileCoverage(path)
			r.Files[path] = fc
			fc.Source = otherFC.Source
			fc.sourceRecorded = otherHas
			fc.sourceConflict = otherFC.sourceConflict
		} else {
			fcHas := fc.sourceRecorded || fc.Source != ""
			switch {
			case fc.sourceConflict || otherFC.sourceConflict:
				fc.Source = ""
				fc.sourceRecorded = true
				fc.sourceConflict = true
			case fcHas && otherHas:
				if fc.Source != otherFC.Source {
					fc.Source = ""
					fc.sourceConflict = true
				}
				fc.sourceRecorded = true
			case otherHas:
				fc.Source = otherFC.Source
				fc.sourceRecorded = true
			}
		}

		// Merge line hits
		for line, count := range otherFC.Lines.Hits {
			fc.Lines.Hits[line] += count
		}

		// Merge function hits
		for name, otherFn := range otherFC.Functions {
			if fn, ok := fc.Functions[name]; ok {
				fn.Hits += otherFn.Hits
			} else {
				fc.Functions[name] = &FunctionCoverage{
					Name:      otherFn.Name,
					StartLine: otherFn.StartLine,
					EndLine:   otherFn.EndLine,
					Hits:      otherFn.Hits,
				}
			}
		}
	}
}

// -----------------------------------------------------------------------------
// Starlark-go-x API Specification
// -----------------------------------------------------------------------------
// DefaultCollector records the hits of one test run.
type DefaultCollector struct {
	mu      sync.Mutex
	report  *Report
	sources map[string]bool
}

// NewCollector creates a new coverage collector.
func NewCollector() *DefaultCollector {
	return &DefaultCollector{
		report:  NewReport(),
		sources: make(map[string]bool),
	}
}

// BeforeExec records that the statement at line is about to run.
func (c *DefaultCollector) BeforeExec(filename string, line int) {
	if line <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	fc := c.report.AddFile(filename)
	fc.Lines.RecordHit(line)
}

// AddHits adds counts[line] runs of each line, for a caller that counts by itself.
func (c *DefaultCollector) AddHits(filename string, counts []int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := c.report.AddFile(filename).Lines
	for line, n := range counts {
		if line > 0 && n > 0 {
			lines.Hits[line] += n
		}
	}
}

// RegisterLine registers a line as executable with zero hits, so unexecuted
// lines are reported as missing.
func (c *DefaultCollector) RegisterLine(filename string, line int) {
	if line <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.report.AddFile(filename).Lines.Register(line)
}

// RecordSource records compiled source, omitting conflicting or non-UTF-8 content.
func (c *DefaultCollector) RecordSource(filename string, src []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fc := c.report.AddFile(filename)
	text := string(src)
	if !utf8.Valid(src) || ((c.sources[filename] || fc.sourceRecorded) && fc.Source != text) {
		fc.Source = ""
		fc.sourceConflict = true
	} else if !fc.sourceConflict {
		fc.Source = text
	}
	fc.sourceRecorded = true
	c.sources[filename] = true
}

// EnterFunction records one call of a function.
//
// Planned: function coverage, docs/website starlark-go-x/roadmap.mdx (#540).
func (c *DefaultCollector) EnterFunction(filename string, name string, line int) {
	c.mu.Lock()
	defer c.mu.Unlock()

	fc := c.report.AddFile(filename)
	if fn, ok := fc.Functions[name]; ok {
		fn.Hits++
	} else {
		fc.Functions[name] = &FunctionCoverage{
			Name:      name,
			StartLine: line,
			Hits:      1,
		}
	}
}

// Merge adds what other has collected. Give each worker a collector of its own and
// merge it at the end, so that workers do not wait for each other at every
// statement.
func (c *DefaultCollector) Merge(other *DefaultCollector) {
	if other == nil || other == c {
		return
	}
	other.mu.Lock()
	files, sources := other.report.snapshot().Files, maps.Clone(other.sources)
	other.mu.Unlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	maps.Copy(c.sources, sources)
	c.report.mu.Lock()
	defer c.report.mu.Unlock()
	c.report.mergeFilesLocked(files) // Report computes the totals
}

// Report returns a copy of the coverage collected so far.
func (c *DefaultCollector) Report() *Report {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.report.snapshot()
}
