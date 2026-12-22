package checker

import (
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialect"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

type codeAt struct {
	line int32
	code string
	sev  Severity
}

func nameDiagnostics(t *testing.T, opts Options, src string) []codeAt {
	t.Helper()
	opts.ReportUnused = false
	diags, err := New(opts).CheckFile("test", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile: %v", err)
	}
	var got []codeAt
	for _, d := range diags {
		got = append(got, codeAt{d.Pos.Line, d.Code, d.Severity})
	}
	return got
}

func TestChecker_PredeclaredAndOpenEnvironments(t *testing.T) {
	src := "glob(['*'])\ncc_libary(name = 'x')\nx = SRCS\n"
	tests := []struct {
		name string
		env  builtins.Environment
		want []codeAt
	}{
		{
			name: "closed environment reports every undefined name as an error",
			env:  builtins.Environment{Names: []string{"glob"}},
			want: []codeAt{{2, "undefined", SeverityError}, {3, "undefined", SeverityError}},
		},
		{
			name: "open environment reports unknown names as warnings",
			env:  builtins.Environment{Names: []string{"glob"}, Openness: builtins.Open},
			want: []codeAt{{2, "unknown-name", SeverityWarning}, {3, "unknown-name", SeverityWarning}},
		},
		{
			name: "predeclared names resolve",
			env:  builtins.Environment{Names: []string{"glob", "cc_libary", "SRCS"}},
			want: nil,
		},
		{
			name: "no environment keeps plain Starlark behaviour",
			env:  builtins.Environment{},
			want: []codeAt{{1, "undefined", SeverityError}, {2, "undefined", SeverityError}, {3, "undefined", SeverityError}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := nameDiagnostics(t, DefaultOptions().WithEnvironment(tt.env), src)
			if !slices.Equal(got, tt.want) {
				t.Errorf("diagnostics = %v, want %v", got, tt.want)
			}
		})
	}
}

// An open environment only softens undefined names; other resolver errors
// keep their severity.
func TestChecker_OpenEnvironmentKeepsOtherResolveErrors(t *testing.T) {
	opts := DefaultOptions().WithEnvironment(builtins.Environment{Openness: builtins.Open})
	got := nameDiagnostics(t, opts, "x = 1\nx = 2\n")
	want := []codeAt{{2, "resolve-error", SeverityError}}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %v, want %v", got, want)
	}
}

func TestChecker_WithEnvironmentDoesNotAliasOptions(t *testing.T) {
	base := DefaultOptions()
	_ = base.WithEnvironment(builtins.Environment{Names: []string{"glob"}})
	if base.Predeclared["glob"] {
		t.Error("WithEnvironment modified the receiver's Predeclared map")
	}
}

type fakeProvider struct {
	env   builtins.Environment
	known bool
}

func (p fakeProvider) Environment(string, filekind.Kind) (builtins.Environment, bool) {
	return p.env, p.known
}

func TestOptionsFor(t *testing.T) {
	src := "rule()\n"
	tests := []struct {
		name     string
		provider builtins.EnvironmentProvider
		want     []codeAt
	}{
		{"known environment", fakeProvider{builtins.Environment{Names: []string{"rule"}}, true}, nil},
		{"open environment", fakeProvider{builtins.Environment{Openness: builtins.Open}, true}, []codeAt{{1, "unknown-name", SeverityWarning}}},
		// An unknown dialect must not silently suppress the check.
		{"unknown dialect", fakeProvider{builtins.Environment{Names: []string{"rule"}, Openness: builtins.Open}, false}, []codeAt{{1, "undefined", SeverityError}}},
		{"nil provider", nil, []codeAt{{1, "undefined", SeverityError}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := nameDiagnostics(t, OptionsFor(tt.provider, "custom", filekind.KindStarlark), src)
			if !slices.Equal(got, tt.want) {
				t.Errorf("diagnostics = %v, want %v", got, tt.want)
			}
		})
	}
}

