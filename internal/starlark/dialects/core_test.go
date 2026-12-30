package dialects

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func names(b builtins.Builtins) []string {
	var out []string
	for _, f := range b.Functions {
		out = append(out, f.Name)
	}
	for _, g := range b.Globals {
		out = append(out, g.Name)
	}
	for _, t := range b.Types {
		out = append(out, t.Name)
	}
	return out
}

var bazelKinds = []filekind.Kind{
	filekind.KindBUILD, filekind.KindBzl, filekind.KindMODULE, filekind.KindWORKSPACE,
	filekind.KindScl, filekind.KindREPO, filekind.KindVENDOR,
}

// Every function Bazel documents for all files is offered in each kind.
// https://bazel.build/rules/lib/globals/all
func TestBazelKindsOfferEveryDocumentedGlobal(t *testing.T) {
	want := strings.Fields(`abs all any bool dict dir enumerate fail float getattr hasattr hash int len
		list max min print range repr reversed set sorted str tuple type zip`)
	for _, kind := range bazelKinds {
		got, err := NewProvider().Builtins("bazel", kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range want {
			if !slices.Contains(names(got), name) {
				t.Errorf("%s lacks %s", kind, name)
			}
		}
	}
}

func TestBazelModulesAreNotAlsoGlobals(t *testing.T) {
	got, err := NewProvider().Builtins("bazel", filekind.KindBzl)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(names(got), "json") {
		t.Error("json is offered as a global and as a module")
	}
}

func TestBazelKindsIncludeCoreBuiltins(t *testing.T) {
	p := NewProvider()
	for _, kind := range bazelKinds {
		t.Run(string(kind), func(t *testing.T) {
			got, err := p.Builtins("bazel", kind)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"len", "sorted", "print", "True", "None"} {
				if !slices.Contains(names(got), want) {
					t.Errorf("missing core %s", want)
				}
			}
			seen := map[string]bool{}
			for _, name := range names(got) {
				// .scl keeps the core types, which repeat dict and list.
				if seen[name] && kind != filekind.KindScl {
					t.Errorf("%s listed twice", name)
				}
				seen[name] = true
			}
			// The core set carries its documentation and parameters.
			i := slices.IndexFunc(got.Functions, func(f builtins.Signature) bool { return f.Name == "len" })
			if i < 0 || got.Functions[i].Doc == "" || len(got.Functions[i].Params) == 0 {
				t.Error("len lacks documentation or parameters")
			}
		})
	}
}

func TestBzlPredeclaredNamesAreOffered(t *testing.T) {
	got, err := NewProvider().Builtins("bazel", filekind.KindBzl)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"rule", "depset", "select", "provider"} {
		if !slices.Contains(names(got), want) {
			t.Errorf("missing %s", want)
		}
	}
	// skycheck knows these, but completion must not suggest them.
	for _, internal := range []string{"proto_common_do_not_use", "py_internal"} {
		if slices.Contains(names(got), internal) {
			t.Errorf("%s is offered", internal)
		}
	}
}

func TestBazelAPIMetadata(t *testing.T) {
	p := NewProvider()
	module, err := p.Builtins("bazel", filekind.KindMODULE)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flag_alias", "use_extension", "bazel_dep"} {
		i := slices.IndexFunc(module.Functions, func(f builtins.Signature) bool { return f.Name == name })
		if i < 0 || module.Functions[i].Doc == "" || len(module.Functions[i].Params) == 0 {
			t.Errorf("missing module API for %s", name)
		} else if name == "bazel_dep" && !slices.ContainsFunc(module.Functions[i].Params, func(p builtins.Param) bool {
			return p.Name == "repo_name" && p.Type == "string | None" && !p.Required
		}) {
			t.Error("bazel_dep must accept None for repo_name")
		}
	}
	modules := p.(builtins.ModuleProvider)
	for _, kind := range bazelKinds {
		found := false
		for _, m := range modules.Modules("bazel", kind) {
			if m.Name == "attr" {
				found = true
				if !slices.ContainsFunc(m.Methods, func(f builtins.Signature) bool {
					return f.Name == "label_list_dict" && f.Doc != "" && len(f.Params) > 0
				}) {
					t.Error("missing attr.label_list_dict metadata")
				}
			}
		}
		if found != (kind == filekind.KindBzl) {
			t.Errorf("attr in %s = %v", kind, found)
		}
	}
}

