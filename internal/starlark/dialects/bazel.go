package dialects

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
func (p provider) bazelCoreHover(word string) builtins.Builtins {
	if p.cache != nil {
		p.cache.hoverOnce.Do(func() {
			p.cache.hoverTable = p.buildBazelCoreHoverTable()
		})
		return p.cache.hoverTable[word]
	}
	return p.buildBazelCoreHoverTable()[word]
}

func (p provider) buildBazelCoreHoverTable() map[string]builtins.Builtins {
	if p.ChainProvider == nil {
		return nil
	}
	core, err := p.ChainProvider.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return nil
	}
	table := make(map[string]builtins.Builtins, len(bazelGlobalFunctions)+3)
	// Only expose global names documented for all Bazel files.
	// https://bazel.build/rules/lib/globals/all
	for _, fn := range core.Functions {
		if !bazelGlobalFunctions[fn.Name] {
			continue
		}
		fn = adaptBazelCore(fn)
		fn.Params = slices.Clip(fn.Params)
		table[fn.Name] = builtins.Builtins{Functions: []builtins.Signature{fn}}
	}
	for _, g := range core.Globals {
		if g.Name == "True" || g.Name == "False" || g.Name == "None" {
			table[g.Name] = builtins.Builtins{Globals: []builtins.Field{g}}
		}
	}
	return table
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
	"8.9.0":     {untested, untested, rejected},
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

const (
	bazelPinMaxBytes   = 128
	bazelPinCacheGuard = 2 * time.Second
	bazelPinCacheLimit = 256
)

// Read only the selected project's saved pin. No launcher or environment
// lookup. Stat-validates on every call with a racy-mtime guard so changing
// the pin needs no editor restart, even under same-size rapid edits.
func (p provider) bazelPin() bazelPin {
	if p.root == "" {
		return bazelPin{}
	}
	pinPath := p.pinPath
	if pinPath == "" {
		pinPath = filepath.Join(p.root, ".bazelversion")
	}
	info, err := os.Lstat(pinPath)
	if err != nil {
		return bazelPin{}
	}
	mode := info.Mode()
	if mode&os.ModeSymlink != 0 {
		// Preserve root-containment validation for symlinks without caching them.
		pin, _, _ := readBazelPinInRoot(p.root)
		return pin
	}
	if !mode.IsRegular() || info.Size() > bazelPinMaxBytes {
		return bazelPin{}
	}
	mtime := info.ModTime()
	size := info.Size()
	if p.cache != nil {
		p.cache.pinMu.RLock()
		entry, ok := p.cache.pins[pinPath]
		p.cache.pinMu.RUnlock()
		if ok && entry.safe && entry.size == size && entry.mode == mode && entry.mtime.Equal(mtime) {
			return entry.pin
		}
	}
	pin, stat, ok := readBazelPinInRoot(p.root)
	if ok && p.cache != nil {
		readAt := time.Now()
		entry := pinCacheEntry{
			pin:   pin,
			mtime: stat.ModTime(),
			size:  stat.Size(),
			mode:  stat.Mode(),
			safe:  readAt.Sub(stat.ModTime()) >= bazelPinCacheGuard,
		}
		p.cache.pinMu.Lock()
		if len(p.cache.pins) >= bazelPinCacheLimit {
			clear(p.cache.pins)
		}
		p.cache.pins[pinPath] = entry
		p.cache.pinMu.Unlock()
	}
	return pin
}

func readBazelPinInRoot(rootDir string) (bazelPin, os.FileInfo, bool) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return bazelPin{}, nil, false
	}
	defer func() { _ = root.Close() }()
	f, err := filekind.OpenRegularFileIn(root, ".bazelversion")
	if err != nil {
		return bazelPin{}, nil, false
	}
	defer func() { _ = f.Close() }()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > bazelPinMaxBytes {
		return bazelPin{}, nil, false
	}
	var buf [bazelPinMaxBytes + 1]byte
	n := 0
	for n < len(buf) {
		nr, rerr := f.Read(buf[n:])
		n += nr
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return bazelPin{}, nil, false
		}
	}
	if n > bazelPinMaxBytes {
		return bazelPin{}, nil, false
	}
	version := strings.TrimSpace(string(buf[:n]))
	release, ok := bazelReleases[version]
	if !ok {
		return bazelPin{}, stat, true
	}
	return bazelPin{version, release}, stat, true
}

func (p bazelPin) note(fact availability) string {
	const snapshot = " Based on the Bazel 9.0.0 snapshot."
	if p.version == "" {
		return snapshot
	}
	if fact == untested {
		return snapshot + " Unverified for the project pin " + p.version + "."
	}
	return snapshot + " Project pin " + p.version + "."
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
			fn.Doc += p.note(p.repoNameNone)
			if p.repoNameNone == rejected {
				fn.Params = slices.Clone(fn.Params)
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
