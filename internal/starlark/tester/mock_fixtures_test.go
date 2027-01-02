package tester

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.starlark.net/starlark"
)

func checkMockTests(t *testing.T, filter string, want int, src string) {
	t.Helper()
	opts := DefaultOptions()
	opts.Filter = filter
	res := runSrc(t, "m.star", src, opts)
	if len(res.Tests) != want {
		t.Fatalf("filter %q: ran %d tests, want %d", filter, len(res.Tests), want)
	}
	for _, tr := range res.Tests {
		if !tr.Passed {
			t.Errorf("filter %q: %s failed: %v", filter, tr.Name, tr.Error)
		}
	}
}

func TestMockFileScopedFixtureSurvivesReset(t *testing.T) {
	src := `__fixture_config__ = {"wrapped": "file"}

def fixture_wrapped(mock):
    return mock.wrap(len)

def test_a(wrapped, mock):
    wrapped([1])
    assert.eq(mock.call_count(wrapped), 1)

def test_b(wrapped, mock):
    wrapped([1])
    assert.eq(mock.call_count(wrapped), 1)
`
	res := runSrc(t, "m.star", src, DefaultOptions())
	for _, tr := range res.Tests {
		if !tr.Passed {
			t.Errorf("%s failed: %v", tr.Name, tr.Error)
		}
	}
}

func TestMockFileScopedFixtureKeepsNestedFunction(t *testing.T) {
	const fixtures = `
def fixture_store(mock):
    def fetch(url):
        return "net"
    m = mock.wrap(fetch)
    mock.when(m).then_return("fake")
    return struct(fetch = m)

def fixture_api(store):
    return struct(get = lambda u: store.fetch(u), fetch = store.fetch)

__fixture_config__ = {"api": "file"}
`
	const first = `
def test_first(api, mock):
    assert.eq(api.get("a"), "fake")
    mock.when(api.fetch).then_return("changed")
`
	const second = `
def test_second(api, mock):
    assert.eq(api.get("b"), "fake")
`
	const both = `
def test_second(api, store):
    assert.eq(api.get("b"), "fake")
    assert.eq(store.fetch("b"), "fake")
`
	const bothReverse = `
def test_second(store, api):
    assert.eq(store.fetch("b"), "fake")
    assert.eq(api.get("b"), "fake")
`
	secondFirst := fixtures +
		strings.ReplaceAll(second, "test_second", "test_a") +
		strings.ReplaceAll(first, "test_first", "test_b")

	cases := []struct {
		name   string
		source string
		filter string
		count  int
	}{
		{
			name:   "first then second",
			source: fixtures + first + second,
			count:  2,
		},
		{
			name:   "second then first",
			source: secondFirst,
			count:  2,
		},
		{
			name:   "second alone",
			source: fixtures + first + second,
			filter: "test_second",
			count:  1,
		},
		{
			name:   "both fixtures",
			source: fixtures + first + both,
			count:  2,
		},
		{
			name:   "dependency before retained fixture",
			source: fixtures + first + bothReverse,
			count:  2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkMockTests(t, tc.filter, tc.count, tc.source)
		})
	}
}

func TestMockNestedFixtureResetIsReplayed(t *testing.T) {
	checkMockTests(t, "", 2, `
def fixture_store(mock):
    def fetch(url):
        return "net"
    m = mock.wrap(fetch)
    mock.when(m).then_return("old")
    mock.reset()
    mock.when(m).called_with("b").then_return("fake")
    return m

def fixture_api(store):
    return store

__fixture_config__ = {"api": "file"}

def test_first(api):
    assert.eq([api("a"), api("b")], ["net", "fake"])

def test_second(api):
    assert.eq([api("a"), api("b")], ["net", "fake"])
`)
}

func TestMockNestedFixtureSharedByFileFixtures(t *testing.T) {
	checkMockTests(t, "", 2, `
def fixture_store(mock):
    def fetch(url):
        return "net"
    m = mock.wrap(fetch)
    mock.when(m).then_return("fake")
    m("setup")
    return m

def fixture_one(store):
    return store

def fixture_two(store):
    return store

__fixture_config__ = {"one": "file", "two": "file"}

def test_first(one, two, mock):
    assert.eq(mock.call_count(one), 1)
    assert.eq(mock.call_count(two), 1)

def test_second(one, two, mock):
    assert.eq(mock.call_count(one), 1)
    assert.eq(mock.call_count(two), 1)
`)
}

