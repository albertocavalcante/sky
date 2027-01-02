package index

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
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

// Index holds parsed Starlark files for querying.
type Index struct {
	root       string
	files      map[string]*File
	classifier classifier.Classifier
	mu         sync.RWMutex
}

// New creates a new index rooted at the given directory.
//
// A relative root is made absolute: discovery returns root-prefixed paths,
// and a relative one would be mistaken for an already root-relative path and
// joined with the root a second time.
func New(root string) *Index {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	return &Index{
		root:       root,
		files:      make(map[string]*File),
		classifier: classifier.NewDefaultClassifier(),
	}
}

// Source pairs a syntax tree with the bytes used to parse it. Consumers
// can extract positions without retaining either in the query index.
type Source struct {
	Path    string // slash-separated, relative to the root
	Kind    filekind.Kind
	Content []byte
	Tree    *build.File
}

// Read parses a file without adding it to the index.
func (idx *Index) Read(path string) (*Source, error) {
	// Make path relative to root if it's absolute
	relPath, err := idx.relativePath(path)
	if err != nil {
		return nil, err
	}

	// Read file content
	absPath := idx.absolutePath(relPath)
	content, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("reading file: %w", err)
	}
	// Store the same normalized bytes that the parser sees, so AST offsets
	// remain aligned with Source.Content.
	content = source.WithoutBOM(content)

	// Classify the file
	classification, err := idx.classifier.Classify(relPath)
	if err != nil {
		// Default to generic Starlark if classification fails
		classification = classifier.Classification{
			FileKind: filekind.KindStarlark,
		}
	}

	// Parse the file
	file, err := parseFile(content, relPath, classification.FileKind)
	if err != nil {
		return nil, fmt.Errorf("parsing file: %w", err)
	}

	return &Source{
		Path:    relPath,
		Kind:    classification.FileKind,
		Content: content,
		Tree:    file,
	}, nil
}

// Add parses and adds a file to the index.
// Returns an error if the file cannot be read or parsed.
func (idx *Index) Add(path string) error {
	file, err := idx.extract(path)
	if err != nil {
		return err
	}
	idx.put(file)
	return nil
}

// extract parses a file and returns what the index holds of it.
func (idx *Index) extract(path string) (*File, error) {
	src, err := idx.Read(path)
	if err != nil {
		return nil, err
	}
	return ExtractFile(src.Tree, src.Path, src.Kind), nil
}

func (idx *Index) put(file *File) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.files[file.Path] = file
}

// AddPattern adds all files matching a pattern to the index.
// Returns the number of files added and any errors encountered.
// Non-fatal errors (e.g., parse errors or an unreadable directory) are collected
// but don't stop processing.
func (idx *Index) AddPattern(pattern string) (int, []error) {
	return idx.AddPatternContext(context.Background(), pattern)
}

// AddPatternContext is AddPattern with cancellation during discovery and
// between files. An in-progress file read or parse cannot be interrupted.
// It reads and parses files concurrently, and adds them in order.
func (idx *Index) AddPatternContext(ctx context.Context, pattern string) (int, []error) {
	paths, err := DiscoverContext(ctx, pattern, idx.root)
	var errors []error
	if skipped, ok := err.(interface{ Unwrap() []error }); ok {
		errors = skipped.Unwrap() // one for each unreadable directory
	} else if err != nil {
		return 0, []error{err}
	}
	count := 0

	type result struct {
		path string
		file *File
		err  error
	}
	extract := func(path string) result {
		file, err := idx.extract(path)
		return result{path, file, err}
	}
	for r, err := range ordered.Map(ctx, paths, extract) {
		if err != nil {
			return count, append(errors, err)
		}
		if r.err != nil {
			errors = append(errors, fmt.Errorf("%s: %w", r.path, r.err))
		} else {
			idx.put(r.file)
			count++
		}
		if err := ctx.Err(); err != nil {
			return count, append(errors, err)
		}
	}

	return count, errors
}

// Files returns all indexed files, sorted by path so every caller sees the
// same order regardless of map iteration.
func (idx *Index) Files() []*File {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return idx.sortedFiles(nil)
}

// sortedFiles returns the indexed files for which keep reports true (all
// files when keep is nil), sorted by path. The caller must hold idx.mu.
func (idx *Index) sortedFiles(keep func(*File) bool) []*File {
	files := make([]*File, 0, len(idx.files))
	for _, f := range idx.files {
		if keep == nil || keep(f) {
			files = append(files, f)
		}
	}
	slices.SortFunc(files, func(a, b *File) int { return cmp.Compare(a.Path, b.Path) })
	return files
}

