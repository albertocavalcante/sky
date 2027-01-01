package linter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/ordered"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// Driver executes lint rules on files.
type Driver struct {
	// CaptureSources retains source snapshots for findings that need rich export.
	CaptureSources bool
	// ExcludeDirectories names additional directories skipped during recursive discovery.
	ExcludeDirectories []string
	// LoadCacheBytes is about how much memory the driver may use to keep parsed
	// loaded files, so that the next file or call that loads them does not parse
	// them again.
	// 0 turns this off. The findings are the same.
	LoadCacheBytes int64
	registry       *Registry
	classifier     classifier.Classifier
	kept           keptValues // see Kept
}

// DefaultLoadCacheBytes is the LoadCacheBytes of a new driver. On four large
// repositories, more memory made almost no difference (#671).
const DefaultLoadCacheBytes = 16 << 20

// NewDriver creates a new driver with the given registry.
func NewDriver(registry *Registry) *Driver {
	return NewDriverWithClassifier(registry, nil)
}

// NewDriverWithClassifier uses the same dialect classification as the host.
// A nil classifier retains the standard filename-based classification.
func NewDriverWithClassifier(registry *Registry, cls classifier.Classifier) *Driver {
	if cls == nil {
		cls = classifier.NewDefaultClassifier()
	}
	return &Driver{registry: registry, classifier: cls, LoadCacheBytes: DefaultLoadCacheBytes}
}

// Run executes all enabled rules on the specified files and returns the results.
// The files parameter can include individual files or directories (which will be walked).
func (d *Driver) Run(ctx context.Context, paths []string) (*Result, error) {
	// Expand paths to individual files
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	files, discoveryErr := d.expandPaths(ctx, paths)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	result := &Result{
		Sources:  make(map[string][]byte),
		Dialects: make(map[string]classifier.Classification, len(files)),
		Files:    len(files),
		Findings: []Finding{},
		Errors:   []FileError{},
	}

	type item struct {
		index int
		path  string
		class classifier.Classification
	}
	items := make([]item, len(files))
	for i, path := range files {
		items[i] = item{i, path, d.classify(path)}
	}
	type linted struct {
		item
		content  []byte
		findings []Finding
		err      error
	}
	// What the files of an operation share has no lock, so files that are linted at
	// the same time have different operations.
	idle := d.newOperations(ordered.Workers(len(items)))
	turns := &turns{waiting: make(map[int][]func())}
	lint := func(it item) linted {
		op := <-idle
		defer func() { idle <- op }()
		file := linted{item: it}
		op.inOrder = func(f func()) { turns.do(it.index, f) }
		file.content, file.err = filekind.ReadRegularFile(it.path)
		if file.err != nil {
			file.err = fmt.Errorf("reading file: %w", file.err)
			return file
		}
		file.findings, file.err = op.runContent(ctx, it.path, file.content, it.class, "", false)
		return file
	}
	for file, err := range ordered.Map(ctx, items, lint) {
		if err != nil {
			return result, err
		}
		turns.next()
		result.Dialects[file.path] = file.class
		if file.err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			checks, ok := file.err.(*checkFailures)
			if !ok {
				result.Errors = append(result.Errors, FileError{Path: file.path, Err: file.err})
				continue
			}
			result.Errors = append(result.Errors, checks.forFile(file.path)...)
		}
		if d.CaptureSources && len(file.findings) > 0 {
			result.Sources[file.path] = file.content
		}
		result.Findings = append(result.Findings, file.findings...)
	}

	return result, discoveryErr
}

// RunContent executes all enabled rules on content as if it were the file at
// path. The primary source is taken from content and never re-read from disk,
// so findings and replacement offsets describe exactly the given bytes (used
// by editors linting unsaved buffers). Rules that depend on other files
// (multifile rules, e.g. checks on loaded modules) may still read those
// dependencies from disk.
func (d *Driver) RunContent(path string, content []byte) ([]Finding, error) {
	return d.RunContentContext(context.Background(), path, content)
}

// RunContentContext stops before parsing and between rules when canceled. A
// project-check failure can accompany findings from independent successful rules.
func (d *Driver) RunContentContext(ctx context.Context, path string, content []byte) ([]Finding, error) {
	return d.newOperation().runContent(ctx, path, content, d.classify(path), "", false)
}

// RunContentInWorkspace confines dependency reads to the supplied workspace.
// An empty root disables dependency reads and ancestor discovery.
func (d *Driver) RunContentInWorkspace(path string, content []byte, root string) ([]Finding, error) {
	return d.RunContentInWorkspaceContext(context.Background(), path, content, root)
}

// RunContentInWorkspaceContext also stops between rules when canceled.
func (d *Driver) RunContentInWorkspaceContext(ctx context.Context, path string, content []byte, root string) ([]Finding, error) {
	return d.newOperation().runContent(ctx, path, content, d.classify(path), root, true)
}

