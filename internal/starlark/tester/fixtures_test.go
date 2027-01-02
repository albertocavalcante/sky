package tester

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestTestScopedFixtureSharedWithinTest(t *testing.T) {
	src := `def fixture_db():
    return {}

def fixture_user(db):
    db["user"] = 1
    return db

def test_shared(db, user):
    assert.eq(db.get("user"), 1)
`
	res := runSrc(t, "f.star", src, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("expected pass, got %+v", res.Tests)
	}
}

func TestFixtureCycleReportsError(t *testing.T) {
	src := `def fixture_a(b):
    return 1

def fixture_b(a):
    return 2

def test_x(a):
    pass
`
	res := runSrc(t, "f.star", src, DefaultOptions())
	if len(res.Tests) != 1 || res.Tests[0].Passed || res.Tests[0].Error == nil {
		t.Fatalf("expected failure, got %+v", res.Tests)
	}
	if !strings.Contains(res.Tests[0].Error.Error(), "cycle") {
		t.Errorf("error = %v, want cycle message", res.Tests[0].Error)
	}
}

func TestConftestDirectoryIsIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "conftest.star"), 0o755); err != nil {
		t.Fatal(err)
	}

	res := runSrc(t, filepath.Join(dir, "test.star"), "def test_a(): pass\n", DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("got %+v", res.Tests)
	}
}

func TestFixtureOptionalAndVariadicParameters(t *testing.T) {
	src := `def fixture_value(optional = 7, *args, extra = 8, **kwargs):
    return optional + extra

def test_value(value, other = 9, *args, keyword = 10, **kwargs):
    assert.eq(value, 15)
    assert.eq(other, 9)
    assert.eq(keyword, 10)
`
	res := runSrc(t, "fixture.star", src, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("got %+v", res.Tests)
	}
}

func TestConftestStopsAtProjectMarker(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	sub := filepath.Join(root, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	files := []string{
		filepath.Join(parent, "conftest.star"),
		filepath.Join(root, "conftest.star"),
		filepath.Join(root, "MODULE.bazel"),
	}
	for _, name := range files {
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := New(DefaultOptions()).findConftestFiles(filepath.Join(sub, "test.star"))
	want := []string{filepath.Join(root, "conftest.star")}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("findConftestFiles mismatch (-want +got):\n%s", diff)
	}
}

func TestConftestOutsideWorkingDirectoryRetainsAncestors(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "pkg")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(root, "conftest.star")
	if err := os.WriteFile(conf, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	got := New(DefaultOptions()).findConftestFiles(filepath.Join(sub, "test.star"))
	if !slices.Contains(got, conf) {
		t.Fatalf("missing %s from %v", conf, got)
	}
}

// A test-scoped fixture gives each test a new value, also if a file-scoped one uses it.
func TestTestScopedFixtureInFileScopedOne(t *testing.T) {
	const tmpl = `__fixture_config__ = {"hold": "file"}

def fixture_items():
    return []

def fixture_hold(items):
    return len(items)

def test_1(PARAMS):
    items.append(1)

def test_2(PARAMS):
    assert.eq([items, hold], [[], 0])
`
	for _, params := range []string{"hold, items", "items, hold"} {
		src := strings.ReplaceAll(tmpl, "PARAMS", params)
		res := runSrc(t, "m.star", src, DefaultOptions())
		for _, tr := range res.Tests {
			if !tr.Passed {
				t.Errorf("(%s) %s failed: %v", params, tr.Name, tr.Error)
			}
		}
	}
}

// A fixture that does nothing with mocks runs only for tests that use it, and for the
// first use of a file-scoped fixture that uses it.
func TestFixtureWithoutMocksIsNotRepeated(t *testing.T) {
	src := `__fixture_config__ = {"db": "file", "seed": "file"}

def fixture_db():
    return []

def fixture_row(db):
    db.append("row")

def fixture_seed(row, db):
    return db

def test_1(seed):
    assert.eq(seed, ["row"])

def test_2(seed):
    assert.eq(seed, ["row"])
`
	res := runSrc(t, "m.star", src, DefaultOptions())
	for _, tr := range res.Tests {
		if !tr.Passed {
			t.Errorf("%s failed: %v", tr.Name, tr.Error)
		}
	}
}
