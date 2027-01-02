package lsp

import (
	"slices"
	"strings"
	"sync"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/docgen"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/members"
	"github.com/albertocavalcante/sky/internal/starlark/typeinfo"
)

// Document is one version of a text document. Its text never changes: an edit
// makes a new Document. So the parts below are made once, when a request first
// needs them, and every later request for this version shares them.
//
// Nothing that a method returns may be changed. The methods are safe for
// concurrent use.
type Document struct {
	URI     string
	Version int32
	Content string
	// A missing or reused version cannot guard a workspace edit. Keep
	// serving diagnostics for such clients, but withhold versioned edits.
	unreliableVersion bool

	parsed memo[documentParseKey, *parsedFile]
	docs   memo[documentDocsKey, documentDocs]
	lines  lazy[*lineIndex]
	syntax lazy[documentSyntax]
	starts lazy[[]int]

	modelMu sync.Mutex
	model   *hir.Model
	host    hir.Host // of model

	typesMu sync.Mutex
	typed   *typeinfo.File
}

// documentCache keeps documents of files that open files load. Callers read the
// file for every request, and get the same Document while its text is the same.
type documentCache struct {
	mu   sync.Mutex
	docs []*Document // least recently used first
}

// The parts of a document take many times the size of its text.
const (
	maxCachedDocuments = 16
	maxCachedText      = 1 << 20
)

func (c *documentCache) document(uri, content string) *Document {
	c.mu.Lock()
	defer c.mu.Unlock()
	doc := &Document{URI: uri, Content: content}
	if i := slices.IndexFunc(c.docs, func(d *Document) bool { return d.URI == uri }); i >= 0 {
		if c.docs[i].Content == content {
			doc = c.docs[i]
		}
		c.docs = slices.Delete(c.docs, i, i+1)
	}
	if len(content) > maxCachedText {
		return doc
	}
	c.docs = append(c.docs, doc)
	size := 0
	for i, d := range slices.Backward(c.docs) {
		size += len(d.Content)
		if size > maxCachedText || len(c.docs)-i > maxCachedDocuments {
			c.docs = slices.Delete(c.docs, 0, i+1)
			break
		}
	}
	return doc
}

type documentParseKey struct {
	path string
	kind filekind.Kind
}

// parsedFile is the buildtools tree of a document and what its names refer to.
type parsedFile struct {
	file  *build.File
	err   error
	names lazy[*fileNames]
}

type documentDocsKey struct {
	path  string
	types builtins.TypeSyntax
}

type documentDocs struct {
	module *docgen.ModuleDoc
	err    error
}

// documentSyntax is the tree that also covers text with syntax errors. Its
// offsets do not count a byte order mark, whose size is bom.
type documentSyntax struct {
	text string
	tree parser.Tree
	file ast.File
	ok   bool // file is valid
	bom  int
}

// lazy holds a value that is made by the first caller. A build that panics
// leaves it empty, so the next caller tries again.
type lazy[T any] struct {
	mu    sync.Mutex
	done  bool
	value T
}

func (l *lazy[T]) get(build func() T) T {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.done {
		l.value = build()
		l.done = true
	}
	return l.value
}

// memo holds one value for each key, made by the first caller that asks for it.
type memo[K comparable, V any] struct {
	mu     sync.Mutex
	values map[K]V
}

func (m *memo[K, V]) get(key K, build func() V) V {
	m.mu.Lock()
	defer m.mu.Unlock()
	if value, ok := m.values[key]; ok {
		return value
	}
	value := build()
	if m.values == nil {
		m.values = map[K]V{}
	}
	m.values[key] = value
	return value
}

func (d *Document) parsedFile(path string, kind filekind.Kind) *parsedFile {
	return d.parsed.get(documentParseKey{path, kind}, func() *parsedFile {
		file, err := parseStarlarkFile([]byte(d.Content), path, kind)
		return &parsedFile{file: file, err: err}
	})
}

// parse returns the buildtools tree. Walk it with treewalk, because build.Walk
// writes to load statements. Path is part of the key because positions carry it.
func (d *Document) parse(path string, kind filekind.Kind) (*build.File, error) {
	p := d.parsedFile(path, kind)
	return p.file, p.err
}