// classify takes a file that cannot be classified for generic Starlark.
func (d *Driver) classify(path string) classifier.Classification {
	class, err := d.classifier.Classify(path)
	if err != nil {
		return classifier.Classification{FileKind: filekind.KindStarlark, Dialect: "starlark", Unsure: true}
	}
	return class
}

// checkFailures identifies errors from project checks, whose completed peers'
// findings are still usable. Other rule errors remain fatal to the file.
type checkFailures struct{ rules []error }

func (e *checkFailures) Error() string   { return errors.Join(e.rules...).Error() }
func (e *checkFailures) Unwrap() []error { return e.rules }

// A fatal error invalidates the whole scan, including any proposed edits.
// Preserve earlier check diagnostics without classifying the result as usable.
func fatalWithChecks(fatal error, checks []error) error {
	if len(checks) == 0 {
		return fatal
	}
	return errors.Join(append(checks, fatal)...)
}

// Keep each rule separate so a later pass can repeat a subset of the failures.
func (e *checkFailures) forFile(path string) []FileError {
	failures := make([]FileError, 0, len(e.rules))
	for _, rule := range e.rules {
		failures = append(failures, FileError{Path: path, Err: &checkFailures{rules: []error{rule}}})
	}
	return failures
}

// IsCheckFailure reports an incomplete file scan caused only by project checks.
func IsCheckFailure(err error) bool {
	_, ok := err.(*checkFailures)
	return ok
}

// operation is what files that are linted one after another share: all files of one
// call of the driver, or those of one of its workers.
type operation struct {
	registry *Registry
	// The enabled rules in dependency order.
	rules    []*Rule
	rulesErr error
	// Workspace discovery is cached only here, so later editor changes to
	// workspace markers are observed by the next operation.
	locator *workspaceLocator

	loadCacheBytes int64
	inOrder        func(func())         // see Pass.InOrder
	shared         map[reflect.Type]any // see RunShared
}

func (d *Driver) newOperation() *operation {
	rules, err := d.registry.EnabledRules()
	return &operation{
		registry:       d.registry,
		rules:          rules,
		rulesErr:       err,
		locator:        newWorkspaceLocator(),
		loadCacheBytes: d.LoadCacheBytes,
		shared:         map[reflect.Type]any{reflect.TypeFor[*keptValues](): &d.kept},
	}
}

// turns calls functions one at a time, in the order of the files that they are for.
type turns struct {
	mu      sync.Mutex // held while a function runs
	now     int        // the first file that is not done
	waiting map[int][]func()
}

// do calls f if it is the turn of the file, or else keeps it.
func (t *turns) do(file int, f func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if file != t.now {
		t.waiting[file] = append(t.waiting[file], f)
		return
	}
	f()
}

// next ends the turn of a file, and calls what waits for that of the next one.
func (t *turns) next() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.now++
	for _, f := range t.waiting[t.now] {
		f()
	}
	delete(t.waiting, t.now)
}

// newOperations returns n operations that can run at the same time. Each keeps loaded
// files of its own, because a check that finds the kept files in use parses the files
// again. LoadCacheBytes is for all of them together.
func (d *Driver) newOperations(n int) chan *operation {
	ops := make(chan *operation, n)
	for i := range n {
		op := d.newOperation()
		// Rounded up, because 0 would turn the cache off.
		op.loadCacheBytes = (op.loadCacheBytes + int64(n) - 1) / int64(n)
		if i > 0 {
			op.shared[reflect.TypeFor[*keptValues]()] = new(keptValues)
		}
		ops <- op
	}
	return ops
}

