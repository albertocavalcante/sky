package tester

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.starlark.net/starlark"

	"github.com/albertocavalcante/sky/internal/starlark/coverage"
)

func compiled(p *Programs) int {
	n := 0
	for _, variants := range p.files {
		n += len(variants)
	}
	return n
}

// Test files that run at the same time share a library's code, but not its values.
func TestSharedProgramsKeepValuesApart(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("lib.star", "id = unique()\ndef get():\n    return id\n")
	const files = 8
	for _, cover := range []bool{false, true} {
		var mu sync.Mutex
		next, seen := 0, make(map[string]bool)
		opts := DefaultOptions()
		opts.Coverage, opts.CoverageCollector = cover, coverage.NewCollector()
		opts.Programs = NewPrograms()
		opts.Predeclared["unique"] = starlark.NewBuiltin("unique", func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
			mu.Lock()
			defer mu.Unlock()
			next++
			return starlark.MakeInt(next), nil
		})
		opts.Predeclared["see"] = starlark.NewBuiltin("see", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
			mu.Lock()
			defer mu.Unlock()
			seen[args[0].String()] = true
			return starlark.None, nil
		})
		var wg sync.WaitGroup
		for i := range files {
			src := "load('lib.star', 'get')\ndef test_a():\n    see(get())\n"
			file := write(fmt.Sprintf("t%d_test.star", i), src)
			wg.Go(func() {
				result, err := New(opts).RunFile(file, []byte(src))
				if err != nil {
					t.Error(err)
				} else if result.HasFailures() {
					t.Errorf("%s failed", file)
				}
			})
		}
		wg.Wait()
		if len(seen) != files {
			t.Errorf("coverage %t: %d test files saw %d values of the library, want one each", cover, files, len(seen))
		}
		if got := compiled(opts.Programs); got != 1 {
			t.Errorf("coverage %t: compiled %d files for sharing, want only the library", cover, got)
		}
	}
}

// Code is shared only if it would compile to the same.
func TestProgramsCompileWhatDiffers(t *testing.T) {
	names := func(names ...string) starlark.StringDict {
		dict := starlark.StringDict{}
		for _, name := range names {
			dict[name] = starlark.None
		}
		return dict
	}
	p := NewPrograms()
	base := p.compile("a.star", []byte("x = host\n"), false, names("host"))
	if base.err != nil {
		t.Fatal(base.err)
	}
	if again := p.compile("a.star", []byte("x = host\n"), false, names("host")); again != base {
		t.Error("the same file was compiled twice")
	}
	for name, other := range map[string]*program{
		"name":    p.compile("b.star", []byte("x = host\n"), false, names("host")),
		"content": p.compile("a.star", []byte("y = host\n"), false, names("host")),
		"markers": p.compile("a.star", []byte("x = host\n"), true, names("host")),
		"more":    p.compile("a.star", []byte("x = host\n"), false, names("host", "x")),
		"others":  p.compile("a.star", []byte("x = host\n"), false, names("guest")),
	} {
		if other == base {
			t.Errorf("shared although it has a different %s", name)
		}
		if wantErr := name == "others"; (other.err != nil) != wantErr {
			t.Errorf("%s: error = %v", name, other.err)
		}
	}
	broken := p.compile("bad.star", []byte("x = \n"), false, names())
	if broken.err == nil || !strings.Contains(broken.err.Error(), "bad.star") {
		t.Errorf("error = %v, want it to name bad.star", broken.err)
	}
}

// BenchmarkSharedLibrary runs 100 test files that load one library of 2,000 functions.
func BenchmarkSharedLibrary(b *testing.B) {
	dir := b.TempDir()
	var lib strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&lib, "def f%d(x):\n    if x:\n        return [x, %d]\n    return {\"k\": x}\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib.star"), []byte(lib.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	src := []byte("load('lib.star', 'f1')\ndef test_a():\n    f1(1)\n")
	for _, shared := range []bool{false, true} {
		b.Run(fmt.Sprintf("shared=%t", shared), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				opts := DefaultOptions()
				if shared {
					opts.Programs = NewPrograms()
				}
				for i := range 100 {
					if _, err := New(opts).RunFile(filepath.Join(dir, fmt.Sprintf("t%d_test.star", i)), src); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
