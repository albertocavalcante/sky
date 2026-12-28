package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/members"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

const snapshotSource = `load(":m.star", "foo", bar = "baz")

PREFIX = "a"
other = PREFIX

def outer(x, y = [foo(z) for z in [1]], *args, **kwargs):
    """Adds.

    Args:
      x: a number
    """
    s = struct(name = x)
    inner = lambda x, k = x: x + k
    def nested(x):
        return outer(x, y = 1)
    return nested(x = s.name) + inner(1, k = 2)

outer(1, y = [bar])
len("é😀"); outer(x = 3)
`

func TestDocumentBuildsEachPartOnce(t *testing.T) {
	doc := &Document{URI: "file:///x.star", Content: snapshotSource}
	const path = "/x.star"
	names, err := doc.names(path, filekind.KindStarlark)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := doc.names(path, filekind.KindStarlark); again != names {
		t.Error("names were indexed twice")
	}
	if tree, _ := doc.parse(path, filekind.KindStarlark); tree != names.file {
		t.Error("names are of another tree")
	}
	docs, err := doc.moduleDocs(path, builtins.NoTypes)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := doc.moduleDocs(path, builtins.NoTypes); again != docs {
		t.Error("docs were extracted twice")
	}
	host := hir.Host{Names: []string{"len"}}
	model := doc.semanticModel(host)
	if doc.semanticModel(hir.Host{Names: []string{"len"}}) != model {
		t.Error("an equal host made another model")
	}
	for _, other := range []hir.Host{{}, {Names: host.Names, Openness: hir.Open}, {Names: host.Names, GlobalReassign: true}, {Names: host.Names, RebindGlobals: true}, {Names: host.Names, LoadBindsGlobally: true}} {
		doc.semanticModel(host)
		if doc.semanticModel(other) == doc.semanticModel(host) {
			t.Errorf("host %+v shares a model with %+v", other, host)
		}
	}
}

// An editor sends all of these after each edit.
func TestRequestsShareOneTree(t *testing.T) {
	s := benchServer(t, snapshotSource)
	for _, uri := range []string{"file:///x.star", "file:///x.bzl", "file:///BUILD.bazel"} {
		doc := &Document{URI: uri, Content: snapshotSource}
		s.documents[uri] = doc
		for _, method := range []string{
			"semanticTokens/full", "documentSymbol", "foldingRange", "documentLink", "inlayHint",
			"hover", "definition", "references", "signatureHelp", "completion", "prepareRename",
		} {
			req := &Request{Method: "textDocument/" + method, ID: rawID(1), Params: json.RawMessage(fmt.Sprintf(
				`{"textDocument":{"uri":%q},"position":{"line":17,"character":2},"range":{"end":{"line":20}}}`, uri))}
			s.PrepareRequest(req)
			if _, err := s.Handle(t.Context(), req); err != nil {
				t.Errorf("%s: %v", method, err)
			}
		}
		if n := len(doc.parsed.values); n != 1 {
			t.Errorf("%s: %d trees, want 1", uri, n)
		}
	}
}

func TestDocumentKeepsErrors(t *testing.T) {
	doc := &Document{URI: "file:///x.star", Content: "def broken(\n"}
	if names, err := doc.names("/x.star", filekind.KindStarlark); names != nil || err == nil {
		t.Errorf("names = %v, %v", names, err)
	}
	for range 2 {
		if docs, err := doc.moduleDocs("/x.star", builtins.NoTypes); docs != nil || err == nil {
			t.Errorf("docs = %v, %v", docs, err)
		}
	}
}

func TestLazyRetriesAfterPanic(t *testing.T) {
	var l lazy[int]
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no panic")
			}
		}()
		l.get(func() int { panic("broken") })
	}()
	if got := l.get(func() int { return 3 }); got != 3 {
		t.Errorf("got %d", got)
	}
}

// requestsAt returns requests of every kind for each position of source.
func requestsAt(source string) [][2]string {
	requests := [][2]string{{"textDocument/semanticTokens/full", fmt.Sprintf(`{"textDocument":{"uri":%q}}`, benchURI)}}
	for line, text := range strings.Split(source, "\n") {
		for character := range utf16Len(text) + 1 {
			params := fmt.Sprintf(`{"textDocument":{"uri":%q},"position":{"line":%d,"character":%d},"context":{"includeDeclaration":true},"newName":"fresh"}`, benchURI, line, character)
			for _, method := range []string{"hover", "definition", "references", "signatureHelp", "completion", "prepareRename", "rename"} {
				requests = append(requests, [2]string{"textDocument/" + method, params})
			}
		}
	}
	return requests
}