func (op *operation) runContent(ctx context.Context, path string, content []byte, classification classifier.Classification, limit string, bounded bool) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Rules see the source without a byte order mark. Findings are moved back
	// to positions in the original below.
	original := content
	content = source.WithoutBOM(content)
	bomLen := len(original) - len(content)

	// Parse the file
	file, err := parseFile(content, path, classification.FileKind)
	if err != nil {
		if bomLen > 0 {
			err = shiftParseError(err)
		}
		return nil, fmt.Errorf("parsing file: %w", err)
	}

	// Populate buildtools' workspace and package context without reading the
	// primary file again: content remains authoritative for editor buffers.
	readRoot := ""
	if !bounded || limit != "" {
		file.WorkspaceRoot, file.Pkg, file.Label = op.locator.locate(path, limit)
		readRoot = file.WorkspaceRoot
		if readRoot == "" {
			if bounded {
				readRoot = limit
			} else {
				readRoot, _ = os.Getwd()
			}
			abs, err := filepath.Abs(path)
			rootAbs, rootErr := filepath.Abs(readRoot)
			if err != nil || rootErr != nil || !withinRoot(rootAbs, abs) {
				readRoot = ""
			}
		}
	}
	var rootHandle *os.Root
	openRoot := sync.OnceValue(func() *os.Root {
		switch {
		case readRoot == "":
		case bounded:
			boundary, err := os.OpenRoot(limit)
			if err == nil {
				rel, relErr := filepath.Rel(limit, readRoot)
				if relErr == nil && (rel == "." || filepath.IsLocal(rel)) {
					rootHandle, _ = boundary.OpenRoot(rel)
				}
				_ = boundary.Close()
			}
		default:
			rootHandle, _ = os.OpenRoot(readRoot)
		}
		return rootHandle
	})
	files := &workspaceFiles{open: openRoot}
	var fileState func(string) FileState
	if hasChangeTime {
		fileState = files.state
	}
	defer func() {
		files.close()
		if rootHandle != nil {
			_ = rootHandle.Close()
		}
	}()
	readFile := func(name string) ([]byte, error) {
		data, _, err := files.read(name)
		return data, err
	}

	// Parse suppression comments
	suppressionParser := NewSuppressionParserForFile(content, file)

	if op.rulesErr != nil {
		return nil, fmt.Errorf("getting enabled rules: %w", op.rulesErr)
	}

	// Filter rules by dialect, file kind and path
	var applicableRules []*Rule
	for _, rule := range op.rules {
		if Applies(rule, classification, path) {
			applicableRules = append(applicableRules, rule)
		}
	}

	// Execute rules and collect findings
	var findings []Finding
	results := make(map[*Rule]any) // Store results for dependent rules
	failed := make(map[*Rule]bool)
	var checkErrors []error
	shared := make(map[reflect.Type]any)

	for _, rule := range applicableRules {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		blocked := false
		for _, required := range rule.Requires {
			if failed[required] {
				blocked = true
				break
			}
		}
		if blocked {
			failed[rule] = true
			continue
		}
		// Get config for this rule
		config := op.registry.GetConfig(rule.Name)

		// Create pass context
		pass := &Pass{
			Context:  ctx,
			File:     file,
			FilePath: path,
			FileKind: classification.FileKind,
			Dialect:  classification.Dialect,

			DialectUnsure: classification.Unsure,

			Content:   content,
			ReadFile:  readFile,
			ReadState: files.read,
			FileState: fileState,
			ReadRoot:  readRoot,
			Config:    config,

			LoadCacheBytes: op.loadCacheBytes,
			Report: func(f Finding) {
				// Set the file path
				f.FilePath = path
				// Apply config severity override if set
				if config.SeverityOverride {
					f.Severity = config.Severity
				}
				findings = append(findings, f)
			},
			ResultOf: func(r *Rule) any {
				return results[r]
			},
			inOrder:   op.inOrder,
			shared:    shared,
			runShared: op.shared,
		}

		// A failed check may have reported findings before failing. None of its
		// partial results or edits can be trusted.
		before := len(findings)
		result, err := rule.Run(pass)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if rule.Category != CheckCategory {
				return nil, fatalWithChecks(fmt.Errorf("rule %s: %w", rule.Name, err), checkErrors)
			}
			clear(findings[before:])
			findings = findings[:before]
			failed[rule] = true
			checkErrors = append(checkErrors, fmt.Errorf("rule %s: %w", rule.Name, err))
			continue
		}

		// Store result for dependent rules
		if result != nil {
			results[rule] = result
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Filter out suppressed findings
	findings = FilterSuppressed(findings, suppressionParser)
	if bomLen > 0 {
		for i := range findings {
			shiftFinding(&findings[i], bomLen)
		}
	}
	var snapshot *fixSource
	for i := range findings {
		if findings[i].Replacement != nil {
			if snapshot == nil {
				snapshot = &fixSource{content: bytes.Clone(original)}
			}
			findings[i].source = snapshot
		}
	}
	if len(checkErrors) > 0 {
		return findings, &checkFailures{rules: checkErrors}
	}
	return findings, nil
}

// shiftFinding moves a finding to its position after a byte order mark of
// bomLen bytes. The mark is one character of the first line, as in skycheck.
func shiftFinding(f *Finding, bomLen int) {
	if f.Line == 1 && f.Column > 0 {
		f.Column++
	}
	if f.EndLine == 1 && f.EndColumn > 0 {
		f.EndColumn++
	}
	if f.Replacement != nil {
		// Findings can share a replacement, so shift a copy.
		r := *f.Replacement
		r.Start += bomLen
		r.End += bomLen
		if r.ScopeEnd > 0 {
			r.ScopeStart += bomLen
			r.ScopeEnd += bomLen
		}
		f.Replacement = &r
	}
}

