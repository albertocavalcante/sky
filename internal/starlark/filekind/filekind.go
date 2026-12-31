// Package filekind defines the types of Starlark files recognized by the SKY toolchain.
package filekind

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Kind represents the type of Starlark file.
type Kind string

const (
	// Generic Starlark file kinds.

	// KindStarlark is a generic .star file.
	KindStarlark Kind = "starlark"
	// KindSkyI is a type stub file (.skyi).
	KindSkyI Kind = "skyi"

	// Bazel file kinds.

	// KindBUILD represents BUILD and BUILD.bazel files.
	KindBUILD Kind = "BUILD"
	// KindBzl represents .bzl extension files.
	KindBzl Kind = "bzl"
	// KindScl represents Bazel Starlark Configuration Language files.
	KindScl Kind = "scl"
	// KindWORKSPACE represents WORKSPACE and WORKSPACE.bazel files.
	KindWORKSPACE Kind = "WORKSPACE"
	// KindMODULE represents MODULE.bazel files (bzlmod).
	KindMODULE Kind = "MODULE"
	// KindREPO represents REPO.bazel files.
	KindREPO Kind = "REPO"
	// KindVENDOR represents VENDOR.bazel files.
	KindVENDOR Kind = "VENDOR"
	// KindBzlmod represents .bzl files used in bzlmod extensions.
	KindBzlmod Kind = "bzlmod"

	// Buck2 file kinds.

	// KindBUCK represents BUCK files.
	KindBUCK Kind = "BUCK"
	// KindBzlBuck represents .bzl files for Buck2.
	KindBzlBuck Kind = "bzl_buck"
	// KindBuckconfig represents .buckconfig files.
	KindBuckconfig Kind = "buckconfig"

	// KindUnknown indicates an unrecognized file type.
	KindUnknown Kind = "unknown"
)

// String returns the string representation of the Kind.
func (k Kind) String() string {
	return string(k)
}

// IsTopLevel returns true if this kind represents a top-level build file
// (e.g., BUILD, WORKSPACE, MODULE.bazel, BUCK).
func (k Kind) IsTopLevel() bool {
	switch k {
	case KindBUILD, KindWORKSPACE, KindMODULE, KindREPO, KindVENDOR, KindBUCK:
		return true
	}
	return false
}

// IsExtension returns true if this kind represents an extension/library file
// (e.g., .bzl, .star files).
func (k Kind) IsExtension() bool {
	switch k {
	case KindBzl, KindScl, KindBzlBuck, KindBzlmod, KindStarlark:
		return true
	}
	return false
}

// IsBazel returns true if this kind is a Bazel-specific file type.
func (k Kind) IsBazel() bool {
	switch k {
	case KindBUILD, KindBzl, KindScl, KindWORKSPACE, KindMODULE, KindREPO, KindVENDOR, KindBzlmod:
		return true
	}
	return false
}

// IsBuck returns true if this kind is a Buck2-specific file type.
func (k Kind) IsBuck() bool {
	switch k {
	case KindBUCK, KindBzlBuck, KindBuckconfig:
		return true
	}
	return false
}

// AllKinds returns all defined file kinds.
func AllKinds() []Kind {
	return []Kind{
		KindStarlark,
		KindSkyI,
		KindBUILD,
		KindBzl,
		KindScl,
		KindWORKSPACE,
		KindMODULE,
		KindREPO,
		KindVENDOR,
		KindBzlmod,
		KindBUCK,
		KindBzlBuck,
		KindBuckconfig,
		KindUnknown,
	}
}

// IsTemplateFile reports whether name is a Bazel or Starlark template file
// (such as value.tmpl.bzl, empty.template.bzl, defs.bzl.tpl, or BUILD.tmpl)
// that typically contains template placeholders rather than valid Starlark.
//
// Automatic directory discovery skips template files, while callers that name
// a template file explicitly can still classify and process it.
func IsTemplateFile(name string) bool {
	base := filepath.Base(name)
	switch base {
	case "BUILD.tmpl", "BUILD.template", "BUILD.tpl":
		return true
	}
	return strings.HasSuffix(base, ".tmpl.bzl") ||
		strings.HasSuffix(base, ".template.bzl") ||
		strings.HasSuffix(base, ".bzl.tpl") ||
		strings.HasSuffix(base, ".tmpl.star") ||
		strings.HasSuffix(base, ".template.star")
}