func TestBazelHostDocumentationWinsOverCore(t *testing.T) {
	got, err := NewProvider().Builtins("bazel", filekind.KindBUILD)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(got.Functions, func(f builtins.Signature) bool { return f.Name == "cc_library" && len(f.Params) > 0 }) {
		t.Error("BUILD lost documented cc_library")
	}
}

func TestOtherDialectsKeepTheirBuiltins(t *testing.T) {
	p := NewProvider()
	plain, err := p.Builtins("starlark", filekind.KindStarlark)
	if err != nil || slices.Contains(names(plain), "select") || !slices.Contains(names(plain), "len") {
		t.Errorf("plain Starlark = %v, %v", names(plain), err)
	}
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
	}{{"buck2", filekind.KindBUCK}, {"buck2", filekind.KindBzlBuck}, {"starlark", filekind.KindBUILD}} {
		got, err := p.Builtins(tc.dialect, tc.kind)
		if err != nil || !slices.Contains(names(got), "len") || slices.Contains(names(got), "select") ||
			slices.Contains(names(got), "bytes") != (tc.dialect == "buck2") {
			t.Errorf("%s %s = %v, %v", tc.dialect, tc.kind, names(got), err)
		}
	}
}

// starlark-rust's fail takes only positional values, and the key and reverse
// arguments of its sorted are keyword-only.
func TestBuck2SignaturesMatchStarlarkRust(t *testing.T) {
	for _, kind := range []filekind.Kind{filekind.KindBUCK, filekind.KindBzlBuck} {
		got, err := NewProvider().Builtins("buck2", kind)
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, fn := range got.Functions {
			switch fn.Name {
			case "fail":
				found++
				if params := paramNames(fn); !slices.Equal(params, []string{"args"}) || !fn.Params[0].Variadic {
					t.Errorf("%s fail params = %+v", kind, fn.Params)
				}
			case "sorted":
				found++
				if !strings.Contains(fn.Doc, "keyword-only") {
					t.Errorf("%s sorted doc does not say reverse is keyword-only: %q", kind, fn.Doc)
				}
			}
		}
		if found != 2 {
			t.Errorf("%s: found %d of fail and sorted", kind, found)
		}
	}
}

// notInBazel are core Starlark functions that Bazel does not predeclare.
// https://bazel.build/rules/lib/globals/all
var notInBazel = []string{"bytes", "chr", "ord"}

func TestBazelKindsOmitGlobalsBazelLacks(t *testing.T) {
	p := NewProvider().(provider)
	for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBzl, filekind.KindMODULE, filekind.KindWORKSPACE, filekind.KindScl, filekind.KindREPO, filekind.KindVENDOR} {
		t.Run(string(kind), func(t *testing.T) {
			got, err := p.Builtins("bazel", kind)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range notInBazel {
				if slices.Contains(names(got), name) {
					t.Errorf("%s offers %s, which Bazel does not have", kind, name)
				}
			}
		})
	}
	for _, name := range notInBazel {
		if hover := p.HoverFallback("bazel", filekind.KindBzl, name); len(names(hover)) != 0 {
			t.Errorf("hover offers %s", name)
		}
	}
	plain, err := p.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range notInBazel {
		if !slices.Contains(names(plain), name) {
			t.Errorf("plain Starlark lost %s", name)
		}
	}
}