// shiftParseError is shiftFinding for the errors of parseFile.
func shiftParseError(err error) error {
	switch e := err.(type) {
	case build.ParseError:
		if e.Pos.Line == 1 {
			e.Pos.LineRune++
		}
		return e
	case *parsecompat.UnsupportedError:
		shifted := *e
		shifted.Cause = shiftParseError(e.Cause)
		if e.Line == 1 {
			shifted.Column++
			shifted.EndColumn++
		}
		return &shifted
	}
	return err
}

// Applies reports whether the driver runs rule on this file.
func Applies(rule *Rule, class classifier.Classification, path string) bool {
	if len(rule.Dialects) > 0 && !slices.Contains(rule.Dialects, class.Dialect) ||
		slices.Contains(rule.ExceptDialects, class.Dialect) {
		return false
	}
	return (len(rule.FileKinds) == 0 || slices.Contains(rule.FileKinds, class.FileKind)) &&
		(rule.MatchesPath == nil || rule.MatchesPath(path))
}

// expandPaths expands a list of paths into individual files.
// Directories are walked recursively to find Starlark files.
func (d *Driver) expandPaths(ctx context.Context, paths []string) ([]string, error) {
	var files []string
	seen := make(map[string]bool) // Deduplicate files
	var failures []error

	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return files, err
		}
		expanded, err := d.expandPath(ctx, path)
		if err != nil {
			failures = append(failures, fmt.Errorf("expanding %s: %w", path, err))
		}

		for _, f := range expanded {
			// Normalize path and deduplicate
			absPath, err := filepath.Abs(f)
			if err != nil {
				absPath = f
			}
			if !seen[absPath] {
				seen[absPath] = true
				files = append(files, f)
			}
		}
	}

	return files, errors.Join(failures...)
}

// expandPath expands a single path into files.
func (d *Driver) expandPath(ctx context.Context, path string) ([]string, error) {
	path, recursive := trimEllipsis(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if recursive && !info.IsDir() {
		return nil, fmt.Errorf("%s/...: %s is not a directory", path, path)
	}

	if !info.IsDir() {
		// Single file
		return []string{path}, nil
	}

	// Follow a symlink only when it was explicitly named as the root.
	root := path
	if li, err := os.Lstat(path); err == nil && li.Mode()&os.ModeSymlink != 0 {
		root = path + string(os.PathSeparator)
	}
	var files []string
	var failures []error
	err = filepath.WalkDir(root, func(p string, entry os.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			failures = append(failures, err)
			return nil
		}

		// Explicit roots are always searched.
		if entry.IsDir() && p != root && filekind.SkipDirectory(entry.Name(), d.ExcludeDirectories...) {
			return filepath.SkipDir
		}

		// Skip non-files
		if entry.IsDir() {
			return nil
		}

		// A symlink to a directory is not a source file, even when its name
		// has a source suffix. Keep other entries so read failures are reported.
		if entry.Type()&os.ModeSymlink != 0 {
			if target, statErr := os.Stat(p); statErr == nil && target.IsDir() {
				return nil
			}
		}

		// Check if it's a Starlark file
		if classifier.IsSource(d.classifier, p) {
			files = append(files, p)
		}

		return nil
	})

	return files, errors.Join(append(failures, err)...)
}

// trimEllipsis resolves the recursive "..." pattern: "...", "./..." and
// "dir/..." name the directory itself, which expandPath already walks
// recursively. It reports whether the pattern was used; other paths are
// returned unchanged.
func trimEllipsis(path string) (string, bool) {
	if path == "..." {
		return ".", true
	}
	for _, sep := range []string{string(filepath.Separator), "/"} {
		if dir, ok := strings.CutSuffix(path, sep+"..."); ok {
			if dir == "" {
				dir = sep
			}
			return dir, true
		}
	}
	return path, false
}

// parseFile parses a Starlark file based on its kind.
func parseFile(content []byte, path string, kind filekind.Kind) (*build.File, error) {
	parse := buildtoolsParser(kind)
	file, err := parse(path, content)
	return file, parsecompat.DiagnoseFStrings(path, content, err, parse)
}

func buildtoolsParser(kind filekind.Kind) func(string, []byte) (*build.File, error) {
	switch kind {
	case filekind.KindBUILD, filekind.KindBUCK:
		return parsecompat.Parser(build.TypeBuild)
	case filekind.KindWORKSPACE:
		return parsecompat.Parser(build.TypeWorkspace)
	case filekind.KindMODULE:
		return parsecompat.Parser(build.TypeModule)
	case filekind.KindBzl, filekind.KindBzlmod, filekind.KindBzlBuck:
		return parsecompat.Parser(build.TypeBzl)
	default:
		// KindStarlark, KindSkyI, KindUnknown, or any other
		return func(path string, src []byte) (*build.File, error) {
			file, err := parsecompat.Parse(build.TypeDefault, path, src)
			return file, parsecompat.Diagnose(path, src, err)
		}
	}
}