// IsStarlarkFile returns true if the filename is a recognized Starlark file
// suitable for automatic directory discovery.
// Supports files from: Bazel, Buck2, Pants, Please, Skycfg, Kurtosis, Drone CI, Isopod, Cirrus CI, and generic Starlark.
//
// It excludes template files ([IsTemplateFile]) and is otherwise defined in
// terms of [FromFilename], so every discovered file has a known kind.
func IsStarlarkFile(name string) bool {
	base := filepath.Base(name)
	switch fromBaseName(base) {
	case KindUnknown:
		return false
	case KindBzl:
		return !strings.HasSuffix(base, ".tmpl.bzl") && !strings.HasSuffix(base, ".template.bzl")
	case KindStarlark:
		return !strings.HasSuffix(base, ".tmpl.star") && !strings.HasSuffix(base, ".template.star")
	default:
		return true
	}
}

// FromFilename classifies a file by its base name. It returns [KindUnknown]
// for names that are not Starlark files, which keeps directory walks from
// picking up unrelated files such as README.BUILD.md.
//
// Names are matched case-sensitively, as Bazel does. The Bazel rules are a
// deliberate superset of buildifier's directory discovery. Everything
// buildifier discovers is recognized: BUILD, WORKSPACE, BUILD.*.bazel,
// BUILD.*.oss, WORKSPACE.*.bazel, WORKSPACE.*.oss and any name ending in
// MODULE.bazel (such as deps.MODULE.bazel). On top of that, files that
// buildifier only handles when named explicitly are also recognized, so that
// walks reach them: *.BUILD (zlib.BUILD), *.BUILD.bazel, *_BUILD.bazel and
// WORKSPACE.bzlmod.
// REPO.bazel, VENDOR.bazel and BUCK are discovered too. Bare BUILD.<word>
// names such as BUILD.zlib are not recognized.
func FromFilename(name string) Kind {
	return fromBaseName(filepath.Base(name))
}

func fromBaseName(name string) Kind {
	switch name {
	case "BUILD", "BUILD.bazel":
		return KindBUILD
	case "WORKSPACE", "WORKSPACE.bazel", "WORKSPACE.bzlmod":
		return KindWORKSPACE
	case "MODULE.bazel":
		return KindMODULE
	case "BUCK":
		return KindBUCK
	case "REPO.bazel":
		return KindREPO
	case "VENDOR.bazel":
		return KindVENDOR
	case "Tiltfile":
		return KindStarlark
	}

	if strings.HasSuffix(name, "MODULE.bazel") {
		return KindMODULE
	}

	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	switch ext {
	case ".bazel", ".oss":
		switch {
		case strings.HasPrefix(name, "BUILD."):
			return KindBUILD
		case strings.HasPrefix(name, "WORKSPACE."):
			return KindWORKSPACE
		case ext == ".bazel" && len(stem) > len(".BUILD") && (strings.HasSuffix(stem, ".BUILD") || strings.HasSuffix(stem, "_BUILD")):
			return KindBUILD // e.g. zlib_BUILD.bazel for build_file of a repository rule
		}
	case ".BUILD": // Bazel third-party build files, e.g. zlib.BUILD
		if stem != "" {
			return KindBUILD
		}
	case ".bzl": // Bazel/Buck2 extensions
		return KindBzl
	case ".scl": // Bazel Starlark Configuration Language
		return KindScl
	case ".bxl": // Buck2 BXL (Buck2 Extension Language)
		return KindBzlBuck
	case ".plz": // Please Build
		return KindBUILD
	case ".skyi": // Type stubs
		return KindSkyI
	case ".star", // Generic Starlark (Kurtosis, Drone CI, Cirrus CI, Qri, etc.)
		".starlark", // Full extension variant
		".sky",      // Skycfg and others
		".axl",      // Starlark config files
		".ipd",      // Isopod (Kubernetes)
		".pconf",    // Protoconf config
		".pinc",     // Protoconf include
		".mpconf":   // Protoconf mutable config
		return KindStarlark
	}
	return KindUnknown
}

// ParseExcludes returns the names in value, the comma-separated value of an --exclude
// flag. SkipDirectory compares names only, so a path would exclude nothing.
func ParseExcludes(value string) ([]string, error) {
	var names []string
	for part := range strings.SplitSeq(value, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		// Shells complete a directory with a separator.
		name = strings.TrimSuffix(strings.TrimSuffix(name, "/"), string(filepath.Separator))
		if name == "" || strings.ContainsAny(name, "/"+string(filepath.Separator)) {
			return nil, fmt.Errorf("--exclude takes directory names, not paths: %q", strings.TrimSpace(part))
		}
		names = append(names, name)
	}
	return names, nil
}

// SkipDirectory reports whether a directory encountered during recursive
// discovery should be skipped. Explicit roots must not be passed here.
// Vendor and third_party are intentionally allowed because they may contain
// project-owned code; callers can explicitly exclude those names.
func SkipDirectory(name string, excludes ...string) bool {
	if strings.HasPrefix(name, ".") || name == "node_modules" {
		return true
	}
	for _, exclude := range excludes {
		if name == strings.TrimSpace(exclude) {
			return true
		}
	}
	return false
}