// A resolver error that is not about an unbound name keeps its severity even
// when it is reported at the position of an unbound name.
func TestChecker_OpenEnvironmentKeepsErrorsAtUnknownNames(t *testing.T) {
	opts := DefaultOptions().WithEnvironment(builtins.Environment{Openness: builtins.Open})
	diags, err := New(opts).CheckFile("BUILD", []byte("f(a = 1, unknown)\n"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range diags {
		got = append(got, d.Severity.String()+" "+d.Code)
	}
	slices.Sort(got)
	want := []string{"error resolve-error", "warning unknown-name", "warning unknown-name"}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %v (%v), want %v", got, diags, want)
	}
}

// The resolver's spelling hint does not stop an unknown name from being
// recognised as one.
func TestChecker_OpenEnvironmentWithSpellingHint(t *testing.T) {
	opts := DefaultOptions().WithEnvironment(builtins.Environment{Openness: builtins.Open})
	got := nameDiagnostics(t, opts, "foo_rule = 1\nfoo_rul(name = 'x')\n")
	want := []codeAt{{2, "unknown-name", SeverityWarning}}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %v, want %v", got, want)
	}
}

// In an environment open only to callees, such as a BUILD file whose host
// may define more rules, an unknown name is a warning only where it is
// called. Every other use of an unbound name is an error.
func TestChecker_OpenCallees(t *testing.T) {
	env := builtins.Environment{Names: []string{"alias", "glob", "select"}, Openness: builtins.OpenCallees}
	warn := codeAt{0, "unknown-name", SeverityWarning}
	fail := codeAt{0, "undefined", SeverityError}
	tests := []struct {
		name string
		src  string
		want []codeAt
	}{
		{"called name", "cc_libary(name = 'x')\n", []codeAt{at(1, warn)}},
		{"value name", "alias(name = 'a', actual = SRCS_TYPO)\n", []codeAt{at(1, fail)}},
		{"called typo in a function body", "def f():\n    return unknown_rule()\n", []codeAt{at(2, fail)}},
		{"call in a lambda body", "x = lambda: unknown_rule()\n", []codeAt{at(1, fail)}},
		{"call in a default expression", "def f(x = unknown_rule()):\n    return x\n", []codeAt{at(1, warn)}},
		{"local typo in a function", "def f(local):\n    return locl\n", []codeAt{at(2, fail)}},
		{"method call receiver", "x.foo()\n", []codeAt{at(1, fail)}},
		{"called and used as a value", "my_rule(name = 'a')\nr = my_rule\n", []codeAt{at(1, warn), at(2, fail)}},
		{"call in a comprehension", "[my_rule(name = n) for n in ['a', 'b']]\n", []codeAt{at(1, warn)}},
		{"nested call", "glob(helper())\n", []codeAt{at(1, warn)}},
		{"call in a keyword argument value", "alias(name = 'a', actual = make_label())\n", []codeAt{at(1, warn)}},
		{"select keys", "alias(name = 'a', actual = select({COND: ':x', '//conditions:default': ':y'}))\n", []codeAt{at(1, fail)}},
		{"called result", "factory()()\n", []codeAt{at(1, warn)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := nameDiagnostics(t, DefaultOptions().WithEnvironment(env), tt.src)
			if !slices.Equal(got, tt.want) {
				t.Errorf("diagnostics = %v, want %v", got, tt.want)
			}
		})
	}
}

func at(line int32, c codeAt) codeAt {
	c.line = line
	return c
}

