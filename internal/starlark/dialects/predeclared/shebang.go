package predeclared

import (
	"bytes"
	"path"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// LucicfgNames are the names LUCI's lucicfg predeclares beyond core Starlark.
// Sources in luci/luci-go:
//   - starlark/interpreter/interpreter.go: exec
//   - lucicfg/generator.go: json, proto, stacktrace, struct, to_json (fail is in core)
//   - lucicfg/starlark/stdlib/builtins.star: acl, buildbucket, cq, io, luci, lucicfg,
//     resultdb, scheduler, swarming, time
var LucicfgNames = []string{
	"acl",
	"buildbucket",
	"cq",
	"exec",
	"io",
	"json",
	"luci",
	"lucicfg",
	"proto",
	"resultdb",
	"scheduler",
	"stacktrace",
	"struct",
	"swarming",
	"time",
	"to_json",
}

// Shebang reports a host environment inferred from a leading #! shebang line
// in src, along with the recognized host name. It returns false when src has
// no recognized shebang.
func Shebang(src []byte) (env builtins.Environment, host string, ok bool) {
	switch shebangCommand(src) {
	case "lucicfg":
		return builtins.Environment{
			Names:    slices.Clone(LucicfgNames),
			Openness: builtins.Open,
		}, "lucicfg", true
	default:
		return builtins.Environment{}, "", false
	}
}

// ShebangFor reports a shebang-inferred host environment for a classified file
// when no explicit dialect choice (flag, config rule, default, or dialect file)
// or Sky-owned filename already decided its environment.
func ShebangFor(path string, class classifier.Classification, src []byte) (env builtins.Environment, host string, ok bool) {
	if class.Dialect != "starlark" {
		return builtins.Environment{}, "", false
	}
	if class.FileKind != filekind.KindStarlark && class.FileKind != filekind.KindUnknown {
		return builtins.Environment{}, "", false
	}
	if class.Reason.By != "" && class.Reason.By != "name" {
		return builtins.Environment{}, "", false
	}
	if filekind.IsSkytest(path) || filekind.IsSkyConfig(path) {
		return builtins.Environment{}, "", false
	}
	return Shebang(src)
}

// shebangCommand extracts the invoked executable's base name from a leading
// POSIX #! line, resolving /usr/bin/env wrappers (including -S, flags, and
// VAR=value assignments). Returns "" when src has no valid leading shebang.
func shebangCommand(src []byte) string {
	src = source.WithoutBOM(src)
	if !bytes.HasPrefix(src, []byte("#!")) {
		return ""
	}
	line, _, _ := bytes.Cut(src[2:], []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	fields := strings.Fields(string(line))
	if len(fields) == 0 {
		return ""
	}
	cmd := baseCommand(fields[0])
	if cmd != "env" {
		return cmd
	}
	for i := 1; i < len(fields); i++ {
		arg := fields[i]
		if arg == "--" {
			if i+1 < len(fields) {
				return baseCommand(fields[i+1])
			}
			return ""
		}
		if strings.HasPrefix(arg, "-") {
			switch arg {
			case "-u", "--unset", "-C", "--chdir", "-P", "-a":
				i++ // skip option value
			default:
				if rest, ok := cutSplitArg(arg); ok {
					rest = strings.Trim(rest, `"'`)
					if rest != "" && !strings.HasPrefix(rest, "-") && !strings.Contains(rest, "=") {
						return baseCommand(rest)
					}
				}
			}
			continue
		}
		if strings.Contains(arg, "=") {
			continue
		}
		return baseCommand(arg)
	}
	return ""
}

func cutSplitArg(arg string) (string, bool) {
	if rest, ok := strings.CutPrefix(arg, "-S"); ok && rest != "" {
		return rest, true
	}
	if rest, ok := strings.CutPrefix(arg, "--split-string="); ok && rest != "" {
		return rest, true
	}
	return "", false
}

func baseCommand(tok string) string {
	tok = strings.Trim(tok, `"'`)
	if tok == "" {
		return ""
	}
	base := path.Base(tok)
	if base == "." || base == "/" {
		return ""
	}
	return base
}