func answer(t *testing.T, s *Server, request [2]string) string {
	t.Helper()
	req := &Request{Method: request[0], ID: rawID(1), Params: []byte(request[1])}
	s.PrepareRequest(req)
	result, err := s.Handle(t.Context(), req)
	if err != nil {
		return "error: " + err.Error()
	}
	return asJSON(t, result)
}

// A request must not leave anything behind that changes a later answer.
func TestSharedDocumentAnswersLikeAFreshOne(t *testing.T) {
	for name, source := range map[string]string{
		"complete":        snapshotSource,
		"byte order mark": "\ufeff" + snapshotSource,
		"incomplete":      snapshotSource + "outer(\n",
	} {
		t.Run(name, func(t *testing.T) {
			shared := benchServer(t, source)
			for _, request := range requestsAt(source) {
				if got, want := answer(t, shared, request), answer(t, benchServer(t, source), request); got != want {
					t.Fatalf("%v\n got %s\nwant %s", request, got, want)
				}
			}
		})
	}
}

// Requests race with edits. Each answer is that of one version, or says that
// the document changed. Meaningful under -race.
func TestConcurrentRequestsDuringEdits(t *testing.T) {
	first, second := snapshotSource, "# moved\n"+snapshotSource
	position := fmt.Sprintf(`{"textDocument":{"uri":%q},"position":{"line":17,"character":1},"context":{"includeDeclaration":true}}`, benchURI)
	var requests [][2]string
	valid := map[string]map[string]bool{}
	for _, method := range []string{"hover", "definition", "references", "signatureHelp", "semanticTokens/full"} {
		request := [2]string{"textDocument/" + method, position}
		requests = append(requests, request)
		valid[request[0]] = map[string]bool{
			answer(t, benchServer(t, first), request):  true,
			answer(t, benchServer(t, second), request): true,
		}
	}
	s := benchServer(t, first)
	var wg sync.WaitGroup
	for _, request := range requests {
		for range 4 {
			wg.Go(func() {
				for range 20 {
					req := &Request{Method: request[0], ID: rawID(1), Params: []byte(request[1])}
					s.PrepareRequest(req)
					result, err := s.Handle(t.Context(), req)
					var response *ResponseError
					if errors.As(err, &response) && response.Code == CodeContentModified {
						continue
					}
					if err != nil {
						t.Errorf("%s: %v", request[0], err)
					} else if got := asJSON(t, result); !valid[request[0]][got] {
						t.Errorf("%s: answer of no version: %s", request[0], got)
					}
				}
			})
		}
	}
	for version := range 20 {
		text := first
		if version%2 == 0 {
			text = second
		}
		sendDidChange(t, s, benchURI, version+2, `[{"text":`+asJSON(t, text)+`}]`)
	}
	wg.Wait()
}

// Statements after a semicolon start on the line where the one before ends.
const joinedSource = `x = [
    "a",
    "//b",
]; y = "c"; z = f(
    "//d",
    [i for i in "e"]); w = """
f"""; "g"
if x:
    y = "h"
elif y: z = ["i",
    "j"]
else:
    pass; "k"
def f(a = "l",
    b = "m"): return ["n",
    "o"]
`

func TestStatementsAtKeepsEveryLiteral(t *testing.T) {
	for _, source := range []string{snapshotSource, joinedSource, "", "# only a comment\n"} {
		file, err := parseStarlarkFile([]byte(source), "x.star", filekind.KindStarlark)
		if err != nil {
			t.Fatal(err)
		}
		lines := newLineIndex(source)
		for offset := range len(source) + 1 {
			pos := lines.position(offset)
			if got, want := literalAt(statementsAt(file, pos), lines, pos), literalAt(file, lines, pos); got != want {
				t.Fatalf("at %d of %q: %v, want %v", offset, source, got, want)
			}
		}
	}
}

