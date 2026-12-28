package skytest

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

const bazelExample = "../../../examples/skytest-bazel"

func readExample(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(bazelExample, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

func TestBazelExample(t *testing.T) {
	files := map[string]string{"BUILD.bazel": ""}
	for _, name := range []string{"bazel_stubs.star", "greeting.bzl", "greeting_test.star"} {
		files[name] = readExample(t, name)
	}
	dir := writeTree(t, files)
	code, out, errOut := runSkytest(t, "-stubs", filepath.Join(dir, "bazel_stubs.star"), dir)
	if code != exitOK || !strings.Contains(out, "3 passed, 0 failed") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
	if code, _, errOut := runSkytest(t, dir); code == exitOK || !strings.Contains(errOut, "undefined: ") {
		t.Errorf("without stubs: exit %d, %s", code, errOut)
	}
}

// Reports name a stub file relative to the working directory, but its functions
// still count as functions of the host.
func TestStubFileBelowTheWorkingDirectory(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"host.star":   "def native():\n    pass\n",
		"a_test.star": "def test_type():\n    assert.eq(type(native), \"builtin_function_or_method\")\n",
	})
	t.Chdir(dir)
	for _, stubs := range []string{"host.star", filepath.Join(dir, "host.star")} {
		if code, out, errOut := runSkytest(t, "-stubs", stubs, "."); code != exitOK {
			t.Errorf("-stubs %s: exit %d\n%s%s", stubs, code, out, errOut)
		}
	}
}

// The example covers every name that sky knows for Bazel .bzl files.
func TestBazelStubsAreComplete(t *testing.T) {
	env, ok := predeclared.Provider{}.Environment("bazel", filekind.KindBzl)
	if !ok || len(env.Names) == 0 {
		t.Fatal("no names for Bazel .bzl files")
	}
	dir := writeTree(t, map[string]string{
		"stubs.star":  readExample(t, "bazel_stubs.star"),
		"names.bzl":   "NAMES = [" + strings.Join(env.Names, ", ") + "]\n",
		"x_test.star": "load(\"names.bzl\", \"NAMES\")\ndef test_loads():\n    pass\n",
	})
	if code, _, errOut := runSkytest(t, "-stubs", filepath.Join(dir, "stubs.star"), dir); code != exitOK {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

// What the example promises about provider(), and what it refuses.
func TestBazelStubsFidelity(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"stubs.star": readExample(t, "bazel_stubs.star"),
		"good_test.star": `
def _init(x):
    return {"x": x, "double": 2 * x}
P, _new_p = provider("doc", fields = ["x", "double"], init = _init)
Q = provider()
RULES = {"r": rule(implementation = _init, attrs = {"deps": attr.label_list(providers = [Q, CcInfo])})}
NO_DEPS = depset()
FLAG = config.string(flag = True)
DEFAULT = Label("//:x")
def test_provider():
    assert.eq((P(3).x, P(3).double), (3, 6))
    assert.eq(P(3), _new_p(x = 3, double = 6))
    assert.ne(Q(x = 3), provider()(x = 3))
    assert.fails(lambda: _new_p(y = 1), "unexpected field")
def test_types():
    assert.eq([type(v) for v in [RULES["r"], NO_DEPS, DEFAULT, P, Q, Q(), FLAG]], ["rule", "depset", "Label", "Provider", "Provider", "struct", "BuildSetting"])
    assert.eq([type(v) for v in [rule, provider, attr.label, native.glob, native]], 4 * ["builtin_function_or_method"] + ["native"])
`,
		"bad_test.star": `
r = rule(implementation = None)
def test_instantiate(): r(name = "x")
def test_glob(): native.glob(["*"])
def test_depset(): depset([1]).to_list()
def test_label(): x = "%s" % Label("//:x")
def test_select(): x = select({}) + []
def test_info(): DefaultInfo(files = [])
def test_unknown(): x = cc_common.compile
def test_caught(): assert.fails(lambda: native.glob(["*"]))
def test_compare(): assert.true(Label("//:x") != "//:x")
def test_text(): assert.true(str(provider()))
`,
	})
	stubs := "-stubs=" + filepath.Join(dir, "stubs.star")
	if code, out, errOut := runSkytest(t, stubs, filepath.Join(dir, "good_test.star")); code != exitOK {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
	code, out, errOut := runSkytest(t, stubs, filepath.Join(dir, "bad_test.star"))
	if code != exitFailed || !strings.Contains(out, "0 passed, 10 failed") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
	for _, name := range []string{"rule(...)", "native.glob", "depset(...).to_list", "Label(...)", "select(...)", "DefaultInfo", "cc_common.compile", "Provider"} {
		if !strings.Contains(out+errOut, "host stub "+name+" has no implementation") {
			t.Errorf("no error names %s:\n%s%s", name, out, errOut)
		}
	}
}

// Stubs from the config come before those of the command line, and are
// relative to the config file.
func TestStubsFromConfig(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"conf/sky.toml":    "[test]\nstubs = [\"a.stubs\"]\n",
		"conf/config.star": "def configure():\n    return {\"test\": {\"stubs\": [\"a.stubs\"]}}\n",
		"conf/a.stubs":     "a = 1\nb = 1\n",
		"b.stubs":          "b = a + 1\n",
		"lib.bzl":          "ab = (a, b)\n",
		"x_test.star":      "load(\"lib.bzl\", \"ab\")\ndef test_x():\n    assert.eq(ab, (1, 2))\n",
	})
	for _, config := range []string{"sky.toml", "config.star"} {
		code, out, errOut := runSkytest(t, "-config", filepath.Join(dir, "conf", config), "-stubs", filepath.Join(dir, "b.stubs"), filepath.Join(dir, "x_test.star"))
		if code != exitOK {
			t.Errorf("%s: exit %d\n%s%s", config, code, out, errOut)
		}
	}
}

