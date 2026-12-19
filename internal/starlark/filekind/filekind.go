// Package filekind defines the types of Starlark files recognized by the SKY toolchain.
package filekind

import (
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
	// KindWORKSPACE represents WORKSPACE and WORKSPACE.bazel files.
	KindWORKSPACE Kind = "WORKSPACE"
	// KindMODULE represents MODULE.bazel files (bzlmod).
	KindMODULE Kind = "MODULE"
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
	case KindBUILD, KindWORKSPACE, KindMODULE, KindBUCK:
		return true
	}
	return false
}

// IsExtension returns true if this kind represents an extension/library file
// (e.g., .bzl, .star files).
func (k Kind) IsExtension() bool {
	switch k {
	case KindBzl, KindBzlBuck, KindBzlmod, KindStarlark:
		return true
	}
	return false
}

// IsBazel returns true if this kind is a Bazel-specific file type.
func (k Kind) IsBazel() bool {
	switch k {
	case KindBUILD, KindBzl, KindWORKSPACE, KindMODULE, KindBzlmod:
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
		KindWORKSPACE,
		KindMODULE,
		KindBzlmod,
		KindBUCK,
		KindBzlBuck,
		KindBuckconfig,
		KindUnknown,
	}
}

// IsStarlarkFile returns true if the filename is a recognized Starlark file.
// Supports files from: Bazel, Buck2, Pants, Please, Tilt, Copybara, Skycfg,
// Kurtosis, Drone CI, Isopod, Cirrus CI, and generic Starlark.
//
// It is the discovery predicate used by directory walks and is defined in
// terms of [FromFilename], so every discovered file has a known kind.
func IsStarlarkFile(name string) bool {
	return FromFilename(name) != KindUnknown
}

// FromFilename classifies a file by its base name. It returns [KindUnknown]
// for names that are not Starlark files, which keeps directory walks from
// picking up unrelated files such as README.BUILD.md.
//
// Names are matched case-sensitively, as Bazel does. The Bazel naming rules
// follow buildifier: BUILD, WORKSPACE and MODULE files may carry a prefix
// (zlib.BUILD, deps.MODULE.bazel) or an infix before .bazel (BUILD.foo.bazel),
// and WORKSPACE.bzlmod is a WORKSPACE file. Bare BUILD.<word> names such as
// BUILD.zlib are not recognized, matching buildifier's own discovery.
func FromFilename(name string) Kind {
	name = filepath.Base(name)
	switch name {
	case "BUILD", "BUILD.bazel":
		return KindBUILD
	case "WORKSPACE", "WORKSPACE.bazel", "WORKSPACE.bzlmod":
		return KindWORKSPACE
	case "MODULE.bazel":
		return KindMODULE
	case "BUCK":
		return KindBUCK
	case "Tiltfile", "REPO.bazel", "VENDOR.bazel":
		return KindStarlark
	}

	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	switch ext {
	case ".bazel":
		switch {
		case strings.HasPrefix(stem, "BUILD.") || strings.HasSuffix(stem, ".BUILD"):
			return KindBUILD
		case strings.HasPrefix(stem, "WORKSPACE.") || strings.HasSuffix(stem, ".WORKSPACE"):
			return KindWORKSPACE
		case strings.HasSuffix(stem, ".MODULE"): // e.g. deps.MODULE.bazel
			return KindMODULE
		}
	case ".BUILD": // Bazel third-party build files, e.g. zlib.BUILD
		if stem != "" {
			return KindBUILD
		}
	case ".bzl": // Bazel/Buck2 extensions
		return KindBzl
	case ".bxl": // Buck2 BXL (Buck2 Extension Language)
		return KindBzlBuck
	case ".plz": // Please Build
		return KindBUILD
	case ".skyi": // Type stubs
		return KindSkyI
	case ".star", // Generic Starlark (Kurtosis, Drone CI, Cirrus CI, Qri, etc.)
		".starlark", // Full extension variant
		".sky",      // Skycfg, Copybara (.bara.sky)
		".axl",      // Starlark config files
		".ipd",      // Isopod (Kubernetes)
		".pconf",    // Protoconf config
		".pinc",     // Protoconf include
		".mpconf":   // Protoconf mutable config
		return KindStarlark
	}
	return KindUnknown
}
