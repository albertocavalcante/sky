package filekind

import (
	"testing"
)

func TestKind_String(t *testing.T) {
	tests := []struct {
		kind Kind
		want string
	}{
		{KindStarlark, "starlark"},
		{KindBUILD, "BUILD"},
		{KindBzl, "bzl"},
		{KindScl, "scl"},
		{KindWORKSPACE, "WORKSPACE"},
		{KindMODULE, "MODULE"},
		{KindBUCK, "BUCK"},
		{KindUnknown, "unknown"},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			if got := tt.kind.String(); got != tt.want {
				t.Errorf("Kind.String() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestKind_IsTopLevel(t *testing.T) {
	tests := []struct {
		kind Kind
		want bool
	}{
		{KindBUILD, true},
		{KindWORKSPACE, true},
		{KindMODULE, true},
		{KindBUCK, true},
		{KindBzl, false},
		{KindStarlark, false},
		{KindUnknown, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			if got := tt.kind.IsTopLevel(); got != tt.want {
				t.Errorf("Kind.IsTopLevel() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestKind_IsExtension(t *testing.T) {
	tests := []struct {
		kind Kind
		want bool
	}{
		{KindBzl, true},
		{KindScl, true},
		{KindBzlBuck, true},
		{KindBzlmod, true},
		{KindStarlark, true},
		{KindBUILD, false},
		{KindWORKSPACE, false},
		{KindUnknown, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			if got := tt.kind.IsExtension(); got != tt.want {
				t.Errorf("Kind.IsExtension() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestKind_IsBazel(t *testing.T) {
	tests := []struct {
		kind Kind
		want bool
	}{
		{KindBUILD, true},
		{KindBzl, true},
		{KindScl, true},
		{KindWORKSPACE, true},
		{KindMODULE, true},
		{KindBzlmod, true},
		{KindBUCK, false},
		{KindStarlark, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			if got := tt.kind.IsBazel(); got != tt.want {
				t.Errorf("Kind.IsBazel() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestKind_IsBuck(t *testing.T) {
	tests := []struct {
		kind Kind
		want bool
	}{
		{KindBUCK, true},
		{KindBzlBuck, true},
		{KindBuckconfig, true},
		{KindBUILD, false},
		{KindStarlark, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			if got := tt.kind.IsBuck(); got != tt.want {
				t.Errorf("Kind.IsBuck() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAllKinds(t *testing.T) {
	kinds := AllKinds()
	if len(kinds) == 0 {
		t.Error("AllKinds() returned empty slice")
	}

	// Check that KindUnknown is included
	found := false
	for _, k := range kinds {
		if k == KindUnknown {
			found = true
			break
		}
	}
	if !found {
		t.Error("AllKinds() should include KindUnknown")
	}
}

func TestIsStarlarkFile(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		// Bazel files (exact matches)
		{"BUILD", true},
		{"BUILD.bazel", true},
		{"WORKSPACE", true},
		{"WORKSPACE.bazel", true},
		{"MODULE.bazel", true},

		// Buck2 files
		{"BUCK", true},

		// Tilt files
		{"Tiltfile", true},

		// Bazel naming variants recognized by buildifier
		{"zlib.BUILD", true},
		{"zlib.BUILD.bazel", true},
		{"zlib_BUILD.bazel", true},
		{"BUILD.zlib.bazel", true},
		{"deps.MODULE.bazel", true},
		{"WORKSPACE.bzlmod", true},
		{"WORKSPACE.local.bazel", true},
		{"BUILD.foo.oss", true},
		{"BUILD.oss", true},
		{"WORKSPACE.foo.oss", true},
		{"XMODULE.bazel", true}, // buildifier discovers any name ending in MODULE.bazel
		{".MODULE.bazel", true},
		{"REPO.bazel", true},
		{"VENDOR.bazel", true},

		// Extension-based matches
		{"rules.bzl", true},
		{"tmpl.bzl", true},
		{"template.bzl", true},
		{"expand_template.bzl", true},
		{"defs.bxl", true},
		{"main.star", true},
		{"template.star", true},
		{"config.starlark", true},
		{"config.sky", true},
		{"types.skyi", true},
		{"config.axl", true},
		{"deploy.ipd", true},
		{"build.plz", true},
		{"config.pconf", true},
		{"include.pinc", true},
		{"mutable.mpconf", true},

		// Bazel/Starlark template files excluded from automatic discovery
		{"value.tmpl.bzl", false},
		{"empty.template.bzl", false},
		{"defs.bzl.tpl", false},
		{"config.tmpl.star", false},
		{"config.template.star", false},
		{"BUILD.tmpl", false},
		{"BUILD.template", false},
		{"BUILD.tpl", false},

		// Non-Starlark files
		{"main.go", false},
		{"README.md", false},
		{"Makefile", false},
		{"BUILD.txt", false},
		{"README.BUILD.md", false},
		{"BUILD.md", false},
		{"BUILD.zlib", false}, // buildifier does not discover bare BUILD.<word> either
		{".BUILD", false},
		{".BUILD.bazel", false},
		{"_BUILD.bazel", false},
		{"REBUILD.bazel", false},
		{"foo.WORKSPACE", false},
		{"foo.WORKSPACE.bazel", false},
		{"MODULE.bazel.oss", false},
		{"foo.oss", false},
		{"build", false},
		{"module.bazel", false},
		{"deps.MODULE", false},
		{"WORKSPACE.md", false},
		{"other.bazel", false},
		{"config.json", false},
		{"script.py", false},
		{".bzl", true}, // Hidden file with .bzl extension is still a Starlark file
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsStarlarkFile(tt.name); got != tt.want {
				t.Errorf("IsStarlarkFile(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

func TestFromFilename(t *testing.T) {
	tests := []struct {
		name string
		want Kind
	}{
		{"BUILD", KindBUILD},
		{"BUILD.bazel", KindBUILD},
		{"zlib.BUILD", KindBUILD},
		{"zlib.BUILD.bazel", KindBUILD},
		{"zlib_BUILD.bazel", KindBUILD},
		{"BUILD.zlib.bazel", KindBUILD},
		{"pkg/sub/zlib.BUILD", KindBUILD},
		{"BUILD.foo.oss", KindBUILD},
		{"WORKSPACE.foo.oss", KindWORKSPACE},
		{"XMODULE.bazel", KindMODULE},
		{".BUILD.bazel", KindUnknown},
		{"foo.WORKSPACE.bazel", KindUnknown},
		{"WORKSPACE", KindWORKSPACE},
		{"WORKSPACE.bazel", KindWORKSPACE},
		{"WORKSPACE.bzlmod", KindWORKSPACE},
		{"WORKSPACE.local.bazel", KindWORKSPACE},
		{"MODULE.bazel", KindMODULE},
		{"deps.MODULE.bazel", KindMODULE},
		{"rules.bzl", KindBzl},
		{"value.tmpl.bzl", KindBzl},
		{"empty.template.bzl", KindBzl},
		{"config.tmpl.star", KindStarlark},
		{"defs.scl", KindScl},
		{"REPO.bazel", KindREPO},
		{"VENDOR.bazel", KindVENDOR},
		{"BUCK", KindBUCK},
		{"defs.bxl", KindBzlBuck},
		{"x.plz", KindBUILD},
		{"Tiltfile", KindStarlark},
		{"main.star", KindStarlark},
		{"types.skyi", KindSkyI},
		{"README.BUILD.md", KindUnknown},
		{"BUILD.md", KindUnknown},
		{"main.go", KindUnknown},
		{"", KindUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FromFilename(tt.name); got != tt.want {
				t.Errorf("FromFilename(%q) = %q, want %q", tt.name, got, tt.want)
			}
			if got, want := IsStarlarkFile(tt.name), tt.want != KindUnknown && !IsTemplateFile(tt.name); got != want {
				t.Errorf("IsStarlarkFile(%q) = %v, want %v (must agree with FromFilename excluding templates)", tt.name, got, want)
			}
		})
	}
}

func TestIsTemplateFile(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"value.tmpl.bzl", true},
		{"pkg/sub/value.tmpl.bzl", true},
		{"empty.template.bzl", true},
		{"defs.bzl.tpl", true},
		{"config.tmpl.star", true},
		{"config.template.star", true},
		{"BUILD.tmpl", true},
		{"pkg/BUILD.template", true},
		{"BUILD.tpl", true},

		{"defs.bzl", false},
		{"tmpl.bzl", false},
		{"template.bzl", false},
		{"expand_template.bzl", false},
		{"config.star", false},
		{"template.star", false},
		{"BUILD", false},
		{"BUILD.bazel", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsTemplateFile(tt.name); got != tt.want {
				t.Errorf("IsTemplateFile(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}