// The "did you mean" hint considers predeclared and universal names, not
// only the names the file defines.
func TestChecker_SuggestsPredeclaredNames(t *testing.T) {
	tests := []struct {
		name string
		env  builtins.Environment
		src  string
		want string
	}{
		{
			"rule next to a loaded rule",
			builtins.Environment{Names: []string{"cc_library", "cc_test"}, Openness: builtins.OpenCallees},
			"load(':defs.bzl', 'cc_binary')\ncc_libary(name = 'x')\ncc_binary(name = 'y')\n",
			"undefined: cc_libary (did you mean cc_library?)",
		},
		{"universal name", builtins.Environment{}, "x = lenn([])\n", "undefined: lenn (did you mean len?)"},
		{"file global", builtins.Environment{}, "helper_value = 1\nx = helper_valu\n", "undefined: helper_valu (did you mean helper_value?)"},
		{"local in scope", builtins.Environment{}, "def f(counter):\n    return countr\n", "undefined: countr (did you mean counter?)"},
		{"unrelated builtin value", builtins.Environment{}, "x = value\n", "undefined: value"},
		{"prefer related builtin", builtins.Environment{}, "x = struc\n", "undefined: struc (did you mean str?)"},
		{"nothing close", builtins.Environment{Names: []string{"glob"}}, "x = zzzzzz\n", "undefined: zzzzzz"},
		// Ties go to the alphabetically first candidate.
		{"tie", builtins.Environment{Names: []string{"abd", "abc"}}, "x = abx\n", "undefined: abx (did you mean abc?)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := DefaultOptions().WithEnvironment(tt.env)
			opts.ReportUnused = false
			diags, err := New(opts).CheckFile("BUILD", []byte(tt.src))
			if err != nil {
				t.Fatal(err)
			}
			var msgs []string
			for _, d := range diags {
				msgs = append(msgs, d.Message)
			}
			if !slices.Contains(msgs, tt.want) {
				t.Errorf("messages = %q, want %q", msgs, tt.want)
			}
		})
	}
}

func TestTopLevelControlIsReportedOnce(t *testing.T) {
	src := []byte("for x in [1]:\n    print(x)\n")
	for _, tc := range []struct {
		name, dialect string
		p             builtins.EnvironmentProvider
		wantCode      string
	}{
		{"rejected by the rules", "bazel", fakeProvider{builtins.Environment{Syntax: builtins.SyntaxRules{NoControl: true}}, true}, "rejected-syntax"},
		{"unknown bazel", "bazel", fakeProvider{builtins.Environment{}, false}, "resolve-error"},
		{"nil bazel", "bazel", nil, "resolve-error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diags, err := New(OptionsFor(tc.p, tc.dialect, filekind.KindBUILD)).CheckFile("BUILD", src)
			if err != nil {
				t.Fatal(err)
			}
			if len(diags) != 1 || diags[0].Code != tc.wantCode || diags[0].Severity != SeverityError {
				t.Fatalf("diagnostics = %+v, want one %s error", diags, tc.wantCode)
			}
		})
	}
}

func TestDialectWhileResolution(t *testing.T) {
	src := []byte("def f():\n    while True:\n        break\n")
	for _, tc := range []struct {
		name    string
		enabled bool
	}{{"disabled", false}, {"enabled", true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := dialect.Standard()
			d.Features.EnableWhile = tc.enabled
			opts := DefaultOptions().WithDialect(d)
			diags, err := New(opts).CheckFile("x.star", src)
			if err != nil {
				t.Fatal(err)
			}
			for _, diag := range diags {
				if strings.Contains(diag.Message, "does not support while") {
					if tc.enabled {
						t.Fatalf("while rejected: %+v", diags)
					}
					return
				}
			}
			if !tc.enabled {
				t.Fatalf("while accepted: %+v", diags)
			}
		})
	}
}

func TestDialectPreservesOtherOptions(t *testing.T) {
	existing := &syntax.FileOptions{Set: true, TopLevelControl: true, GlobalReassign: true}
	opts := DefaultOptions()
	opts.FileOptions = existing
	d := dialect.Standard()
	d.Features.EnableWhile = true
	got := opts.WithDialect(d)
	if !got.FileOptions.While || !got.FileOptions.TopLevelControl || !got.FileOptions.GlobalReassign || !got.FileOptions.Set {
		t.Fatalf("options lost: %+v", got.FileOptions)
	}
	if existing.While {
		t.Fatal("mutated caller options")
	}
}

