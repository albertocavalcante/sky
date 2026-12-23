package main

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

const (
	bsd = "Copyright The Authors\n\nRedistribution and use in source and\nbinary forms, with or without modification"
	mit = "Permission is hereby granted, free of charge, to any person obtaining a copy"
)

// fixture has a Go toolchain and a module cache with the given files.
func fixture(t *testing.T, files map[string]string) (goroot, modcache string) {
	t.Helper()
	root := t.TempDir()
	all := map[string]string{
		"go/VERSION":                          "go1.2.3\ntime 2026-01-01T00:00:00Z\n",
		"go/LICENSE":                          bsd,
		"go/PATENTS":                          "Patent grant",
		"go/src/vendor/golang.org/x/LICENSE":  "Vendored. " + bsd,
		"go/src/cmd/vendor/some.tool/LICENSE": "GNU GENERAL PUBLIC LICENSE",
	}
	for name, text := range files {
		all["mod/"+name] = text
	}
	for name, text := range all {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "go"), filepath.Join(root, "mod")
}

func binary(modules ...*debug.Module) []*debug.BuildInfo {
	return []*debug.BuildInfo{{GoVersion: "go1.2.3", Deps: modules}}
}

func TestNotices(t *testing.T) {
	goroot, modcache := fixture(t, map[string]string{
		"example.com/!upper@v1.0.0/LICENSE":          "Copyright Upper\n" + mit,
		"example.com/!upper@v1.0.0/NOTICE":           "Upper notice",
		"example.com/!upper@v1.0.0/FORK_NOTICE":      "Fork notice",
		"example.com/!upper@v1.0.0/sub/COPYING":      "Copyright Sub\n" + mit,
		"example.com/!upper@v1.0.0/license.go":       "package upper",
		"example.com/!upper@v1.0.0/testdata/LICENSE": "not shipped",
		"example.com/same@v1.0.0/LICENSE":            bsd,
		"example.com/fork@v2.0.0/LICENSE.txt":        "Copyright Fork\r\n" + mit,
		"example.com/unused@v1.0.0/LICENSE":          "Copyright Unused\n" + mit,
		"example.com/original@v1.0.0/LICENSE":        "Copyright Original\n" + mit,
	})
	got, err := notices(goroot, modcache, binary(
		&debug.Module{Path: "example.com/Upper", Version: "v1.0.0"},
		&debug.Module{Path: "example.com/same", Version: "v1.0.0"},
		&debug.Module{
			Path: "example.com/original", Version: "v1.0.0",
			Replace: &debug.Module{Path: "example.com/fork", Version: "v2.0.0"},
		},
	))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Copyright Upper\n", "Upper notice", "Fork notice", "Copyright Sub", "Vendored.", "Copyright Fork\n", "bazelbuild/bazel", "(c) Microsoft",
		// The same text appears once, for everything that uses it.
		"Go standard library go1.2.3\nexample.com/same v1.0.0\n",
	} {
		if strings.Count(got, want) != 1 {
			t.Errorf("want %q once in:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"not shipped", "package upper", "Unused", "Original", "GENERAL PUBLIC"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("unexpected %q", unwanted)
		}
	}
}

func TestNoticesRefuses(t *testing.T) {
	module := &debug.Module{Path: "example.com/m", Version: "v1.0.0"}
	for _, test := range []struct {
		name  string
		files map[string]string
		infos []*debug.BuildInfo
		want  string
	}{
		{"no licence", map[string]string{"example.com/m@v1.0.0/NOTICE": "x"}, binary(module), "no licence file"},
		{"licence only in a subdirectory", map[string]string{"example.com/m@v1.0.0/sub/LICENSE": mit}, binary(module), "no licence file"},
		{"empty licence", map[string]string{"example.com/m@v1.0.0/LICENSE": ""}, binary(module), "check whether"},
		{"unknown licence", map[string]string{"example.com/m@v1.0.0/LICENSE": "All rights reserved"}, binary(module), "check whether"},
		{"copyleft next to a known licence", map[string]string{"example.com/m@v1.0.0/LICENSE": mit + "\nGNU General Public\nLicense"}, binary(module), "check whether"},
		{"module not in the cache", nil, binary(module), "example.com/m v1.0.0"},
		{"local module", nil, binary(&debug.Module{Path: "example.com/m", Version: "(devel)"}), "local directory"},
		{"other toolchain", nil, []*debug.BuildInfo{{GoVersion: "go1.2.4"}}, "built with go1.2.4"},
	} {
		t.Run(test.name, func(t *testing.T) {
			goroot, modcache := fixture(t, test.files)
			_, err := notices(goroot, modcache, test.infos)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("got error %v, want %q", err, test.want)
			}
		})
	}
}

func TestRunRefusesAFileWithoutModules(t *testing.T) {
	goroot, modcache := fixture(t, nil)
	output := filepath.Join(t.TempDir(), "notices.txt")
	if err := run(goroot, modcache, output, []string{filepath.Join(goroot, "LICENSE")}); err == nil {
		t.Error("want an error")
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Errorf("output was written: %v", err)
	}
}