func bazelFunction(t *testing.T, kind filekind.Kind, name string) builtins.Signature {
	t.Helper()
	got, err := NewProvider().Builtins("bazel", kind)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range got.Functions {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("no function %s", name)
	return builtins.Signature{}
}

func paramNames(f builtins.Signature) []string {
	var out []string
	for _, p := range f.Params {
		out = append(out, p.Name)
	}
	return out
}

func TestBazelSignaturesMatchDocumentation(t *testing.T) {
	// https://bazel.build/rules/lib/globals/all
	for _, kind := range bazelKinds {
		t.Run(string(kind), func(t *testing.T) {
			fail := bazelFunction(t, kind, "fail")
			if got, want := paramNames(fail), []string{"args", "msg", "attr", "sep", "stack_trace"}; !slices.Equal(got, want) {
				t.Errorf("fail params = %v, want %v", got, want)
			} else if !fail.Params[0].Variadic {
				t.Error("fail args is not variadic")
			}
			hash := bazelFunction(t, kind, "hash")
			if len(hash.Params) != 1 || hash.Params[0].Type != "string" {
				t.Errorf("hash params = %+v, want one string", hash.Params)
			}
			if doc := bazelFunction(t, kind, "sorted").Doc; !strings.Contains(doc, "keyword-only") {
				t.Errorf("sorted doc does not say reverse is keyword-only: %q", doc)
			}
		})
	}
	// The cached core data keeps its own signatures.
	plain, _ := NewProvider().Builtins("starlark", filekind.KindStarlark)
	for _, f := range plain.Functions {
		if f.Name == "hash" && f.Params[0].Type != "string | bytes" {
			t.Error("hash adaptation leaked into plain Starlark")
		}
	}
}

func TestDialects_BazelPinLiveEditsAndIsolation(t *testing.T) {
	root := t.TempDir()
	pinFile := filepath.Join(root, ".bazelversion")
	if err := os.WriteFile(pinFile, []byte("8.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(pinFile, old, old); err != nil {
		t.Fatal(err)
	}

	base := NewProvider()
	pinned := base.(builtins.ProjectProvider).ForProject(root).(provider)

	// Steady-state file populates a safe stat-validated cache entry.
	if got := pinned.bazelPin(); got.version != "8.0.0" {
		t.Fatalf("steady pin = %q, want 8.0.0", got.version)
	}
	pinned.cache.pinMu.RLock()
	entry, ok := pinned.cache.pins[pinFile]
	pinned.cache.pinMu.RUnlock()
	if !ok || !entry.safe || entry.pin.version != "8.0.0" {
		t.Fatalf("expected safe cache entry for steady pin, got %+v, ok=%v", entry, ok)
	}

	// Pinned 8.0.0 rejects repo_name=None, but unpinned and 9.0.0 must stay isolated.
	mod80, err := pinned.Builtins("bazel", filekind.KindMODULE)
	if err != nil {
		t.Fatal(err)
	}
	modUnpinned, err := base.Builtins("bazel", filekind.KindMODULE)
	if err != nil {
		t.Fatal(err)
	}
	repoNameType := func(b builtins.Builtins) string {
		for _, fn := range b.Functions {
			if fn.Name == "bazel_dep" {
				for _, p := range fn.Params {
					if p.Name == "repo_name" {
						return p.Type
					}
				}
			}
		}
		return ""
	}
	if got := repoNameType(mod80); got != "string" {
		t.Errorf("8.0.0 bazel_dep.repo_name = %q, want string", got)
	}
	if got := repoNameType(modUnpinned); got != "string | None" {
		t.Errorf("unpinned bazel_dep.repo_name = %q, want string | None", got)
	}

	// Rapid same-size live edits must be observed immediately.
	for _, want := range []string{"8.2.0", "8.0.0", "9.0.0", "8.6.0"} {
		if err := os.WriteFile(pinFile, []byte(want+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := pinned.bazelPin().version; got != want {
			t.Fatalf("after live edit to %s, bazelPin() = %q", want, got)
		}
	}

	// Removing the file must immediately revert to unpinned.
	if err := os.Remove(pinFile); err != nil {
		t.Fatal(err)
	}
	if got := pinned.bazelPin().version; got != "" {
		t.Fatalf("after remove, bazelPin() = %q, want empty", got)
	}
}

func TestDialects_ConcurrentAccess(t *testing.T) {
	root := t.TempDir()
	pinFile := filepath.Join(root, ".bazelversion")
	if err := os.WriteFile(pinFile, []byte("8.6.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(pinFile, old, old); err != nil {
		t.Fatal(err)
	}

	base := NewProvider()
	pinned := base.(builtins.ProjectProvider).ForProject(root)
	hover := base.(builtins.HoverFallback)

	const workers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			for range 20 {
				if _, err := base.Builtins("bazel", bazelKinds[id%len(bazelKinds)]); err != nil {
					t.Errorf("base.Builtins failed: %v", err)
					return
				}
				if _, err := pinned.Builtins("bazel", filekind.KindMODULE); err != nil {
					t.Errorf("pinned.Builtins failed: %v", err)
					return
				}
				_ = pinned.(builtins.ModuleProvider).Modules("bazel", filekind.KindBzl)
				_ = base.(builtins.ModuleProvider).Modules("buck2", filekind.KindBUCK)
				_ = hover.HoverFallback("bazel", filekind.KindBzl, "len")
				_ = hover.HoverFallback("bazel", filekind.KindBzl, "missing")
			}
		}(i)
	}
	close(start)
	wg.Wait()
}

func BenchmarkDialects_Builtins(b *testing.B) {
	root := b.TempDir()
	pinFile := filepath.Join(root, ".bazelversion")
	if err := os.WriteFile(pinFile, []byte("8.0.0\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	old := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(pinFile, old, old); err != nil {
		b.Fatal(err)
	}

	base := NewProvider()
	pinned := base.(builtins.ProjectProvider).ForProject(root)

	cases := []struct {
		name    string
		p       builtins.Provider
		dialect string
		kind    filekind.Kind
	}{
		{"bazel/BUILD", base, "bazel", filekind.KindBUILD},
		{"bazel/bzl", base, "bazel", filekind.KindBzl},
		{"bazel/MODULE", base, "bazel", filekind.KindMODULE},
		{"bazel/MODULE_pinned", pinned, "bazel", filekind.KindMODULE},
		{"bazel/scl", base, "bazel", filekind.KindScl},
		{"buck2/BUCK", base, "buck2", filekind.KindBUCK},
		{"starlark/BUILD", base, "starlark", filekind.KindBUILD},
		{"starlark/starlark", base, "starlark", filekind.KindStarlark},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			if _, err := tc.p.Builtins(tc.dialect, tc.kind); err != nil {
				b.Fatalf("warm load failed: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := tc.p.Builtins(tc.dialect, tc.kind); err != nil {
					b.Fatalf("Builtins failed: %v", err)
				}
			}
		})
	}
}

func BenchmarkDialects_Modules(b *testing.B) {
	root := b.TempDir()
	pinFile := filepath.Join(root, ".bazelversion")
	if err := os.WriteFile(pinFile, []byte("8.6.0\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	old := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(pinFile, old, old); err != nil {
		b.Fatal(err)
	}

	base := NewProvider()
	pinned := base.(builtins.ProjectProvider).ForProject(root)

	cases := []struct {
		name    string
		p       builtins.ModuleProvider
		dialect string
		kind    filekind.Kind
	}{
		{"bazel/bzl", base.(builtins.ModuleProvider), "bazel", filekind.KindBzl},
		{"bazel/bzl_pinned", pinned.(builtins.ModuleProvider), "bazel", filekind.KindBzl},
		{"buck2/BUCK", base.(builtins.ModuleProvider), "buck2", filekind.KindBUCK},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			_ = tc.p.Modules(tc.dialect, tc.kind)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				_ = tc.p.Modules(tc.dialect, tc.kind)
			}
		})
	}
}

