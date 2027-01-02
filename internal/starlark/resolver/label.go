package resolver

import (
	"fmt"
	"path"
	"strings"
)

// Label is a load label. It always names a file.
type Label struct {
	// Relative is set for ":file": the package of the importing file.
	Relative bool

	// Main is set for "@//pkg:file" and "@@//pkg:file": the main repository.
	Main bool

	// Repo is the repository in "@repo//pkg:file" and "@@repo//pkg:file". It
	// is empty for the repository of the importing file.
	Repo string

	// Canonical is set when Repo was written with "@@".
	Canonical bool

	// Package is the slash-separated package path, empty for the root package.
	Package string

	// File is the slash-separated path of the file inside the package.
	File string
}

// IsLabel reports whether a load path is written as a label, rather than as a
// path relative to the importing file.
func IsLabel(module string) bool {
	return strings.HasPrefix(module, ":") || strings.HasPrefix(module, "//") || strings.HasPrefix(module, "@")
}

// ParseLabel parses a load path for which IsLabel is true. It accepts only the
// form that names a file explicitly, "//pkg:file", and "@repo.bzl", which is
// short for "@repo.bzl//:repo.bzl". Hosts read "//pkg/file" as
// the target "file" of a package "pkg/file", which is never a file to load. No
// part of the result can climb out of its directory, on any operating system.
func ParseLabel(module string) (Label, error) {
	var label Label
	invalid := func(format string, args ...any) (Label, error) {
		return Label{}, fmt.Errorf("invalid label %q: %s", module, fmt.Sprintf(format, args...))
	}

	rest := module
	if after, ok := strings.CutPrefix(rest, "@"); ok {
		rest, label.Canonical = strings.CutPrefix(after, "@")
		repo, below, ok := strings.Cut(rest, "//")
		if !ok && path.Ext(rest) != "" && !strings.ContainsAny(rest, "/:") {
			repo, below, ok = rest, ":"+rest, true
		}
		if !ok {
			if i := strings.IndexAny(rest, "/:"); i >= 0 && !strings.HasSuffix(rest, "/") && !strings.HasSuffix(rest, ":") {
				// A single slash or none before the package.
				at, below := strings.TrimSuffix(module, rest), strings.TrimPrefix(rest[i:], "/")
				if !strings.Contains(below, ":") {
					dir, base := path.Split(below)
					below = strings.TrimSuffix(dir, "/") + ":" + base
				}
				return invalid("write %q", at+rest[:i]+"//"+below)
			}
			return invalid("it names no file; write %q", strings.TrimRight(module, "/:")+"//pkg:file.bzl")
		}
		label.Repo, label.Main = repo, repo == ""
		rest = "//" + below
	}
	if below, ok := strings.CutPrefix(rest, "//"); ok {
		pkg, file, ok := strings.Cut(below, ":")
		if !ok {
			dir, base := path.Split(below)
			if base == "" {
				return invalid("it names no file")
			}
			prefix := strings.TrimSuffix(module, below)
			return invalid("write %q", prefix+strings.TrimSuffix(dir, "/")+":"+base)
		}
		label.Package, label.File = pkg, file
	} else {
		label.Relative = true
		label.File = strings.TrimPrefix(rest, ":")
	}

	if label.File == "" {
		return invalid("it names no file")
	}
	if label.Repo != "" && (label.Repo == "." || label.Repo == ".." || strings.ContainsAny(label.Repo, "/\\:@\x00")) {
		return invalid("invalid repository name %q", label.Repo)
	}
	if strings.ContainsAny(rest, "\\\x00") {
		return invalid(`"/" is the only separator`)
	}
	if strings.Contains(label.File, ":") {
		return invalid("it has more than one \":\"")
	}
	for _, part := range []string{label.Package, label.File} {
		if part == "" {
			continue
		}
		for elem := range strings.SplitSeq(part, "/") {
			if elem == "" || elem == "." || elem == ".." {
				return invalid(`empty, "." and ".." path elements are not allowed`)
			}
		}
	}
	return label, nil
}