// names returns what the names in the tree of parse refer to.
func (d *Document) names(path string, kind filekind.Kind) (*fileNames, error) {
	p := d.parsedFile(path, kind)
	if p.err != nil {
		return nil, p.err
	}
	return p.names.get(func() *fileNames { return indexNames(p.file) }), nil
}

func (d *Document) lineIndex() *lineIndex {
	return d.lines.get(func() *lineIndex { return newLineIndex(d.Content) })
}

// moduleDocs returns the documentation of every function and global.
func (d *Document) moduleDocs(path string, types builtins.TypeSyntax) (*docgen.ModuleDoc, error) {
	docs := d.docs.get(documentDocsKey{path, types}, func() documentDocs {
		module, err := docgen.ExtractFile(path, []byte(d.Content), docgen.Options{IncludePrivate: true, Types: types})
		return documentDocs{module, err}
	})
	return docs.module, docs.err
}

// scanStart returns the last place before offset from which the text can be read
// as if it began there: a line start outside of any bracket, string and
// continued line.
func (d *Document) scanStart(offset int) int {
	starts := d.starts.get(func() []int { return scanStarts(d.Content) })
	i, found := slices.BinarySearch(starts, offset)
	if !found {
		i--
	}
	return starts[max(i, 0)]
}

func scanStarts(content string) []int {
	starts := []int{0}
	var open []byte // closing brackets, as callContextAt matches them
	for i := 0; i < len(content); {
		if next, _, trivia := skipCompletionTrivia(content, i, len(content)); trivia {
			i = next
			continue
		}
		switch ch := content[i]; ch {
		case '(', '[', '{':
			open = append(open, closingBracket(ch))
		case ')', ']', '}':
			if len(open) > 0 && open[len(open)-1] == ch {
				open = open[:len(open)-1]
			}
		case '\n':
			if len(open) == 0 && !strings.HasSuffix(strings.TrimSuffix(content[:i], "\r"), "\\") {
				starts = append(starts, i+1)
			}
		}
		i++
	}
	return starts
}

// callContextAt describes the call around offset.
func (d *Document) callContextAt(offset int) *callContext {
	if offset < 0 || offset > len(d.Content) {
		return nil
	}
	start := d.scanStart(offset)
	call := callContextAt(d.Content[start:], offset-start)
	if call != nil {
		call.NameOffset += start
		if call.Receiver != "" {
			call.ReceiverOffset += start
		}
		call.ArgumentStart += start
		call.Offset += start
	}
	return call
}

// triviaAt returns the start of the string or comment that offset is in.
func (d *Document) triviaAt(offset int) (int, bool) {
	start := d.scanStart(offset)
	at, inside := completionTriviaAt(d.Content[start:], offset-start)
	if !inside {
		return 0, false
	}
	return at + start, true
}

func (d *Document) syntaxTree() documentSyntax {
	return d.syntax.get(func() documentSyntax {
		text := withoutBOM(d.Content)
		tree := parser.ParseFile([]byte(text))
		file, ok := ast.AsFile(tree.Root())
		return documentSyntax{text: text, tree: tree, file: file, ok: ok, bom: len(d.Content) - len(text)}
	})
}

// semanticModel returns what each name means in host. A document has one host,
// except after a change of the project's settings, so only the last is kept.
// Offsets are those of syntaxTree.
func (d *Document) semanticModel(host hir.Host) *hir.Model {
	parsed := d.syntaxTree()
	d.modelMu.Lock()
	defer d.modelMu.Unlock()
	if d.model == nil || !sameHost(d.host, host) {
		model := hir.New(parsed.file, "", host)
		// Names are resolved on first use. Do it here, so that a panic does not
		// leave a model that knows no names.
		model.SymbolAt(syntax.Span{})
		d.model, d.host = model, host
	}
	return d.model
}

// memberSource returns the tree and model of the text for package members.
func (d *Document) memberSource(host hir.Host) members.Source {
	parsed := d.syntaxTree()
	return members.Source{
		Text: parsed.text, File: parsed.file, Diagnostics: parsed.tree.Diagnostics(),
		Model: func() *hir.Model { return d.semanticModel(host) },
	}
}

func sameHost(a, b hir.Host) bool {
	return a.Openness == b.Openness && a.GlobalReassign == b.GlobalReassign &&
		a.RebindGlobals == b.RebindGlobals && a.LoadBindsGlobally == b.LoadBindsGlobally &&
		slices.Equal(a.Names, b.Names)
}