func TestNamedDialectUsesSupportedFeaturesWithoutProvider(t *testing.T) {
	for _, name := range []string{"starlark", "bazel", "buck2"} {
		opts := OptionsFor(nil, name, filekind.KindStarlark)
		if opts.FileOptions == nil || opts.FileOptions.While || !opts.FileOptions.Set {
			t.Errorf("%s options = %+v", name, opts.FileOptions)
		}
	}
}

func TestUnsupportedTypedSyntaxAndFStrings(t *testing.T) {
	for _, src := range []string{
		"def f(x: int):\n    return x\n",
		"value = f\"hello\"\n",
	} {
		for _, name := range []string{"starlark", "bazel", "buck2"} {
			diagnostics, err := New(OptionsFor(nil, name, filekind.KindStarlark)).CheckFile("test.star", []byte(src))
			if err != nil {
				t.Fatal(err)
			}
			if len(diagnostics) == 0 || diagnostics[0].Code != "parse-error" {
				t.Errorf("dialect %s, source %q: got diagnostics %+v", name, src, diagnostics)
			}
		}
	}
}

func TestGlobalReassignAndLoadBindsGloballyComeFromEnvironment(t *testing.T) {
	src := "load(\"//:a.bzl\", \"f\")\nload(\"//:a.bzl\", \"f\")\nx = 1\nx = 2\nf(x)\n"
	for _, tc := range []struct {
		name string
		env  builtins.Environment
		want bool // an error is reported
	}{
		{"default", builtins.Environment{}, true},
		{"both", builtins.Environment{GlobalReassign: true, LoadBindsGlobally: true}, false},
		{"load binds globally only", builtins.Environment{LoadBindsGlobally: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultOptions().WithEnvironment(tc.env)
			diags, err := New(opts).CheckFile("BUILD", []byte(src))
			if err != nil {
				t.Fatal(err)
			}
			hasError := slices.ContainsFunc(diags, func(d Diagnostic) bool { return d.Severity == SeverityError })
			if hasError != tc.want {
				t.Fatalf("diagnostics = %+v, want error: %v", diags, tc.want)
			}
		})
	}
}

// A symbol loaded into a global name that nothing reads is still reported.
// TestUnusedLoadWithRebinding covers loading the same name twice.
func TestLoadBindsGloballyKeepsUnusedLoadWarning(t *testing.T) {
	opts := DefaultOptions().WithEnvironment(builtins.Environment{GlobalReassign: true, LoadBindsGlobally: true})
	src := "load(\"//:a.bzl\", \"used\", \"unused\")\nused()\n"
	diags, err := New(opts).CheckFile("BUILD", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || diags[0].Code != "unused" || diags[0].Pos.Line != 1 || !strings.Contains(diags[0].Message, `"unused"`) {
		t.Fatalf("diagnostics = %+v, want one unused-load warning for unused", diags)
	}
}

// An environment's flags are added to the file options. Rebuilding the options
// must keep set() and what the caller had already enabled.
func TestChecker_WithEnvironmentKeepsFileOptions(t *testing.T) {
	env := builtins.Environment{GlobalReassign: true}
	if diags := nameDiagnostics(t, DefaultOptions().WithEnvironment(env), "_x = set([1])\n"); len(diags) != 0 {
		t.Errorf("set() with an environment flag: %v", diags)
	}

	opts := Options{FileOptions: &syntax.FileOptions{While: true}}.WithEnvironment(env)
	if want := (syntax.FileOptions{While: true, GlobalReassign: true}); *opts.FileOptions != want {
		t.Errorf("FileOptions = %+v, want %+v", *opts.FileOptions, want)
	}
}
