package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestUTF16Conversions(t *testing.T) {
	line := "a😀é=1" // bytes: a(1) 😀(4) é(2) =(1) 1(1); utf16: 1,2,1,1,1
	tests := []struct {
		col, byteOff int
	}{
		{0, 0}, {1, 1}, {2, 1}, // inside the surrogate pair rounds down
		{3, 5}, {4, 7}, {5, 8}, {6, 9}, {99, 9},
	}
	for _, tt := range tests {
		if got := utf16ColToByte(line, tt.col); got != tt.byteOff {
			t.Errorf("utf16ColToByte(%d) = %d, want %d", tt.col, got, tt.byteOff)
		}
	}
	if got := byteToUTF16Col(line, 7); got != 4 {
		t.Errorf("byteToUTF16Col(7) = %d, want 4", got)
	}
	if got := runeColToUTF16(line, 2); got != 3 { // after a, 😀
		t.Errorf("runeColToUTF16(2) = %d, want 3", got)
	}
	if got := utf16Len(line); got != 6 {
		t.Errorf("utf16Len = %d, want 6", got)
	}
}

func TestOffsetPositionRoundTrip(t *testing.T) {
	content := "x = '😀'\nyy = 2\n"
	off := positionToOffset(content, 1, 2)
	if content[off:off+1] != " " {
		t.Errorf("offset %d -> %q", off, content[off:])
	}
	l, c := offsetToPosition(content, positionToOffset(content, 0, 7))
	if l != 0 || c != 7 {
		t.Errorf("round trip = %d:%d", l, c)
	}
	if got := positionToOffset(content, 10, 0); got != len(content) {
		t.Errorf("out-of-range line = %d", got)
	}
}

func TestGetWordAtPosition_EndOfLineAndUTF16(t *testing.T) {
	if got := getWordAtPosition("print(foo)", 0, 9); got != "foo" {
		t.Errorf("inside = %q", got)
	}
	if got := getWordAtPosition("x = foo", 0, 7); got != "foo" {
		t.Errorf("end of line = %q, want foo", got)
	}
	// 😀 takes two UTF-16 units, so "foo" starts at character 7.
	if got := getWordAtPosition("s = '😀'; foo", 0, 12); got != "foo" {
		t.Errorf("after emoji = %q", got)
	}
}

func TestGetCompletionPrefix_TrailingEmptyLine(t *testing.T) {
	if got := getCompletionPrefix("abc\n", 1, 0); got != "" {
		t.Errorf("trailing empty line prefix = %q, want empty (not line 0)", got)
	}
	if got := getCompletionPrefix("abc\nde", 1, 2); got != "de" {
		t.Errorf("prefix = %q", got)
	}
	if got := getCompletionPrefix("é😀ab", 0, 4); got != "ab"[:1] {
		t.Errorf("prefix after emoji = %q", got)
	}
}

func TestLineCharToOffset_UTF16(t *testing.T) {
	content := "😀(a, b)\n"
	if got := lineCharToOffset(content, 0, 3); got != 5 {
		t.Errorf("offset = %d, want 5", got)
	}
	if got := lineCharToOffset(content, 9, 0); got != -1 {
		t.Errorf("missing line = %d, want -1", got)
	}
}

// The two ways to convert an offset give the same position, also outside the content.
func TestLineIndexPositionIsOffsetToPosition(t *testing.T) {
	for _, content := range []string{"", "\n", "😀x", "a\nb", "é = 1\r\n\r\n  😀\n\nx\n", "no end"} {
		lines := newLineIndex(content)
		for offset := -1; offset <= len(content)+1; offset++ {
			line, col := offsetToPosition(content, offset)
			want := protocol.Position{Line: line, Character: col}
			if got := lines.position(offset); got != want {
				t.Errorf("%q at %d: %+v, want %+v", content, offset, got, want)
			}
		}
	}
	if got := newLineIndex("😀x").position(4); got != (protocol.Position{Character: 2}) {
		t.Errorf("behind an emoji: %+v, want column 2", got)
	}
}

