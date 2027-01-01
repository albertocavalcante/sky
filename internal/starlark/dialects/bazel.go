package dialects

import (
	"io"
	"os"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/repository"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// bazelGlobalFunctions are the core functions Bazel predeclares in every file
// it evaluates, and the only core functions its dialects offer.
// https://bazel.build/rules/lib/globals/all
var bazelGlobalFunctions = map[string]bool{
	"abs": true, "all": true, "any": true, "bool": true, "dict": true, "dir": true,
	"enumerate": true, "fail": true, "float": true, "getattr": true, "hasattr": true,
	"hash": true, "int": true, "len": true, "list": true, "max": true, "min": true,
	"print": true, "range": true, "repr": true, "reversed": true, "set": true,
	"sorted": true, "str": true, "tuple": true, "type": true, "zip": true,
}

// bazelCoreHover adapts standard declarations for documentation only.
func bazelCoreHover(provider builtins.Provider, word string) builtins.Builtins {
	core, err := provider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return builtins.Builtins{}
	}
	// Only expose global names documented for all Bazel files.
	// https://bazel.build/rules/lib/globals/all
	for _, fn := range core.Functions {
		if fn.Name != word {
			continue
		}
		if !bazelGlobalFunctions[word] {
			return builtins.Builtins{}
		}
		fn = adaptBazelCore(fn)
		return builtins.Builtins{Functions: []builtins.Signature{fn}}
	}
	for _, g := range core.Globals {
		if g.Name == word && (word == "True" || word == "False" || word == "None") {
			return builtins.Builtins{Globals: []builtins.Field{g}}
		}
	}
	return builtins.Builtins{}
}

// adaptBazelCore describes a core function as Bazel documents it. It changes
// a copy, never the provider's cached parameters.
func adaptBazelCore(fn builtins.Signature) builtins.Signature {
	switch fn.Name {
	case "dict":
		fn.Params = []builtins.Param{{Name: "pairs", Default: "[]"}, {Name: "kwargs", KWArgs: true}}
	case "fail":
		fn.Params = []builtins.Param{
			{Name: "args", Variadic: true},
			{Name: "msg", Type: "string | None", Default: "None"},
			{Name: "attr", Type: "string | None", Default: "None"},
			{Name: "sep", Type: "string", Default: `" "`},
			{Name: "stack_trace", Type: "bool", Default: "True"},
		}
	case "hash":
		fn.Params = []builtins.Param{{Name: "value", Type: "string", Required: true}}
		fn.Doc = "Returns a deterministic hash of a string, as Java's String.hashCode() computes it."
	case "sorted":
		// The data model has no keyword-only marker, so say it in the text.
		fn.Doc += ". The reverse parameter is keyword-only."
	case "list":
		fn.Params = []builtins.Param{{Name: "x", Default: "[]"}}
	case "print":
		fn.Doc = "Prints a debug message during Bazel evaluation."
	case "range":
		fn.Params = []builtins.Param{{Name: "start_or_stop"}, {Name: "stop", Default: "unbound"}, {Name: "step", Default: "1"}}
		fn.ReturnType = "sequence"
	}
	return fn
}

// RepositoryMarkers implements builtins.RepositoryProvider.
func (provider) RepositoryMarkers(dialect string) []string {
	return repository.Markers(dialect)
}

// PackageFiles implements builtins.PackageProvider.
func (provider) PackageFiles(dialect string) []string {
	return repository.PackageFiles(dialect)
}

// Each fact describes one call under default semantics. An untested call
// retains the bundled signature. See the native probes in
// https://github.com/albertocavalcante/sky/issues/772.
type availability uint8

const (
	untested availability = iota
	accepted
	rejected
)

type bazelRelease struct {
	flagAlias, repoNameNone, labelListDict availability
}