func TestIndexNamesLikeAScanOfOneName(t *testing.T) {
	const more = `
def g(a: int, b = lambda a: a, *c):
    d = [a for a in a if a for b in a]
    d += {a: b for a, b in d}
    return lambda a = a, b = [a for a in a]: (a, b, f(a = a))
`
	for _, source := range []string{snapshotSource, joinedSource, more} {
		file, err := parseStarlarkFile([]byte(source), "x.star", filekind.KindStarlark)
		if err != nil {
			t.Fatal(err)
		}
		index := indexNames(file)
		for name := range index.at {
			got, want := index.scan(name), scanLexical(file, func(n string) bool { return n == name })
			if !reflect.DeepEqual(got.occs, want.occs) || !reflect.DeepEqual(got.binds, want.binds) || !reflect.DeepEqual(got.counts, want.counts) {
				t.Errorf("%s in %q: %v, want %v", name, source, got, want)
			}
		}

		// Uses in one scope share a chain. Work out each one apart.
		chains := map[build.Expr][]any{}
		defaults := parameterDefaults(file)
		treewalk.Walk(file, func(node build.Expr, stack []build.Expr) {
			path := append(slices.Clone(stack), node)
			if typed, ok := node.(*build.TypedIdent); ok {
				node = typed.Ident
				path = append(path, node)
			}
			var chain []any
			for i, scope := range slices.Backward(path[:len(path)-1]) {
				switch scope.(type) {
				case *build.DefStmt, *build.LambdaExpr, *build.Comprehension:
					if !evaluatedOutside(path, i, defaults) {
						chain = append(chain, scope)
					}
				}
			}
			chains[node] = append(chain, file)
		})
		for _, use := range index.all.occs {
			if !slices.Equal(use.scope, chains[use.node]) {
				t.Errorf("%s in %q: scopes %v, want %v", use.name, source, use.scope, chains[use.node])
			}
		}
	}
}

func TestDocumentCache(t *testing.T) {
	var cache documentCache
	first := cache.document("file:///a", "x = 1")
	if cache.document("file:///a", "x = 1") != first {
		t.Error("the same text made another document")
	}
	if changed := cache.document("file:///a", "x = 2"); changed == first || changed.Content != "x = 2" {
		t.Errorf("a new text gave %q", changed.Content)
	}
	if len(cache.docs) != 1 {
		t.Errorf("%d documents of one file", len(cache.docs))
	}

	kept := cache.document("file:///kept", "")
	for i := range 3 * maxCachedDocuments {
		cache.document(fmt.Sprint("file:///", i), "")
		if cache.document("file:///kept", "") != kept {
			t.Fatal("a document in use was dropped")
		}
	}
	if len(cache.docs) != maxCachedDocuments {
		t.Errorf("%d documents, want %d", len(cache.docs), maxCachedDocuments)
	}
	half := strings.Repeat("#", maxCachedText/2)
	cache.document("file:///b", half)
	cache.document("file:///c", half)
	cache.document("file:///e", "#")
	if len(cache.docs) != 2 {
		t.Errorf("%d documents, want the two that fit", len(cache.docs))
	}
	if doc := cache.document("file:///d", half+half+"#"); doc.Content == "" || len(cache.docs) != 2 {
		t.Errorf("%d documents after one that does not fit, want the other two", len(cache.docs))
	}
}

func TestLoadedFileIsParsedOnce(t *testing.T) {
	s, root := diskWorkspace(t, "def foo(value): pass\n")
	path := filepath.Join(root, "main.bzl")
	const call = "load(\":lib.bzl\", \"foo\")\nfoo(|)"
	checkLoadedCall(t, s, path, call, "foo(value)", 0)
	if len(s.loaded.docs) != 1 {
		t.Fatalf("%d cached documents, want 1", len(s.loaded.docs))
	}
	doc := s.loaded.docs[0]
	checkLoadedCall(t, s, path, call+"\n", "foo(value)", 0)
	if len(s.loaded.docs) != 1 || s.loaded.docs[0] != doc || len(doc.parsed.values) != 1 {
		t.Error("a second request parsed the file again")
	}
	// No event tells the server about this change.
	createTestFile(t, root, "lib.bzl", "def foo(other): pass\n")
	checkLoadedCall(t, s, path, call, "foo(other)", 0)
}

func TestCallLookupLikeAScanOfTheWholeText(t *testing.T) {
	for name, source := range map[string]string{
		"complete":   snapshotSource,
		"joined":     joinedSource,
		"incomplete": "f(1)\ng(a, [\nh(b, c = 1)\n)\nk(2)\n",
		"unmatched":  "f(1))\n]\ng(a, b)\n",
		"continued":  "f \\\n  (a, 1)\nx = a. \\\r\n  g(1)\r\n",
		"strings":    "x = \"\"\"f(\n\"\"\"\ny = 'open(\ng('a', \"(\")\n# f( \\\nh(1)\nz = '\\\n('\nk(1)",
		"receivers":  "a.b(1)\n.c(2)\n(d)(3)\nx[0].e(4)\n",
	} {
		doc := &Document{Content: source}
		for offset := -1; offset <= len(source)+1; offset++ {
			if got, want := doc.callContextAt(offset), callContextAt(source, offset); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: call at %d = %+v, want %+v", name, offset, got, want)
			}
			if offset < 0 || offset > len(source) {
				continue
			}
			at, inside := doc.triviaAt(offset)
			if wantAt, want := completionTriviaAt(source, offset); at != wantAt || inside != want {
				t.Errorf("%s: trivia at %d = %d, %v, want %d, %v", name, offset, at, inside, wantAt, want)
			}
		}
	}
	doc := &Document{Content: benchSource(2)}
	if start := doc.scanStart(len(doc.Content)); start < len(doc.Content)-100 {
		t.Errorf("a scan starts %d bytes before the end", len(doc.Content)-start)
	}
}

