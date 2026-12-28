package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	hir "github.com/albertocavalcante/starlark-hir-go"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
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