// Use exact releases. Some 7.x releases received changes after 8.0 branched.
var bazelReleases = map[string]bazelRelease{
	"6.6.0":     {rejected, rejected, rejected},
	"7.0.0":     {rejected, rejected, rejected},
	"7.5.0":     {rejected, rejected, untested},
	"7.6.0":     {rejected, accepted, untested},
	"7.7.0":     {accepted, accepted, untested},
	"7.7.3":     {untested, untested, rejected},
	"8.0.0":     {rejected, rejected, untested},
	"8.1.1":     {rejected, rejected, untested},
	"8.2.0":     {rejected, accepted, untested},
	"8.4.2":     {rejected, accepted, untested},
	"8.5.0":     {accepted, accepted, untested},
	"8.6.0":     {accepted, accepted, rejected},
	"8.9.0":     {accepted, accepted, rejected},
	"9.0.0":     {accepted, accepted, accepted},
	"9.0.1":     {accepted, accepted, accepted},
	"9.3.3":     {accepted, accepted, accepted},
	"9.4.0":     {accepted, accepted, accepted},
	"10.0.0rc5": {accepted, accepted, accepted},
}

type bazelPin struct {
	version string
	bazelRelease
}

// Read only the selected project's saved pin. No launcher or environment
// lookup. Re-read it on demand so changing the pin needs no editor restart.
func (p provider) bazelPin() bazelPin {
	if p.root == "" {
		return bazelPin{}
	}
	root, err := os.OpenRoot(p.root)
	if err != nil {
		return bazelPin{}
	}
	defer func() { _ = root.Close() }()
	f, err := filekind.OpenRegularFileIn(root, ".bazelversion")
	if err != nil {
		return bazelPin{}
	}
	defer func() { _ = f.Close() }()
	const limit = 128
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return bazelPin{}
	}
	version := strings.TrimSpace(string(data))
	release, ok := bazelReleases[version]
	if !ok {
		return bazelPin{}
	}
	return bazelPin{version, release}
}

const bazelSnapshotNote = " Based on the Bazel 9.0.0 snapshot."

func (p bazelPin) note(fact availability) string {
	if p.version == "" {
		return bazelSnapshotNote
	}
	if fact == untested {
		return bazelSnapshotNote + " Unverified for the project pin " + p.version + "."
	}
	return bazelSnapshotNote + " Project pin " + p.version + "."
}

// repoNameNoneNote describes only the probed call form under default semantics.
func (p bazelPin) repoNameNoneNote() string {
	if p.version == "" {
		return bazelSnapshotNote
	}
	note := bazelSnapshotNote + " Project pin " + p.version + "."
	switch p.repoNameNone {
	case accepted:
		return note + " This release accepts repo_name = None by default."
	case rejected:
		return note + " This release rejects repo_name = None by default."
	default:
		return note + " Support for repo_name = None is unverified."
	}
}

func (p bazelPin) adjustModule(b *builtins.Builtins) {
	if p.flagAlias == rejected {
		b.Functions = slices.DeleteFunc(b.Functions, func(f builtins.Signature) bool { return f.Name == "flag_alias" })
		b.Globals = slices.DeleteFunc(b.Globals, func(g builtins.Field) bool { return g.Name == "flag_alias" })
	}
	for i := range b.Functions {
		fn := &b.Functions[i]
		switch fn.Name {
		case "flag_alias":
			fn.Doc += p.note(p.flagAlias)
		case "bazel_dep":
			fn.Doc += p.repoNameNoneNote()
			if p.repoNameNone == rejected {
				for j, param := range fn.Params {
					if param.Name == "repo_name" {
						fn.Params[j].Type = "string"
					}
				}
			}
		}
	}
}

func (p bazelPin) adjustAttr(attr *builtins.TypeDef) {
	if p.labelListDict == rejected {
		attr.Methods = slices.DeleteFunc(attr.Methods, func(m builtins.Signature) bool { return m.Name == "label_list_dict" })
		return
	}
	for i := range attr.Methods {
		if attr.Methods[i].Name == "label_list_dict" {
			attr.Methods[i].Doc += p.note(p.labelListDict)
		}
	}
}