func BenchmarkDialects_HoverFallback(b *testing.B) {
	p := NewProvider().(builtins.HoverFallback)
	_ = p.HoverFallback("bazel", filekind.KindBzl, "len")

	for _, tc := range []struct {
		name string
		word string
	}{
		{"hit", "len"},
		{"global", "True"},
		{"miss", "my_local_var"},
		{"excluded", "bytes"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				_ = p.HoverFallback("bazel", filekind.KindBzl, tc.word)
			}
		})
	}
}

func BenchmarkDialects_BazelPin(b *testing.B) {
	b.Run("present_steady", func(b *testing.B) {
		root := b.TempDir()
		pinFile := filepath.Join(root, ".bazelversion")
		if err := os.WriteFile(pinFile, []byte("9.0.0\n"), 0o644); err != nil {
			b.Fatal(err)
		}
		old := time.Now().Add(-10 * time.Second)
		if err := os.Chtimes(pinFile, old, old); err != nil {
			b.Fatal(err)
		}
		p := NewProvider().(builtins.ProjectProvider).ForProject(root).(provider)
		_ = p.bazelPin()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			_ = p.bazelPin()
		}
	})
	b.Run("missing", func(b *testing.B) {
		root := b.TempDir()
		p := NewProvider().(builtins.ProjectProvider).ForProject(root).(provider)
		_ = p.bazelPin()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			_ = p.bazelPin()
		}
	})
}