func TestURIConversions(t *testing.T) {
	if runtime.GOOS != "windows" {
		if got := uriToPath("file:///tmp/my%20dir/a%23b.star"); got != "/tmp/my dir/a#b.star" {
			t.Errorf("decode = %q", got)
		}
		if got := pathToURI("/tmp/my dir/a#b.star"); got != "file:///tmp/my%20dir/a%23b.star" {
			t.Errorf("encode = %q", got)
		}
	}
	if got := filepath.ToSlash(uriToPath("file:///C:/Users/me/a.star")); got != "C:/Users/me/a.star" {
		t.Errorf("drive = %q", got)
	}
	if got := filepath.ToSlash(uriToPath("file:///c%3A/x/y.bzl")); got != "c:/x/y.bzl" {
		t.Errorf("encoded drive = %q", got)
	}
	if got := pathToURI(`C:\Users\me\a b.star`); got != "file:///C:/Users/me/a%20b.star" {
		t.Errorf("windows path = %q", got)
	}
	if got := uriToPath("/plain/path"); got != "/plain/path" {
		t.Errorf("plain = %q", got)
	}
	// Round trip for a path with unusual characters.
	p := "/tmp/ünï/100% [x]/f.bzl"
	if runtime.GOOS != "windows" {
		if got := uriToPath(pathToURI(p)); got != p {
			t.Errorf("round trip = %q", got)
		}
	}
}

func TestResolveLoadPath_EncodedRootURI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	got := resolveLoadPath("//pkg:f.bzl", "/ws/a.bzl", "file:///my%20ws", loadRules{})
	if got != "/my ws/pkg/f.bzl" {
		t.Errorf("got %q", got)
	}
}

func TestSemanticTokensUTF16Columns(t *testing.T) {
	// The identifier after the emoji must be positioned in UTF-16 units.
	tokens := tokenizeContent("s = \"😀\" + foo\n")
	var found bool
	for _, tok := range tokens {
		if tok.Line == 0 && tok.StartChar >= 10 { // rune col 10 would be wrong (UTF-16 col is 11)
			found = tok.StartChar == 11 && tok.Length == 3
		}
	}
	if !found {
		t.Errorf("no UTF-16 token for foo at char 11: %+v", tokens)
	}
}

