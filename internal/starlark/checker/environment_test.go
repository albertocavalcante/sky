package checker

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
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
			env:  builtins.Environment{Names: []string{"glob"}, Open: true},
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
	opts := DefaultOptions().WithEnvironment(builtins.Environment{Open: true})
	got := nameDiagnostics(t, opts, "x = 1\nx = 2\n")
	want := []codeAt{{2, "undefined", SeverityError}}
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
		{"open environment", fakeProvider{builtins.Environment{Open: true}, true}, []codeAt{{1, "unknown-name", SeverityWarning}}},
		// An unknown dialect must not silently suppress the check.
		{"unknown dialect", fakeProvider{builtins.Environment{Names: []string{"rule"}, Open: true}, false}, []codeAt{{1, "undefined", SeverityError}}},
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
	opts := DefaultOptions().WithEnvironment(builtins.Environment{Open: true})
	diags, err := New(opts).CheckFile("BUILD", []byte("f(a = 1, unknown)\n"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range diags {
		got = append(got, d.Severity.String()+" "+d.Code)
	}
	slices.Sort(got)
	want := []string{"error undefined", "warning unknown-name", "warning unknown-name"}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %v (%v), want %v", got, diags, want)
	}
}

// The resolver's spelling hint does not stop an unknown name from being
// recognised as one.
func TestChecker_OpenEnvironmentWithSpellingHint(t *testing.T) {
	opts := DefaultOptions().WithEnvironment(builtins.Environment{Open: true})
	got := nameDiagnostics(t, opts, "foo_rule = 1\nfoo_rul(name = 'x')\n")
	want := []codeAt{{2, "unknown-name", SeverityWarning}}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %v, want %v", got, want)
	}
}