func TestMockRetainedFixtureRespectsLaterReset(t *testing.T) {
	const src = `
def fixture_store(mock):
    def fetch(url):
        return "net"
    m = mock.wrap(fetch)
    mock.when(m).then_return("fake")
    m("setup")
    return m

def fixture_api(store):
    return store

def fixture_clear(mock):
    mock.reset()

__fixture_config__ = {"api": "file"}

def test_a(api, mock):
    assert.eq(mock.call_count(api), 1)
    assert.eq(api("a"), "fake")

def test_b(store, clear, api, mock):
    assert.eq(mock.call_count(store), 0)
    assert.eq(mock.call_count(api), 0)
    assert.eq(store("b"), "net")
    assert.eq(api("b"), "net")
`
	checkMockTests(t, "", 2, src)
	checkMockTests(t, "test_b", 1, src)
}

func TestMockRetainedNestedDependencyDoesNotReplayReset(t *testing.T) {
	const src = `
def fixture_store(mock):
    def fetch():
        return "net"
    m = mock.wrap(fetch)
    mock.when(m).then_return("fake")
    return m

def fixture_clear(mock):
    mock.reset()

def fixture_mid(store, clear):
    return store

def fixture_api(mid):
    return mid

__fixture_config__ = {"api": "file", "clear": "file"}

def test_a(api):
    assert.eq(api(), "net")

def test_b(clear, api, store):
    assert.eq(api(), "fake")
    assert.eq(store(), "fake")
`
	checkMockTests(t, "", 2, src)
	checkMockTests(t, "test_b", 1, src)
}

func TestMockFailedFileFixtureDoesNotRetainDependencies(t *testing.T) {
	manager := NewMockManager()
	for range 10 {
		finishOuter := manager.startFixture("bad", true)
		finishInner := manager.startFixture("store", false)
		fn := starlark.NewBuiltin("fetch", func(
			*starlark.Thread,
			*starlark.Builtin,
			starlark.Tuple,
			[]starlark.Tuple,
		) (starlark.Value, error) {
			return starlark.None, nil
		})
		if _, err := manager.Wrap(fn); err != nil {
			t.Fatal(err)
		}
		finishInner(true)
		finishOuter(false)
		manager.Reset()
	}

	if got := len(manager.retained["store"]); got != 0 {
		t.Errorf("retained %d runs from failed fixtures, want none", got)
	}
	if got := len(manager.shared); got != 0 {
		t.Errorf("retained %d mocks from failed fixtures, want none", got)
	}
}

func TestMockRetainedAndTestScopedFixturesShareOnlyFirstRun(t *testing.T) {
	checkMockTests(t, "", 2, `
def fixture_store(mock):
    def fetch(url):
        return "net"
    m = mock.wrap(fetch)
    mock.when(m).then_return("fake")
    return m

def fixture_api(store):
    return store

__fixture_config__ = {"api": "file"}

def test_a(api, store, mock):
    mock.when(store).then_return("shared")
    assert.eq(api("a"), "shared")

def test_b(api, store, mock):
    assert.eq(api("b"), "fake")
    assert.eq(store("b"), "fake")
    mock.when(store).then_return("fresh")
    assert.eq(api("b"), "fake")
    mock.when(api).then_return("retained")
    assert.eq(store("b"), "fresh")
`)
}

// Each test starts with the return values that a file-scoped fixture set, in any order of
// the tests, and without what another test changed.
func TestMockFileScopedFixtureKeepsReturns(t *testing.T) {
	const src = `
def fetch(url):
    return "real"

def parse(url):
    return "real"

__fixture_config__ = {"fake": "file", "other": "file"}

def fixture_fake(mock):
    f = mock.wrap(fetch)
    mock.when(f).then_return("stub")
    mock.when(f).called_with("/a").then_return("a")
    return f

def fixture_other(fake, mock):
    mock.when(fake).called_with("/b").then_return("b")
    return mock.wrap(parse)

def check(fake, other, mock):
    assert.eq([fake("/x"), fake("/a"), fake("/b")], ["stub", "a", "b"])
    assert.eq(other("/x"), "real")
    assert.eq(mock.call_count(fake), 3)
    assert.eq(mock.wrap(fetch)("/x"), "stub")

def test_1(fake, other, mock):
    check(fake, other, mock)
    mock.when(fake).then_return("changed")
    mock.when(fake).called_with("/a").then_return("changed")
    mock.when(other).then_return("changed")
    assert.eq([fake("/x"), fake("/a"), other("/x")], ["changed"] * 3)

def test_2(fake, other, mock):
    check(fake, other, mock)
    mock.reset()
    assert.eq([fake("/x"), fake("/a")], ["real", "real"])
    mock.when(fake).then_return("changed")

def test_3(fake, other, mock):
    check(fake, other, mock)

def test_4(mock):
    # Without the fixtures, a mock is new, as it is when this test runs alone.
    assert.eq(mock.wrap(fetch)("/x"), "real")
    local = mock.wrap(parse)
    mock.when(local).then_return("changed")

def test_5(fake, other, mock):
    check(fake, other, mock)
`
	res := runSrc(t, "m.star", src, DefaultOptions())
	if len(res.Tests) != 5 {
		t.Errorf("ran %d tests, want 5", len(res.Tests))
	}
	for _, tr := range res.Tests {
		if !tr.Passed {
			t.Errorf("%s failed: %v", tr.Name, tr.Error)
		}
	}
}

