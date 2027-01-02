package skytest

import (
	"testing"
)

func TestRun_MockBasic(t *testing.T) {
	file := writeTempStarFile(t, "test_mock_basic.star", `def test_mock_wrap(mock):
    """Test mock.wrap() creates a wrapper."""
    def original_fn():
        return "original"

    wrapped = mock.wrap(original_fn)
    result = wrapped()

    # Without configuration, should call through to original
    assert.eq(result, "original")
    assert.true(mock.was_called(wrapped))
    assert.eq(mock.call_count(wrapped), 1)
`)

	mustPassSkytest(t, "-v", file)
}

func TestRun_MockThenReturn(t *testing.T) {
	file := writeTempStarFile(t, "test_mock_then_return.star", `def test_mock_then_return(mock):
    """Test mock.when().then_return() configuration."""
    def fetch_data():
        return {"error": "should not be called"}

    wrapped = mock.wrap(fetch_data)
    mock.when(wrapped).then_return({"data": 42})

    result = wrapped()

    assert.eq(result["data"], 42)
    assert.true(mock.was_called(wrapped))
`)

	mustPassSkytest(t, "-v", file)
}

func TestRun_MockCalledWith(t *testing.T) {
	file := writeTempStarFile(t, "test_mock_called_with.star", `def test_mock_called_with(mock):
    """Test mock.when().called_with().then_return() configuration."""
    def api_call(url):
        return {"error": "should not be called"}

    wrapped = mock.wrap(api_call)
    mock.when(wrapped).called_with("/api/users").then_return({"users": ["alice", "bob"]})
    mock.when(wrapped).called_with("/api/posts").then_return({"posts": []})

    users = wrapped("/api/users")
    posts = wrapped("/api/posts")

    assert.eq(users["users"], ["alice", "bob"])
    assert.eq(posts["posts"], [])
    assert.eq(mock.call_count(wrapped), 2)
`)

	mustPassSkytest(t, "-v", file)
}

func TestRun_MockCalls(t *testing.T) {
	file := writeTempStarFile(t, "test_mock_calls.star", `def test_mock_calls(mock):
    """Test mock.calls() returns call history."""
    def process(value):
        return value * 2

    wrapped = mock.wrap(process)

    wrapped(1)
    wrapped(2)
    wrapped(3)

    calls = mock.calls(wrapped)
    assert.eq(len(calls), 3)
    assert.eq(calls[0]["args"], (1,))
    assert.eq(calls[1]["args"], (2,))
    assert.eq(calls[2]["args"], (3,))
`)

	mustPassSkytest(t, "-v", file)
}

func TestRun_MockIsolation(t *testing.T) {
	file := writeTempStarFile(t, "test_mock_isolation.star", `# Test that mocks are isolated between tests

def test_first(mock):
    """First test configures a mock."""
    def fn():
        return "original"

    wrapped = mock.wrap(fn)
    mock.when(wrapped).then_return("mocked")

    # Should use mocked value
    assert.eq(wrapped(), "mocked")
    assert.eq(mock.call_count(wrapped), 1)

def test_second(mock):
    """Second test should have fresh mock state."""
    def fn():
        return "original"

    wrapped = mock.wrap(fn)

    # Should call through to original (no configuration from first test)
    assert.eq(wrapped(), "original")
    assert.eq(mock.call_count(wrapped), 1)
`)

	mustPassSkytest(t, "-v", file)
}

func TestRun_MockWithFixture(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "conftest.star", `def fixture_api_client(mock):
    """Fixture that provides a mocked API client."""
    def _fetch(url):
        return {"error": "real API not available"}

    wrapped = mock.wrap(_fetch)
    return wrapped
`)
	testFile := writeStarFile(t, dir, "test_mock_fixture.star", `def test_with_mocked_fixture(api_client, mock):
    """Test using a fixture that wraps a mock."""
    # Configure the mock
    mock.when(api_client).called_with("/users").then_return({"users": ["test_user"]})

    # Use the fixture
    result = api_client("/users")

    assert.eq(result["users"], ["test_user"])
    assert.true(mock.was_called(api_client))
`)

	mustPassSkytest(t, "-v", testFile)
}
