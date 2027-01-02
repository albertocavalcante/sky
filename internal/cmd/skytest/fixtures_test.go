package skytest

import (
	"testing"
)

func TestRun_FixtureBasic(t *testing.T) {
	file := writeTempStarFile(t, "test_fixture.star", `def fixture_sample_data():
    return {"users": ["alice", "bob"], "count": 2}

def test_uses_fixture(sample_data):
    # sample_data should be injected from fixture_sample_data
    assert.eq(sample_data["count"], 2)
    assert.eq(len(sample_data["users"]), 2)
    assert.eq(sample_data["users"][0], "alice")
`)

	mustPassSkytest(t, "-v", file)
}

func TestRun_FixtureFromConftest(t *testing.T) {
	dir := t.TempDir()
	writeStarFile(t, dir, "conftest.star", `def fixture_db_connection():
    return {"host": "localhost", "port": 5432}

def fixture_config():
    return {"debug": True, "env": "test"}
`)
	testFile := writeStarFile(t, dir, "tests/test_db.star", `def test_uses_db(db_connection):
    # db_connection comes from conftest.star in parent directory
    assert.eq(db_connection["host"], "localhost")
    assert.eq(db_connection["port"], 5432)

def test_uses_config(config):
    # config comes from conftest.star
    assert.eq(config["debug"], True)
    assert.eq(config["env"], "test")
`)

	mustPassSkytest(t, "-v", testFile)
}

func TestRun_FixtureDependsOnFixture(t *testing.T) {
	file := writeTempStarFile(t, "test_fixture_deps.star", `def fixture_base_url():
    return "http://localhost:8080"

def fixture_api_client(base_url):
    # api_client depends on base_url fixture
    return {"url": base_url, "headers": {"Content-Type": "application/json"}}

def test_client_uses_url(api_client, base_url):
    # Test receives both fixtures
    assert.eq(api_client["url"], base_url)
    assert.eq(api_client["url"], "http://localhost:8080")
`)

	mustPassSkytest(t, "-v", file)
}

func TestRun_FixtureScopeTest(t *testing.T) {
	// Test-scoped fixtures get fresh instances per test.
	file := writeTempStarFile(t, "test_fixture_scope.star", `def fixture_unique_list():
    # Each call returns a NEW list instance
    return []

def test_first(unique_list):
    # Verify we get an empty list (fixture was called)
    assert.eq(len(unique_list), 0)
    # Can append to it (not frozen since it's returned fresh)
    unique_list.append(1)
    assert.eq(len(unique_list), 1)

def test_second(unique_list):
    # Second test also gets an empty list (fresh call for test scope)
    # This proves we got a new list, not the one modified by test_first
    assert.eq(len(unique_list), 0)
`)

	mustPassSkytest(t, "-v", file)
}

func TestRun_FixtureScopeFile(t *testing.T) {
	// File-scoped fixtures are shared within a file.
	file := writeTempStarFile(t, "test_fixture_file_scope.star", `def fixture_shared_list():
    # This is only called ONCE for file scope, result is cached
    return []

# Configure fixture scope
__fixture_config__ = {
    "shared_list": "file",
}

def test_first(shared_list):
    # Verify we get an empty list
    assert.eq(len(shared_list), 0)
    # Append to it
    shared_list.append(1)
    assert.eq(len(shared_list), 1)

def test_second(shared_list):
    # Second test gets THE SAME list (file scope = cached)
    # It should have the item appended by test_first
    assert.eq(len(shared_list), 1)
    assert.eq(shared_list[0], 1)
`)

	mustPassSkytest(t, "-v", file)
}

func TestRun_FixtureNotFound(t *testing.T) {
	file := writeTempStarFile(t, "test_missing_fixture.star", `def test_uses_missing_fixture(nonexistent_fixture):
    assert.eq(nonexistent_fixture, "something")
`)

	_, stdout, stderr := mustFailSkytest(t, "-v", file)

	requireOutputContains(t, "output", stdout+stderr, "nonexistent_fixture", "not found")
}
