// Package samples runs the tools on small invented projects and compares what they
// print with recorded output, so that a change on real files shows in the diff of a PR.
// Record again with `just record-samples`.
//
// A recorded output says what Sky does, not that it is right.
package samples

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/cmd/skycheck"
	"github.com/albertocavalcante/sky/internal/cmd/skyfmt"
	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/diffutil"
)

var record = flag.Bool("record", false, "write the output of the tools to testdata/expected")

// tree has the content of files by their path with slashes.
type tree map[string]string

func TestSamples(t *testing.T) {
	if *record && os.Getenv("CI") != "" {
		t.Fatal("CI compares, it does not record")
	}
	for _, name := range []string{"bazel", "buck2", "mixed", "starlark"} {
		t.Run(name, func(t *testing.T) {
			version := buildtoolsVersion(t)
			project := read(t, filepath.Join("testdata", "workspaces", name))
			expected, err := filepath.Abs(filepath.Join("testdata", "expected", name))
			if err != nil {
				t.Fatal(err)
			}
			got := run(t, project, version)
			if *record {
				if err := os.RemoveAll(expected); err != nil {
					t.Fatal(err)
				}
				write(t, expected, got, ".txt")
				return
			}
			compare(t, read(t, expected), got)
		})
	}
}

// run returns the output of the tools for a project.
func run(t *testing.T, project tree, version string) tree {
	dir := t.TempDir()
	write(t, dir, project, "")
	t.Chdir(dir)
	got := tree{
		"skycheck": command(project, "skycheck", skycheck.RunWithIO, "."),
		"skylint":  command(project, "skylint", skylint.RunWithIO, "."),
		"skyfmt":   command(project, "skyfmt", skyfmt.RunWithIO, "-w", "."),
	}
	formatted := read(t, dir)
	command(project, "skyfmt", skyfmt.RunWithIO, "-w", ".")
	if !maps.Equal(formatted, read(t, dir)) {
		t.Error("a second run of skyfmt changes files again")
	}

	refused := "buildtools " + version + "\n"
	for _, name := range slices.Sorted(maps.Keys(project)) {
		if base := path.Base(name); base == ".buckconfig" || base == "sky.toml" {
			continue
		}
		got["skyfmt/"+name] = formatted[name]
		// As buildifier does it for a file, without its warnings.
		file, err := build.Parse(name, []byte(project[name]))
		if err != nil {
			refused += err.Error() + "\n"
		} else if out := string(build.Format(file)); out != formatted[name] {
			got["buildifier/"+name] = out
		}
	}
	got["buildifier"] = refused
	return got
}

type tool func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int

// command returns what a user sees in the terminal, with slashes in the paths.
func command(project tree, name string, run tool, args ...string) string {
	var out bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(""), &out, &out)
	text := out.String()
	longestFirst := func(a, b string) int { return cmp.Compare(len(b), len(a)) }
	for _, file := range slices.SortedFunc(maps.Keys(project), longestFirst) {
		text = strings.ReplaceAll(text, filepath.FromSlash(file), file)
	}
	return fmt.Sprintf("$ %s %s\n%s[exit code %d]\n", name, strings.Join(args, " "), text, code)
}

func compare(t *testing.T, want, got tree) {
	t.Helper()
	all := maps.Clone(want)
	maps.Copy(all, got)
	for _, name := range slices.Sorted(maps.Keys(all)) {
		if want[name] != got[name] {
			t.Errorf("%s changed:\n%s", name, diffutil.Unified("recorded/"+name, "now/"+name, []byte(want[name]), []byte(got[name])))
		}
	}
	if t.Failed() {
		t.Log("If every change is right, run `just record-samples` and explain each kind of change in the PR.")
	}
}

// read returns the files below dir without the suffix ".txt". The samples have it
// so that Bazel, Gazelle and Sky itself do not take them for files of this repository.
func read(t *testing.T, dir string) tree {
	t.Helper()
	files := tree{}
	err := filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Stat(file) // Bazel links to the files
		if err != nil || info.IsDir() {
			return err
		}
		content, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(dir, file)
		files[strings.TrimSuffix(filepath.ToSlash(name), ".txt")] = string(content)
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return files
}

func write(t *testing.T, dir string, files tree, suffix string) {
	t.Helper()
	for name, content := range files {
		file := filepath.Join(dir, filepath.FromSlash(name)+suffix)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func buildtoolsVersion(t *testing.T) string {
	t.Helper()
	mod, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`github\.com/bazelbuild/buildtools (\S+)`).FindSubmatch(mod)
	if match == nil {
		t.Fatal("go.mod does not name buildtools")
	}
	return string(match[1])
}