func TestWatchFollowsStubs(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"host.stubs":  "x = 1\n",
		"x_test.star": "def test_x():\n    assert.eq(x, 1)\n",
	})
	watchUntilFailure(t, filepath.Join(dir, "host.stubs"), "x = 2\n", "-stubs", filepath.Join(dir, "host.stubs"), filepath.Join(dir, "x_test.star"))
}

func TestWatchDiscoversNewTestFile(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"a_test.star": "def test_a():\n    assert.eq(1, 1)\n",
	})

	reader, writer := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- RunWithIO(ctx, []string{"-watch", dir}, nil, writer, io.Discard)
		_ = writer.Close()
	}()
	timeout := time.AfterFunc(30*time.Second, func() { _ = reader.CloseWithError(errors.New("new test file did not run within 30 seconds")) })
	defer timeout.Stop()

	created, ranNew, editedA, ranBothAfterEdit := false, false, false, false
	lines := bufio.NewScanner(reader)
	for !ranBothAfterEdit && lines.Scan() {
		line := lines.Text()
		switch {
		case !created && strings.Contains(line, "1 passed"):
			created = true
			if err := os.WriteFile(filepath.Join(dir, "b_test.star"), []byte("def test_b():\n    assert.eq(1, 2)\n"), 0o644); err != nil {
				t.Error(err)
			}
		case created && !ranNew && strings.Contains(line, "1 failed") && strings.Contains(line, "2 total"):
			ranNew = true
			editedA = true
			if err := os.WriteFile(filepath.Join(dir, "a_test.star"), []byte("def test_a():\n    assert.eq(2, 2)\n"), 0o644); err != nil {
				t.Error(err)
			}
		case editedA && strings.Contains(line, "1 failed") && strings.Contains(line, "2 total"):
			ranBothAfterEdit = true
		}
	}
	if !ranNew {
		t.Errorf("creating b_test.star did not run it in watch mode: %v", lines.Err())
	} else if !ranBothAfterEdit {
		t.Errorf("editing a_test.star did not include newly discovered b_test.star: %v", lines.Err())
	}
	cancel()
	go func() { _, _ = io.Copy(io.Discard, reader) }()
	<-done
}

// watchUntilFailure starts watch mode with args, whose tests pass, replaces
// file with src and waits for a rerun that fails.
func watchUntilFailure(t *testing.T, file, src string, args ...string) {
	t.Helper()
	reader, writer := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- RunWithIO(ctx, append([]string{"-watch", "-affected-only"}, args...), nil, writer, io.Discard)
		_ = writer.Close()
	}()
	timeout := time.AfterFunc(30*time.Second, func() { _ = reader.CloseWithError(errors.New("no rerun within 30 seconds")) })
	defer timeout.Stop()
	edited, rerun := false, false
	lines := bufio.NewScanner(reader)
	for !rerun && lines.Scan() {
		switch line := lines.Text(); {
		case !edited && strings.Contains(line, "1 passed"):
			edited = true
			if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
				t.Error(err)
			}
		case edited && strings.Contains(line, "1 failed"):
			rerun = true
		}
	}
	if !rerun {
		t.Errorf("editing %s did not rerun the test: %v", file, lines.Err())
	}
	cancel()
	go func() { _, _ = io.Copy(io.Discard, reader) }()
	<-done
}

// A pipe exercises redirected stdout through an initial run, a change and cancellation.
func TestWatchSeparatesStatusAndPreservesOutput(t *testing.T) {
	dir := writeTree(t, map[string]string{"a_test.star": "def test_a():\n    pass\n"})
	file := filepath.Join(dir, "a_test.star")
	reader, writer := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- RunWithIO(ctx, []string{"--watch", file}, nil, writer, &stderr)
		_ = writer.Close()
	}()
	timeout := time.AfterFunc(30*time.Second, func() { _ = reader.CloseWithError(errors.New("watch rerun timed out")) })
	defer timeout.Stop()
	var output strings.Builder
	runs := 0
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Text()
		output.WriteString(line + "\n")
		if strings.Contains(line, "1 passed") {
			runs++
			if runs == 1 {
				if err := os.WriteFile(file, []byte("def test_a():\n    pass\n# changed\n"), 0o644); err != nil {
					t.Error(err)
					break
				}
			} else {
				break
			}
		}
	}
	cancel()
	go func() { _, _ = io.Copy(io.Discard, reader) }()
	code := <-done
	_ = reader.Close()
	if runs < 2 || code != exitOK {
		t.Fatalf("runs=%d exit=%d scanner=%v stderr=%q", runs, code, scanner.Err(), stderr.String())
	}
	for _, unwanted := range []string{"\x1b[2J", "\x1b[H", "Watch mode active", "File changed:", "Watching for changes"} {
		if strings.Contains(output.String(), unwanted) {
			t.Errorf("stdout contains %q: %q", unwanted, output.String())
		}
	}
	if !strings.Contains(stderr.String(), "Watch mode active") || !strings.Contains(stderr.String(), "File changed:") {
		t.Errorf("missing watch status on stderr: %q", stderr.String())
	}
	if strings.Contains(stderr.String(), "\x1b[2J") || strings.Contains(stderr.String(), "\x1b[H") {
		t.Errorf("stderr clears terminal: %q", stderr.String())
	}
}