// Completion uses the tree of a document that parses. A placeholder in the place
// of the word at the cursor has to give the same names.
func TestCompletionScopeLikeAPlaceholder(t *testing.T) {
	const more = `
def g(a, b = lambda a: a, *c):
    d = [a for a in a if a for b in a.x.y]
    d += {a: b for a, b in d}
    e: int = a.b(c = a)
    return lambda a = a, b = [a for a in a]: (a, b, g(a = a))
`
	const values = `
cups = [struct(size = 1, tea = "x")]
size = cups[0].size
text = "a"
other = text.upper()
cup = struct(tea = 2)
tea = cup.tea
`
	names := func(scope *completionScope) (levels [][]string) {
		for _, at := range scope.chain {
			levels = append(levels, slices.DeleteFunc(slices.Sorted(maps.Keys(scope.binds[at])), func(name string) bool { return name == "_" }))
		}
		return levels
	}
	s := newBundledServer()
	env, ok := s.memberEnvironment("file:///x.bzl")
	if !ok {
		t.Fatal("no member environment")
	}
	direct, fields, indexed := 0, 0, 0
	for _, source := range []string{snapshotSource, joinedSource, more, values} {
		doc := &Document{URI: "file:///x.bzl", Content: source}
		index, err := doc.names("/x.bzl", filekind.KindBzl)
		if err != nil {
			t.Fatal(err)
		}
		for start := range source {
			rest := strings.TrimLeftFunc(source[start:], isIdentRune)
			if scope := scopeOfUse(index, source[start:], start); scope != nil {
				direct++
				want := s.placeholderScope("/x.bzl", source[:start], rest)
				if want == nil || !reflect.DeepEqual(names(scope), names(want)) {
					t.Errorf("at %d of %q: %v, want %v", start, source, names(scope), want)
				}
			}
			if start == 0 || source[start-1] != '.' || !isValidIdentifier(source[start:len(source)-len(rest)]) {
				continue
			}
			host, dot := s.hostFor(doc.URI), start-1
			head := strings.TrimRightFunc(source[:dot], isIdentRune)
			receiver := syntax.Span{Start: len(head), End: dot}
			read := members.Read(source[:start]+"_"+rest, host)
			if got, want := members.At(doc.memberSource(host), receiver, env), members.At(read, receiver, env); fieldNames(got) != fieldNames(want) {
				t.Errorf("members at %d of %q: %+v, want %+v", start, source, got, want)
			} else if fieldNames(got) != "" {
				fields++
			}
			got := fieldNames(members.Set{Fields: members.IndexedFields(doc.memberSource(host), dot, env)})
			want := fieldNames(members.Set{Fields: members.IndexedFields(read, dot, env)})
			if got != want {
				t.Errorf("indexed fields at %d of %q: %s, want %s", start, source, got, want)
			} else if got != "" {
				indexed++
			}
		}
	}
	if direct == 0 || fields < 2 || indexed == 0 {
		t.Errorf("compared %d names, %d members and %d indexed fields", direct, fields, indexed)
	}
}

// fieldNames leaves out positions, which a placeholder moves.
func fieldNames(set members.Set) string {
	var names []string
	for _, f := range set.Fields {
		names = append(names, "field "+f.Name)
	}
	for _, f := range set.ProviderFields {
		names = append(names, "provider "+f.Name)
	}
	for _, f := range set.SharedFields {
		names = append(names, "shared "+f.Name)
	}
	return strings.Join(append(names, set.Methods...), ", ")
}

// A later request must not read the whole file again. The number of allocations
// shows that without a clock.
func TestWarmRequestsDoNotDependOnFileSize(t *testing.T) {
	small, large := benchSource(2), benchSource(400)
	for name := range benchRequests(small) {
		if name == "tokens" {
			continue // the answer itself grows
		}
		count := func(source string) float64 {
			s, request := benchServer(t, source), benchRequests(source)[name]
			benchCall(t, s, request)
			return testing.AllocsPerRun(5, func() { benchCall(t, s, request) })
		}
		if few, many := count(small), count(large); many > 2*few+50 {
			t.Errorf("%s: %.0f allocations for 400 functions, %.0f for 2", name, many, few)
		}
	}
}
