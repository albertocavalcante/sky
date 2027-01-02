package resolver

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolution_OK(t *testing.T) {
	tests := []struct {
		name       string
		resolution Resolution
		want       bool
	}{
		{
			name: "success with candidates",
			resolution: Resolution{
				ModuleID:   "//foo:bar.bzl",
				Candidates: []string{"/workspace/foo/bar.bzl"},
			},
			want: true,
		},
		{
			name: "success with multiple candidates",
			resolution: Resolution{
				ModuleID:   "//foo:bar.bzl",
				Candidates: []string{"/workspace/foo/bar.bzl", "/external/foo/bar.bzl"},
			},
			want: true,
		},
		{
			name: "failure with error",
			resolution: Resolution{
				Error: ErrModuleNotFound,
			},
			want: false,
		},
		{
			name: "failure with empty candidates",
			resolution: Resolution{
				ModuleID:   "//foo:bar.bzl",
				Candidates: []string{},
			},
			want: false,
		},
		{
			name: "failure with nil candidates",
			resolution: Resolution{
				ModuleID: "//foo:bar.bzl",
			},
			want: false,
		},
		{
			name: "failure with both error and candidates",
			resolution: Resolution{
				ModuleID:   "//foo:bar.bzl",
				Candidates: []string{"/workspace/foo/bar.bzl"},
				Error:      ErrInvalidLoadString,
			},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.resolution.OK(); got != tt.want {
				t.Errorf("Resolution.OK() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolverFunc_ResolveLoad(t *testing.T) {
	tests := []struct {
		name       string
		resolver   ResolverFunc
		fromFile   string
		loadString string
		wantOK     bool
		wantErr    error
	}{
		{
			name: "with ResolveFn returning success",
			resolver: ResolverFunc{
				ResolveFn: func(fromFile, loadString string) Resolution {
					return Resolution{
						ModuleID:   ModuleID(loadString),
						Candidates: []string{"/workspace/foo/bar.bzl"},
					}
				},
			},
			fromFile:   "/workspace/BUILD",
			loadString: "//foo:bar.bzl",
			wantOK:     true,
			wantErr:    nil,
		},
		{
			name: "with ResolveFn returning error",
			resolver: ResolverFunc{
				ResolveFn: func(fromFile, loadString string) Resolution {
					return Resolution{
						Error: ErrModuleNotFound,
					}
				},
			},
			fromFile:   "/workspace/BUILD",
			loadString: "//missing:lib.bzl",
			wantOK:     false,
			wantErr:    ErrModuleNotFound,
		},
		{
			name:       "without ResolveFn",
			resolver:   ResolverFunc{},
			fromFile:   "/workspace/BUILD",
			loadString: "//foo:bar.bzl",
			wantOK:     false,
			wantErr:    ErrNoResolver,
		},
		{
			name: "with nil ResolveFn explicitly",
			resolver: ResolverFunc{
				ResolveFn:         nil,
				WorkspaceRootPath: "/workspace",
			},
			fromFile:   "/workspace/BUILD",
			loadString: "//foo:bar.bzl",
			wantOK:     false,
			wantErr:    ErrNoResolver,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.resolver.ResolveLoad(tt.fromFile, tt.loadString)
			if got.OK() != tt.wantOK {
				t.Errorf("ResolverFunc.ResolveLoad() OK = %v, want %v", got.OK(), tt.wantOK)
			}
			if got.Error != tt.wantErr {
				t.Errorf("ResolverFunc.ResolveLoad() Error = %v, want %v", got.Error, tt.wantErr)
			}
		})
	}
}

func TestResolverFunc_WorkspaceRoot(t *testing.T) {
	tests := []struct {
		name     string
		resolver ResolverFunc
		want     string
	}{
		{
			name: "with workspace root set",
			resolver: ResolverFunc{
				WorkspaceRootPath: "/home/user/workspace",
			},
			want: "/home/user/workspace",
		},
		{
			name:     "without workspace root",
			resolver: ResolverFunc{},
			want:     "",
		},
		{
			name: "with empty workspace root",
			resolver: ResolverFunc{
				WorkspaceRootPath: "",
			},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.resolver.WorkspaceRoot(); got != tt.want {
				t.Errorf("ResolverFunc.WorkspaceRoot() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestErrorTypes(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		wantMsg string
	}{
		{
			name:    "ErrNoResolver",
			err:     ErrNoResolver,
			wantMsg: "no resolver configured",
		},
		{
			name:    "ErrModuleNotFound",
			err:     ErrModuleNotFound,
			wantMsg: "module not found",
		},
		{
			name:    "ErrInvalidLoadString",
			err:     ErrInvalidLoadString,
			wantMsg: "invalid load string",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.wantMsg {
				t.Errorf("error.Error() = %q, want %q", got, tt.wantMsg)
			}
		})
	}
}

func TestResolverFunc_ImplementsLoadResolver(t *testing.T) {
	// Compile-time check that ResolverFunc implements LoadResolver
	var _ LoadResolver = ResolverFunc{}
	var _ LoadResolver = &ResolverFunc{}
}

func TestPackageDirBoundaryAndIndexed(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	dir := filepath.Join(root, "pkg", "inner")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "BUILD"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "x.bzl")
	names := []string{"BUILD.bazel", "BUILD"}
	if got := PackageDir(root, file, names, nil); got != dir {
		t.Errorf("fallback = %q, want %q", got, dir)
	}
	if got := PackageDir(root, file, names, func(name string) bool { return name == "pkg/BUILD" }); got != filepath.Join(root, "pkg") {
		t.Errorf("indexed = %q", got)
	}
	if err := os.WriteFile(filepath.Join(root, "BUILD.bazel"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if got := PackageDir(root, file, names, nil); got != root {
		t.Errorf("root package = %q, want %q", got, root)
	}
	if got := PackageDir(root, file, nil, nil); got != dir {
		t.Errorf("without names = %q, want %q", got, dir)
	}
	outside := filepath.Join(parent, "other", "x.bzl")
	if got := PackageDir(root, outside, names, nil); got != filepath.Dir(outside) {
		t.Errorf("outside = %q", got)
	}
	// File directly in parent of root has rel == "..".
	inParent := filepath.Join(parent, "x.bzl")
	if got := PackageDir(root, inParent, names, nil); got != parent {
		t.Errorf("parent dir = %q, want %q", got, parent)
	}
	// Relative file must return "" even when the current directory contains a marker.
	t.Chdir(parent)
	if got := RepositoryRoot("x.bzl", []string{"BUILD"}, nil); got != "" {
		t.Errorf("RepositoryRoot(relative with marker in cwd) = %q, want empty", got)
	}
}