// Get returns a specific file by path.
// Returns nil if the file is not in the index.
func (idx *Index) Get(path string) *File {
	relPath, err := idx.relativePath(path)
	if err != nil {
		return nil
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return idx.files[relPath]
}

// Root returns the root directory of the index.
func (idx *Index) Root() string {
	return idx.root
}

// Count returns the number of indexed files.
func (idx *Index) Count() int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	return len(idx.files)
}

// Clear removes all files from the index.
func (idx *Index) Clear() {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	idx.files = make(map[string]*File)
}

// MatchFiles returns files matching a pattern, sorted by path.
// Patterns are matched against the indexed file paths.
// Supported patterns:
//   - "//..."          - all files
//   - "//pkg/..."      - all files under pkg/
//   - "//pkg:file.bzl" - specific file (label style)
//   - "*.star"         - glob in current directory
//   - "**/*.bzl"       - recursive glob
func (idx *Index) MatchFiles(pattern string) []*File {
	pattern = strings.TrimPrefix(normalizeLookup(pattern), "./")
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var result []*File

	// Handle //... pattern (all files)
	if pattern == "//..." {
		return idx.sortedFiles(nil)
	}

	// Handle //path/... pattern (files under path)
	if strings.HasPrefix(pattern, "//") && strings.HasSuffix(pattern, "/...") {
		prefix := strings.TrimPrefix(pattern, "//")
		prefix = strings.TrimSuffix(prefix, "/...")
		if prefix == "" {
			// //... case already handled above
			return idx.sortedFiles(nil)
		}
		return idx.sortedFiles(func(f *File) bool {
			return strings.HasPrefix(f.Path, prefix+"/") || f.Path == prefix
		})
	}

	// Handle //path:file pattern (label-style specific file)
	if strings.HasPrefix(pattern, "//") && strings.Contains(pattern, ":") {
		path := strings.TrimPrefix(pattern, "//")
		path = strings.TrimPrefix(strings.Replace(path, ":", "/", 1), "/")
		if f, ok := idx.files[path]; ok {
			result = append(result, f)
		}
		return result
	}

	// Handle //path/file pattern (specific file without colon)
	if strings.HasPrefix(pattern, "//") {
		path := strings.TrimPrefix(pattern, "//")
		if f, ok := idx.files[path]; ok {
			result = append(result, f)
		}
		return result
	}

	// Handle glob patterns
	if hasGlobMeta(pattern) {
		return idx.sortedFiles(func(f *File) bool { return matchGlob(pattern, f.Path) })
	}

	// Direct path match
	if f, ok := idx.files[pattern]; ok {
		result = append(result, f)
	}

	return result
}

// relativePath converts an absolute path to a path relative to the index root.
func (idx *Index) relativePath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(path), nil
	}

	rel, err := filepath.Rel(idx.root, path)
	if err != nil {
		return "", fmt.Errorf("making path relative: %w", err)
	}

	// Indexed paths are always slash-separated so matching is OS-independent.
	return filepath.ToSlash(rel), nil
}

// absolutePath converts a relative path to an absolute path based on the index root.
func (idx *Index) absolutePath(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(idx.root, path)
}

// parseFile parses a Starlark file based on its kind.
func parseFile(content []byte, path string, kind filekind.Kind) (*build.File, error) {
	switch kind {
	case filekind.KindBUILD, filekind.KindBUCK:
		return parsecompat.Parse(build.TypeBuild, path, content)
	case filekind.KindWORKSPACE:
		return parsecompat.Parse(build.TypeWorkspace, path, content)
	case filekind.KindMODULE:
		return parsecompat.Parse(build.TypeModule, path, content)
	case filekind.KindBzl, filekind.KindBzlmod, filekind.KindBzlBuck:
		return parsecompat.Parse(build.TypeBzl, path, content)
	default:
		// KindStarlark, KindSkyI, KindUnknown, or any other
		file, err := parsecompat.Parse(build.TypeDefault, path, content)
		return file, parsecompat.Diagnose(path, content, err)
	}
}

// normalizeLookup converts a caller-supplied path to the slash-separated form
// used for stored keys.
func normalizeLookup(p string) string {
	return toSlashSep(p, filepath.Separator)
}

// toSlashSep replaces sep with '/'.
func toSlashSep(p string, sep rune) string {
	if sep == '/' {
		return p
	}
	return strings.ReplaceAll(p, string(sep), "/")
}