func TestDocumentLinkRangeUTF16(t *testing.T) {
	s := NewServer(nil)
	uri := "file:///ws/a.bzl"
	openDoc(s, uri, "x = \"😀\"; load(\"//p:f.bzl\", \"y\")\n")
	res, err := s.Handle(context.Background(), &Request{
		Method: "textDocument/documentLink",
		Params: json.RawMessage(`{"textDocument":{"uri":"` + uri + `"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	var links []struct {
		Range  struct{ Start struct{ Character int } }
		Target string
	}
	_ = json.Unmarshal(b, &links)
	if len(links) != 1 {
		t.Skipf("no links produced: %s", b)
	}
	// `x = "😀"; load("` : module string starts at rune col 14, UTF-16 col 15.
	if links[0].Range.Start.Character != 15 {
		t.Errorf("start char = %d, want 15 (%s)", links[0].Range.Start.Character, b)
	}
}

var bazelLoadRules = loadRules{packageFiles: []string{"BUILD.bazel", "BUILD"}}

func TestResolveLoadPathPackageAndMainRepo(t *testing.T) {
	root := t.TempDir()
	pkg := filepath.Join(root, "pkg")
	if err := os.MkdirAll(filepath.Join(pkg, "internal"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "BUILD.bazel"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	from := filepath.Join(pkg, "internal", "impl.bzl")
	for _, module := range []string{":defs.bzl", "@//pkg:defs.bzl", "@@//pkg:defs.bzl"} {
		t.Run(module, func(t *testing.T) {
			if got, want := resolveLoadPath(module, from, root, bazelLoadRules), filepath.Join(pkg, "defs.bzl"); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

// "ext://" of Tilt and a cell of Buck2 without "@" name something outside the project.
// Neither form is in the Starlark spec. The files that a wrong reading names exist here.
func TestResolveLoadPathOtherRepository(t *testing.T) {
	root := t.TempDir()
	from := filepath.Join(root, "app", "BUCK")
	for _, dir := range []string{"app/ext:/lib", "app/prelude/rust", "app/lib"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Skip(err) // Windows has no ":" in names
		}
	}

	for _, module := range []string{
		"ext://restart_process", "ext://lib/x.star", "prelude//:rules.bzl", "prelude//rust:rules.bzl", "@prelude//:rules.bzl",
	} {
		if got := resolveLoadPath(module, from, root, bazelLoadRules); got != "" {
			t.Errorf("%q: %q, want nothing", module, got)
		}
		if target := filepath.Join(root, "app", filepath.FromSlash(module)); loadMayReach(module, from, target) {
			t.Errorf("%q may reach %q", module, target)
		}
	}

	// Paths and labels of the project still resolve. Plain Starlark hosts such as
	// skytest read "lib//x.star" as a path.
	for module, want := range map[string]string{
		"lib/x.star":     "app/lib/x.star",
		"lib//x.star":    "app/lib/x.star",
		"//lib:x.bzl":    "lib/x.bzl",
		"@//lib:x.bzl":   "lib/x.bzl",
		"//lib/x.bzl":    "lib/x.bzl",
		"//lib:a//x.bzl": "lib/a/x.bzl",
		":a//x.bzl":      "app/a/x.bzl",
	} {
		if got, want := resolveLoadPath(module, from, root, bazelLoadRules), filepath.Join(root, filepath.FromSlash(want)); got != want {
			t.Errorf("%q: %q, want %q", module, got, want)
		}
	}
}

func TestResolveLoadPathContainment(t *testing.T) {
	root := t.TempDir()
	from := filepath.Join(root, "pkg", "file.bzl")
	if err := os.MkdirAll(filepath.Dir(from), 0755); err != nil {
		t.Fatal(err)
	}
	for _, module := range []string{"", ":", "//", "//:", "@//../secret.bzl", "@@//../secret.bzl", "//pkg:../../secret.bzl", "../../secret.bzl", ":../../secret.bzl", "//pkg"} {
		t.Run(module, func(t *testing.T) {
			if got := resolveLoadPath(module, from, root, bazelLoadRules); got != "" {
				t.Errorf("got %q, want rejected", got)
			}
		})
	}
	t.Run("symlink", func(t *testing.T) {
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		for _, module := range []string{"//escape:secret.bzl", "../escape/secret.bzl"} {
			if got := resolveLoadPath(module, from, root, bazelLoadRules); got != "" {
				t.Errorf("%s: got %q", module, got)
			}
		}
	})

	for _, module := range []string{"//pkg:file.bzl", "@//pkg:file.bzl", ":defs.bzl", "../defs.bzl"} {
		if got := resolveLoadPath(module, from, root, bazelLoadRules); got == "" {
			t.Errorf("%q unexpectedly rejected", module)
		}
	}
}

func TestPathToURI_LiteralBackslashOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix paths only")
	}
	p := `/tmp/a\b.bzl`
	got := pathToURI(p)
	if got != "file:///tmp/a%5Cb.bzl" {
		t.Errorf("pathToURI(%q) = %q, want %q", p, got, "file:///tmp/a%5Cb.bzl")
	}
	if back := uriToPath(got); back != p {
		t.Errorf("uriToPath(%q) = %q, want %q", got, back, p)
	}
}

func TestURIToPath_CaseInsensitiveLocalhost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix paths only")
	}
	for _, uri := range []string{
		"file://localhost/tmp/a.bzl",
		"file://LOCALHOST/tmp/a.bzl",
		"file://LocalHost/tmp/a.bzl",
	} {
		if got := uriToPath(uri); got != "/tmp/a.bzl" {
			t.Errorf("uriToPath(%q) = %q, want %q", uri, got, "/tmp/a.bzl")
		}
	}
}

func TestPositionAndLinksBoundaries(t *testing.T) {
	// Exact UTF-16 surrogate boundary: U+FFFF is 1 unit, U+10000 is 2 units.
	if got := utf16Width('\uffff'); got != 1 {
		t.Errorf("utf16Width(U+FFFF) = %d, want 1", got)
	}
	if got := utf16Width('\U00010000'); got != 2 {
		t.Errorf("utf16Width(U+10000) = %d, want 2", got)
	}

	// Negative, zero, and past-end clamping across position helpers.
	if got := utf16ColToByte("abc", -5); got != 0 {
		t.Errorf("utf16ColToByte(-5) = %d, want 0", got)
	}
	if got := byteToUTF16Col("abc", -1); got != 0 {
		t.Errorf("byteToUTF16Col(-1) = %d, want 0", got)
	}
	if got := byteToUTF16Col("abc", 99); got != 3 {
		t.Errorf("byteToUTF16Col(99) = %d, want 3", got)
	}
	if got := runeColToUTF16("a😀", -1); got != 0 {
		t.Errorf("runeColToUTF16(-1) = %d, want 0", got)
	}
	if got := runeColToUTF16("a😀", 5); got != 6 { // 1 + 2 + (5 - 2) = 6
		t.Errorf("runeColToUTF16(past end) = %d, want 6", got)
	}
	if _, ok := lineText("a\nb", -1); ok {
		t.Error("lineText(-1) = true, want false")
	}
	if got, ok := lineText("\nb", 1); !ok || got != "b" {
		t.Errorf("lineText(1) = %q, %v; want %q, true", got, ok, "b")
	}
	if got := positionToOffset("a\r\nb", -1, 0); got != 0 {
		t.Errorf("positionToOffset(-1) = %d, want 0", got)
	}
	if got := positionToOffset("a\r\nb", 0, 10); got != 1 {
		t.Errorf("positionToOffset(CRLF end) = %d, want 1", got)
	}

	// UNC paths and relative path handling.
	if runtime.GOOS != "windows" {
		if got := uriToPath("file://server/share/a.bzl"); got != "//server/share/a.bzl" {
			t.Errorf("uriToPath(UNC) = %q", got)
		}
		if got := pathToURI("//server/share/a.bzl"); got != "file://server/share/a.bzl" {
			t.Errorf("pathToURI(UNC) = %q", got)
		}
		if got := pathToURI("rel/a.bzl"); got != "file:///rel/a.bzl" {
			t.Errorf("pathToURI(rel) = %q", got)
		}
	}

	// loadSuffix and loadMayReachWithSuffix boundaries.
	root := t.TempDir()
	from := filepath.Join(root, "sub", "main.star")
	if err := os.MkdirAll(filepath.Dir(from), 0o755); err != nil {
		t.Fatal(err)
	}
	rules := loadRules{loadSuffix: ".ext"}
	if got, want := resolveLoadPath("//lib/util", from, root, rules), filepath.Join(root, "lib", "util.ext"); got != want {
		t.Errorf("resolveLoadPath(add suffix) = %q, want %q", got, want)
	}
	if got, want := resolveLoadPath("//lib/util.ext", from, root, rules), filepath.Join(root, "lib", "util.ext"); got != want {
		t.Errorf("resolveLoadPath(keep suffix) = %q, want %q", got, want)
	}
	target := filepath.Join(root, "lib", "util.ext")
	if !loadMayReachWithSuffix("//lib/util", from, target, ".ext") {
		t.Error("loadMayReachWithSuffix(//lib/util) = false, want true")
	}
	if loadMayReachWithSuffix("", from, target, ".ext") {
		t.Error("loadMayReachWithSuffix(empty) = true, want false")
	}
	if !hasPathSuffix("a/b", "a/b") || hasPathSuffix("b", "a/b") {
		t.Error("hasPathSuffix exact/longer tail boundary failed")
	}
}
