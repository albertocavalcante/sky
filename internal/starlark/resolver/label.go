package resolver

import bazelworkspace "github.com/albertocavalcante/bazel-workspace-go"

// Label is a load label. It always names a file.
type Label = bazelworkspace.Label

// IsLabel reports whether a load path is written as a label, rather than as a
// path relative to the importing file.
func IsLabel(module string) bool {
	return bazelworkspace.IsLabel(module)
}

// ParseLabel parses a load path for which IsLabel is true. It accepts only the
// form that names a file explicitly, "//pkg:file": hosts read "//pkg/file" as
// the target "file" of a package "pkg/file", which is never a file to load. No
// part of the result can climb out of its directory, on any operating system.
func ParseLabel(module string) (Label, error) {
	return bazelworkspace.ParseLabel(module)
}