// Fixtures can use mocks in any way: a test must do the same alone as after other tests.
func TestMockFixturesDoNotDependOnTestOrder(t *testing.T) {
	const fixtures = `
def fetch(url):
    return "real"

__fixture_config__ = {n: "file" for n in ["fake", "other", "clears", "conf", "calls", "fails", "hold", "conf_set"]}

def fixture_fake(mock):
    f = mock.wrap(fetch)
    mock.when(f).then_return("stub")
    return f

def fixture_other(fake, mock):
    mock.when(fake).then_return("other")
    return fake

def fixture_clears(mock):
    mock.reset()

def fixture_clean(mock):
    mock.reset()

def fixture_spy(mock):
    return mock.wrap(fetch)

def fixture_conf(spy, mock):
    mock.when(spy).then_return("conf")

def fixture_set(mock):
    f = mock.wrap(fetch)
    mock.when(f).then_return("set")
    f("setup")
    return f

def fixture_conf_set(set, mock):
    mock.when(set).then_return("conf_set")
    return set

def fixture_hold(spy):
    return spy

def fixture_calls(fake):
    return fake("setup")

def fixture_fails(fake, mock):
    mock.when(fake).then_return("partial")
    fail("no")
`
	params := []string{
		"fake", "other", "clears", "fake, clears", "clears, fake", "clean, fake", "fake, clean",
		"spy, fake", "fake, spy", "spy, conf", "conf", "conf, spy", "fake, other", "other, fake",
		"hold", "spy, hold", "hold, spy", "set", "conf_set", "set, conf_set", "conf_set, set",
		"hold, set", "conf_set, spy, hold", "calls, fake", "fake, calls", "other, calls", "fails",
		"conf, clean, other", "",
	}

	tests := make([]string, 0, len(params))
	for i, p := range params {
		values := "[" + p + "]"
		if p != "" {
			p += ", "
		}
		testSrc := fmt.Sprintf(`
def test_%02d(%smock):
    values = [v("value") for v in %s if type(v) == "mock"]
    f = mock.wrap(fetch)
    fail(values, f("x"), mock.call_count(f), [c["args"] for c in mock.calls(f)])
`, i, p, values)
		tests = append(tests, testSrc)
	}

	runOrder := func(order []string) map[string]string {
		t.Helper()
		got := map[string]string{}
		src := fixtures + strings.Join(order, "")
		for _, tr := range runSrc(t, "m.star", src, DefaultOptions()).Tests {
			got[tr.Name] = fmt.Sprint(tr.Error)
		}
		return got
	}

	alone := map[string]string{}
	for _, test := range tests {
		maps.Copy(alone, runOrder([]string{test}))
	}
	if len(alone) != len(params) {
		t.Fatalf("ran %d tests, want %d", len(alone), len(params))
	}

	random := rand.New(rand.NewPCG(1, 2))
	for range 30 {
		// Tests run in the order of their names or of the file, so change both.
		order := random.Perm(len(tests))
		src := make([]string, 0, len(order))
		want := make(map[string]string, len(order))
		for i, j := range order {
			oldName := fmt.Sprintf("test_%02d", j)
			newName := fmt.Sprintf("test_%02d", i)
			src = append(src, strings.Replace(tests[j], oldName, newName, 1))
			want[newName] = alone[oldName]
		}
		if diff := cmp.Diff(want, runOrder(src)); diff != "" {
			t.Errorf("order %v mismatch (-alone +ordered):\n%s", order, diff)
		}
	}
}

// A mock.reset in a file-scoped fixture also clears what is kept for later tests.
func TestMockResetInFileScopedFixture(t *testing.T) {
	src := `def fetch(url):
    return "real"

__fixture_config__ = {"fake": "file"}

def fixture_fake(mock):
    f = mock.wrap(fetch)
    mock.when(f).then_return("old")
    mock.reset()
    mock.when(f).called_with("/a").then_return("a")
    return f

def test_1(fake):
    assert.eq([fake("/x"), fake("/a")], ["real", "a"])

def test_2(fake):
    assert.eq([fake("/x"), fake("/a")], ["real", "a"])
`
	res := runSrc(t, "m.star", src, DefaultOptions())
	for _, tr := range res.Tests {
		if !tr.Passed {
			t.Errorf("%s failed: %v", tr.Name, tr.Error)
		}
	}
}
