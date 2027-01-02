package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Shared fixtures and assertion helpers.

// writeTestFile writes content to path with 0644 permissions.
// Also used by sibling test files in package plugins.
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeTempFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	writeTestFile(t, path, content)
	return path
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(filepath.Join(t.TempDir(), "root"))
}

func newEnsuredStore(t *testing.T) *Store {
	t.Helper()
	s := newTestStore(t)
	if err := s.Ensure(); err != nil {
		t.Fatal(err)
	}
	return s
}

func sha256Hex(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// marketplaceJSON serializes a marketplace index; raw string interpolation
// breaks on Windows paths, whose backslashes are invalid JSON escapes.
func marketplaceJSON(t *testing.T, entries ...MarketplacePlugin) string {
	t.Helper()
	data, err := json.Marshal(MarketplaceIndex{Plugins: entries})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func upsertMarketplace(t *testing.T, s *Store, name, url string) {
	t.Helper()
	if err := s.UpsertMarketplace(Marketplace{Name: name, URL: url}); err != nil {
		t.Fatal(err)
	}
}

func registerLocalMarketplace(t *testing.T, s *Store, name string, entries ...MarketplacePlugin) string {
	t.Helper()
	idx := writeTempFile(t, t.TempDir(), name+".json", marketplaceJSON(t, entries...))
	upsertMarketplace(t, s, name, idx)
	return idx
}

// makeDirReadOnly makes dir read-only and registers cleanup to restore write
// permissions. It returns false when directory mode bits do not block writes
// (Windows or running as root).
func makeDirReadOnly(t *testing.T, dir string) bool {
	t.Helper()
	if runtime.GOOS == "windows" {
		return false
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	probe, err := os.CreateTemp(dir, "probe-")
	if err == nil {
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		return false
	}
	return true
}

func requireReadOnlyDir(t *testing.T, dir string) {
	t.Helper()
	if !makeDirReadOnly(t, dir) {
		t.Skip("read-only directory permissions are not enforced (Windows or root)")
	}
}

func assertPluginsDirCount(t *testing.T, s *Store, want int) {
	t.Helper()
	entries, err := os.ReadDir(s.PluginsDir())
	if err != nil {
		t.Fatalf("read plugins dir: %v", err)
	}
	if len(entries) != want {
		t.Fatalf("plugins dir has %d entries, want %d: %v", len(entries), want, entries)
	}
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s content = %q, want %q", path, got, want)
	}
}

// runWithTimeout runs fn in a goroutine and fails the test if it does not
// complete within timeout.
func runWithTimeout(t *testing.T, timeout time.Duration, timeoutMsg string, fn func() error) error {
	t.Helper()

	done := make(chan error, 1)
	go func() {
		done <- fn()
	}()

	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		t.Fatal(timeoutMsg)
		return nil
	}
}

// startPathWatcher polls path in a background goroutine until the returned
// stop function is called, counting every poll for which isMissing returns true.
func startPathWatcher(t *testing.T, path string, isMissing func(error) bool) func() int64 {
	t.Helper()

	var missing atomic.Int64
	stopCh := make(chan struct{})
	started := make(chan struct{})
	var wg sync.WaitGroup
	var once sync.Once

	stop := func() int64 {
		once.Do(func() {
			close(stopCh)
			wg.Wait()
		})
		return missing.Load()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		close(started)
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			if _, err := os.Stat(path); isMissing(err) {
				missing.Add(1)
			}
		}
	}()

	<-started
	t.Cleanup(func() { _ = stop() })
	return stop
}

// reinstallOverSymlink points the plugin path at target (a symlink) and
// reinstalls over it with a deadline so a regression cannot hang the suite.
func reinstallOverSymlink(t *testing.T, target string) (*Store, string, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	v1 := writeTempFile(t, t.TempDir(), "v1", "new")
	s := newEnsuredStore(t)

	dest := s.PluginPath("foo", TypeExecutable)
	if err := os.Symlink(target, dest); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	err := runWithTimeout(
		t,
		10*time.Second,
		"reinstall over a symlink did not finish (unbounded backup copy?)",
		func() error {
			_, err := s.InstallFromPath(t.Context(), "foo", v1, "1", TypeExecutable)
			return err
		},
	)
	return s, dest, err
}

func checkReplacedSymlink(t *testing.T, s *Store, dest string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("reinstall over symlink: %v", err)
	}

	info, lerr := os.Lstat(dest)
	if lerr != nil || !info.Mode().IsRegular() {
		t.Fatalf("dest should be the new regular file: %v, %v", info, lerr)
	}

	assertFileContent(t, dest, "new")
	assertPluginsDirCount(t, s, 1)
}

// Marketplace hardening tests.

func TestInstallFromMarketplace_BackslashPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("backslash is a path separator")
	}

	bin := writeTempFile(t, t.TempDir(), `we\ird`, "x")
	s := newTestStore(t)
	registerLocalMarketplace(t, s, "m", MarketplacePlugin{
		Name:   "foo",
		URL:    bin,
		SHA256: sha256Hex("x"),
	})

	if _, err := s.InstallFromMarketplace(t.Context(), "foo", "m"); err != nil {
		t.Fatal(err)
	}
}

func TestInstallFromMarketplace_RequiresChecksum(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)
	registerLocalMarketplace(t, s, "m", MarketplacePlugin{Name: "foo", URL: bin})

	_, err := s.InstallFromMarketplace(t.Context(), "foo", "m")
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("want checksum error, got %v", err)
	}

	// Direct installs stay optional.
	if _, err := s.InstallFromURL(t.Context(), "foo", bin, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
}

func TestInstallFromMarketplace_SourcePersisted(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)
	registerLocalMarketplace(t, s, "m", MarketplacePlugin{
		Name:   "foo",
		URL:    bin,
		SHA256: sha256Hex("x"),
	})

	p, err := s.InstallFromMarketplace(t.Context(), "foo", "m")
	if err != nil {
		t.Fatal(err)
	}

	got, _ := s.FindPlugin("foo")
	if got == nil || got.Source != p.Source || !strings.HasPrefix(got.Source, "m (") {
		t.Fatalf("source not persisted: %+v", got)
	}
}

func TestMarketplace_InvalidTypeRejected(t *testing.T) {
	s := newTestStore(t)
	registerLocalMarketplace(t, s, "m", MarketplacePlugin{
		Name: "foo",
		URL:  "u",
		Type: "bogus",
	})

	if _, _, err := s.ResolveMarketplacePlugin(t.Context(), "foo", "m"); err == nil {
		t.Fatal("expected invalid type error")
	}
}

func TestMarketplace_ReportsFetchErrorsBeforeFallback(t *testing.T) {
	dir := t.TempDir()
	missingIdx := filepath.Join(dir, "missing.json")
	goodJSON := marketplaceJSON(t, MarketplacePlugin{Name: "foo", URL: "u"})
	goodIdx := writeTempFile(t, dir, "good.json", goodJSON)

	s := newTestStore(t)
	upsertMarketplace(t, s, "bad", missingIdx)
	upsertMarketplace(t, s, "good", goodIdx)

	ctx := t.Context()

	res, err := s.SearchMarketplaces(ctx, "foo", "")
	if err == nil || len(res) != 1 || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("search: %v %v", res, err)
	}

	if _, _, err := s.ResolveMarketplacePlugin(ctx, "foo", ""); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("unnamed resolve: %v", err)
	}

	if _, _, err := s.ResolveMarketplacePlugin(ctx, "foo", "good"); err != nil {
		t.Fatalf("named resolve: %v", err)
	}

	_, _, err = s.ResolveMarketplacePlugin(ctx, "nope", "")
	if err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Fatalf("want error mentioning fetch failure, got %v", err)
	}
}

func TestInstallFromMarketplace_RemoteRejectsLocalPaths(t *testing.T) {
	const (
		secretContent = "top-secret-local-file"
		remoteContent = "remote-plugin-binary"
	)

	secret := writeTempFile(t, t.TempDir(), "secret.txt", secretContent)
	secretHex := sha256Hex(secretContent)
	remoteHex := sha256Hex(remoteContent)
	zeroSum := strings.Repeat("0", 64)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			index := marketplaceJSON(
				t,
				MarketplacePlugin{
					Name:   "abs-local",
					URL:    secret,
					SHA256: zeroSum,
				},
				MarketplacePlugin{
					Name:   "file-scheme",
					URL:    "file://" + secret,
					SHA256: zeroSum,
				},
				MarketplacePlugin{
					Name:   "rel-local",
					URL:    "relative/path",
					SHA256: zeroSum,
				},
				MarketplacePlugin{
					Name:   "good-http",
					URL:    srvURL + "/bin",
					SHA256: remoteHex,
				},
			)
			_, _ = w.Write([]byte(index))
		case "/bin":
			_, _ = w.Write([]byte(remoteContent))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	srvURL = srv.URL

	s := newTestStore(t)
	upsertMarketplace(t, s, "remote", srv.URL+"/index.json")

	ctx := t.Context()
	for _, name := range []string{"abs-local", "file-scheme", "rel-local"} {
		t.Run(name, func(t *testing.T) {
			_, err := s.InstallFromMarketplace(ctx, name, "remote")
			if err == nil {
				t.Fatalf("remote marketplace plugin %q with local path must be rejected", name)
			}
			if strings.Contains(err.Error(), secretHex) {
				t.Fatalf("error leaked local file sha256: %v", err)
			}
		})
	}

	if _, err := s.InstallFromMarketplace(ctx, "good-http", "remote"); err != nil {
		t.Fatalf("remote marketplace plugin with http URL should succeed: %v", err)
	}
}

func TestFetchMarketplaceIndex_ExceedsLimit(t *testing.T) {
	// Serve a valid JSON index larger than 10 MiB to verify bounding.
	const payloadSize = 11 << 20
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[`))
		chunk := []byte(strings.Repeat(" ", 64*1024))
		for written := 0; written < payloadSize; written += len(chunk) {
			_, _ = w.Write(chunk)
		}
		_, _ = w.Write([]byte(`]}`))
	}))
	t.Cleanup(srv.Close)

	_, err := fetchMarketplaceIndex(t.Context(), Marketplace{Name: "huge", URL: srv.URL})
	if err == nil {
		t.Fatal("expected error for oversized marketplace index")
	}
}

// Size, type, and source validation tests.

func TestCopyLimited(t *testing.T) {
	var sink strings.Builder
	if err := copyLimited(&sink, strings.NewReader("12345"), 5); err != nil {
		t.Fatalf("at limit: %v", err)
	}
	if err := copyLimited(&sink, strings.NewReader("123456"), 5); err == nil {
		t.Fatal("expected size error")
	}
}

func TestInstall_TooLarge(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "123456")
	s := newTestStore(t)

	_, err := s.installFromURL(t.Context(), "foo", bin, "", "", "", "", installOptions{limit: 5})
	if err == nil {
		t.Fatal("expected size error")
	}
	assertPluginsDirCount(t, s, 0)
}

func TestInstallFromPath_TooLarge(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "123456")
	s := newTestStore(t)

	if _, err := s.installFromPath(t.Context(), "foo", bin, "1.0", TypeExecutable, 5); err == nil {
		t.Fatal("expected size error from installFromPath")
	}
	assertPluginsDirCount(t, s, 0)
}

func TestInstall_InvalidType(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)

	if _, err := s.InstallFromURL(t.Context(), "foo", bin, "", "", "", "bogus"); err == nil {
		t.Fatal("expected invalid type error")
	}
}

func TestInstallFromPath_InvalidTypeRejected(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)

	if _, err := s.InstallFromPath(t.Context(), "foo", bin, "1.0", "bogus"); err == nil {
		t.Fatal("expected invalid plugin type error from InstallFromPath")
	}
}

func TestInstall_RejectsNonRegularDevice(t *testing.T) {
	if info, err := os.Stat("/dev/null"); err != nil || info.Mode().IsRegular() {
		t.Skip("/dev/null is not an available non-regular device")
	}

	s := newTestStore(t)
	if _, err := s.InstallFromPath(t.Context(), "foo", "/dev/null", "1.0", TypeExecutable); err == nil {
		t.Fatal("InstallFromPath must reject non-regular file /dev/null")
	}
	if _, err := s.InstallFromURL(t.Context(), "foo", "file:///dev/null", "", "1.0", "", TypeExecutable); err == nil {
		t.Fatal("InstallFromURL must reject non-regular file /dev/null")
	}
}

func TestLocalFileURLsDecodeSpaces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sp ace")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	binary := writeTempFile(t, dir, "tool", "binary")
	indexJSON := marketplaceJSON(t, MarketplacePlugin{Name: "tool", URL: "unused"})
	index := writeTempFile(t, dir, "my index.json", indexJSON)
	fileURL := func(path string) string {
		path = filepath.ToSlash(path)
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		return "file://" + strings.ReplaceAll(path, " ", "%20")
	}

	store := NewStore(t.TempDir())
	plugin, err := store.InstallFromURL(t.Context(), "tool", fileURL(binary), "", "", "", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, plugin.Path, "binary")

	upsertMarketplace(t, store, "local", fileURL(index))
	results, err := store.SearchMarketplaces(t.Context(), "tool", "local")
	if err != nil || len(results) != 1 {
		t.Fatalf("results=%v err=%v", results, err)
	}
}

func TestLocalPathRejectsAmbiguousFileURLs(t *testing.T) {
	ambiguous := []string{
		"file://server/share/plugin",
		"file://user@localhost/tmp/plugin",
		"file:///tmp/plugin?x=1",
		"file:///tmp/plugin#fragment",
		"file:///tmp/plugin%zz",
	}
	for _, source := range ambiguous {
		if got, err := localPath(source); err == nil {
			t.Errorf("localPath(%q) = %q, want error", source, got)
		}
	}

	if got, err := localPath("native%20name"); err != nil || got != "native%20name" {
		t.Fatalf("native path = %q, err = %v", got, err)
	}
}

// HTTP download resilience tests.

func TestInstallFromURL_StalledBodyTimesOut(t *testing.T) {
	old := downloadIdleTimeout
	downloadIdleTimeout = 200 * time.Millisecond
	t.Cleanup(func() { downloadIdleTimeout = old })

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	// Register srv.Close before close(release) so LIFO cleanup unblocks active
	// handlers before shutting the test server down.
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	s := newTestStore(t)
	err := runWithTimeout(
		t,
		10*time.Second,
		"download hung on a stalled body",
		func() error {
			_, err := s.InstallFromURL(t.Context(), "foo", srv.URL, "", "", "", "")
			return err
		},
	)
	if err == nil {
		t.Fatal("expected error for stalled download")
	}
}

func TestInstallFromURL_ReusesConnections(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	s := newTestStore(t)
	for range 3 {
		if _, err := s.InstallFromURL(t.Context(), "foo", srv.URL, "", "", "", ""); err != nil {
			t.Fatal(err)
		}
	}

	if n := conns.Load(); n != 1 {
		t.Fatalf("want 1 reused connection, got %d", n)
	}
}

// Catalog metadata and path normalization tests.

func TestUpdatePluginMetadata_SkipsReinstalledPlugin(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)

	old, err := s.InstallFromPath(t.Context(), "foo", bin, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}

	// A concurrent reinstall replaces the entry after it was inspected.
	time.Sleep(2 * time.Millisecond)
	if _, err := s.InstallFromPath(t.Context(), "foo", bin, "2", TypeWasm); err != nil {
		t.Fatal(err)
	}

	ok, err := s.UpdatePluginMetadata("foo", old.InstalledAt, "9", "stale")
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("stale metadata update must be skipped")
	}

	got, _ := s.FindPlugin("foo")
	if got == nil || got.Type != TypeWasm || got.Version != "2" {
		t.Fatalf("entry clobbered: %+v", got)
	}
}

func TestUpdatePluginMetadata_DoesNotMutateEarlierResult(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)

	p, err := s.InstallFromPath(t.Context(), "foo", bin, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}

	before, err := s.LoadPlugins()
	if err != nil {
		t.Fatal(err)
	}

	if ok, err := s.UpdatePluginMetadata("foo", p.InstalledAt, "2", "new"); err != nil || !ok {
		t.Fatalf("update: %v, %v", ok, err)
	}
	if before[0].Version != "1" || before[0].Description != "" {
		t.Fatalf("earlier LoadPlugins result was mutated: %+v", before[0])
	}

	after, _ := s.LoadPlugins()
	if after[0].Version != "2" {
		t.Fatalf("update not visible: %+v", after[0])
	}

	// A failed save must not leave the change in the cache.
	if !makeDirReadOnly(t, s.Root) {
		return
	}
	if _, err := s.UpdatePluginMetadata("foo", p.InstalledAt, "3", "lost"); err == nil {
		t.Fatal("update should fail when the catalog cannot be written")
	}

	got, _ := s.FindPlugin("foo")
	if got == nil || got.Version != "2" || got.Description != "new" {
		t.Fatalf("failed update leaked into cache: %+v", got)
	}
}

func TestStore_RelativeRootPersistsAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG_DIR", "rel-root")

	bin := writeTempFile(t, dir, "bin", "x")
	s, err := DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(s.Root) {
		t.Fatalf("store root not absolute: %q", s.Root)
	}

	p, err := s.InstallFromPath(t.Context(), "foo", bin, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(p.Path) {
		t.Fatalf("persisted path not absolute: %q", p.Path)
	}

	data, err := os.ReadFile(s.PluginsFile())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"path": "rel-root`) {
		t.Fatalf("catalog holds a relative path: %s", data)
	}
}

func TestStore_StaleRelativePathResolvesInStore(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(filepath.Join(dir, "root"))
	if err := s.Ensure(); err != nil {
		t.Fatal(err)
	}

	// An older version persisted a path relative to the working directory.
	rel := filepath.Join("root", "plugins", "foo")
	legacyEntry := Plugin{
		Name: "foo",
		Path: rel,
		Type: TypeExecutable,
	}
	data, err := json.Marshal([]Plugin{legacyEntry})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, s.PluginsFile(), string(data))

	// A lookalike in the working directory must not be picked.
	other := filepath.Join(dir, "cwd")
	if err := os.MkdirAll(filepath.Join(other, "root", "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(other)

	p, err := s.FindPlugin("foo")
	if runtime.GOOS == "windows" {
		// Migration must reject the missing managed legacy file, rather than
		// selecting the lookalike in the working directory or another .exe.
		if p != nil || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("find: %v, %v", p, err)
		}
		return
	}
	if err != nil || p == nil {
		t.Fatalf("find: %v, %v", p, err)
	}
	if want := s.PluginPath("foo", TypeExecutable); p.Path != want {
		t.Fatalf("path = %q, want %q", p.Path, want)
	}
}

// Ownership, cleanup, and abandoned file sweeping tests.

func TestInstall_TypeChangeRemovesOldBinary(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)
	ctx := t.Context()

	if _, err := s.InstallFromURL(ctx, "foo", bin, "", "", "", TypeExecutable); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallFromURL(ctx, "foo", bin, "", "", "", TypeWasm); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(s.PluginPath("foo", TypeExecutable)); !os.IsNotExist(err) {
		t.Fatalf("old binary should be removed, stat err=%v", err)
	}
	if _, err := os.Stat(s.PluginPath("foo", TypeWasm)); err != nil {
		t.Fatal(err)
	}
}

func TestInstallFromPath_RemovesPreviousBinaryOfOtherType(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)
	ctx := t.Context()

	if _, err := s.InstallFromPath(ctx, "foo", bin, "", TypeExecutable); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallFromPath(ctx, "foo", bin, "", TypeWasm); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(s.PluginPath("foo", TypeExecutable)); !os.IsNotExist(err) {
		t.Fatalf("previous binary should be removed, stat err=%v", err)
	}

	entries, err := os.ReadDir(s.PluginsDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "-tmp-") {
			t.Fatalf("leftover temp %s", e.Name())
		}
	}
}

func TestInstall_CleanupDoesNotDeleteOtherStore(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	a := newTestStore(t)
	if _, err := a.InstallFromURL(t.Context(), "foo", bin, "", "", "", TypeExecutable); err != nil {
		t.Fatal(err)
	}

	// Copy A's catalog into B, so it records A's binary path.
	b := newEnsuredStore(t)
	data, err := os.ReadFile(a.PluginsFile())
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, b.PluginsFile(), string(data))

	if _, err := b.InstallFromURL(t.Context(), "foo", bin, "", "", "", TypeWasm); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.PluginPath("foo", TypeExecutable)); err != nil {
		t.Fatalf("store A binary deleted by store B install: %v", err)
	}
}

func TestInstall_PathAliasKeepsDest(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	bin := writeTempFile(t, dir, "bin", "x")

	rel := NewStore("root")
	if _, err := rel.InstallFromURL(t.Context(), "foo", bin, "", "", "", ""); err != nil {
		t.Fatal(err)
	}

	abs := NewStore(filepath.Join(dir, "root"))
	p, err := abs.InstallFromURL(t.Context(), "foo", bin, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.Path); err != nil {
		t.Fatalf("freshly installed binary removed: %v", err)
	}
}

func TestInstall_CleanupDoesNotDeleteSymlinkOutsideStore(t *testing.T) {
	dir := t.TempDir()
	bin := writeTempFile(t, dir, "bin", "x")
	s := newTestStore(t)

	p, err := s.InstallFromURL(t.Context(), "foo", bin, "", "", "", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}

	// Catalog now points at a symlink outside the store that targets the binary.
	link := filepath.Join(dir, "outside-link")
	if err := os.Symlink(p.Path, link); err != nil {
		t.Skip("symlinks unsupported")
	}

	data, err := os.ReadFile(s.PluginsFile())
	if err != nil {
		t.Fatal(err)
	}
	rewritten := strings.ReplaceAll(string(data), filepath.ToSlash(p.Path), filepath.ToSlash(link))
	writeTestFile(t, s.PluginsFile(), rewritten)

	if _, err := s.InstallFromURL(t.Context(), "foo", bin, "", "", "", TypeWasm); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("symlink outside store deleted: %v", err)
	}
}

func TestOwnsBinary_CaseInsensitiveFilesystem(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(filepath.Join(dir, "root"))
	if err := s.Ensure(); err != nil {
		t.Fatal(err)
	}

	other := filepath.Join(dir, "ROOT", "plugins")
	if _, err := os.Stat(other); err != nil {
		t.Skip("filesystem is case-sensitive")
	}
	if !s.ownsBinary(filepath.Join(other, "foo")) {
		t.Fatal("differently-cased path to the plugins directory must be owned")
	}
}

func TestInstall_RemovesAbandonedFiles(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)

	// A plugin may be named like a staged file.
	installed, err := s.InstallFromPath(t.Context(), "own-tmp-1", bin, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}

	seedFile := func(name string, mode os.FileMode, age time.Duration) string {
		t.Helper()
		path := filepath.Join(s.PluginsDir(), name)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			if err := os.WriteFile(path, []byte("x"), mode); err != nil {
				t.Fatal(err)
			}
		}
		then := time.Now().Add(-age)
		if err := os.Chtimes(path, then, then); err != nil {
			t.Fatal(err)
		}
		return path
	}

	old := 2 * abandonedAfter
	abandoned := []string{
		seedFile("foo-tmp-123", 0o600, old),
		seedFile("a-b-tmp-9", 0o600, old),
	}
	kept := []string{
		seedFile(filepath.Base(installed.Path), 0o755, old),
		seedFile("foo-tmp-456", 0o600, abandonedAfter/2), // may still be downloading
		seedFile("foo-bak-123", 0o600, old),              // may be the only copy of a plugin
		seedFile("notes-tmp-x", 0o600, old),
	}
	if runtime.GOOS != "windows" {
		// Windows has no executable bit; there, installed programs end in .exe.
		kept = append(kept, seedFile("lost-tmp-1", 0o755, old)) // installed, but missing from the catalog
	}

	if _, err := s.InstallFromPath(t.Context(), "bar", bin, "1", TypeExecutable); err != nil {
		t.Fatal(err)
	}

	for _, path := range abandoned {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was not removed: %v", filepath.Base(path), err)
		}
	}
	for _, path := range kept {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(path), err)
		}
	}
}

// Atomic reinstall, symlink, and directory replacement hardening tests.

func TestInstall_FailedReinstallKeepsPreviousBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permission bits do not restrict writes on Windows")
	}

	dir := t.TempDir()
	v1 := writeTempFile(t, dir, "v1", "one")
	v2 := writeTempFile(t, dir, "v2", "two")
	s := newTestStore(t)

	p, err := s.InstallFromPath(t.Context(), "foo", v1, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}

	// A read-only root makes the catalog write fail (the lock file exists
	// already) while the plugins directory stays writable.
	requireReadOnlyDir(t, s.Root)

	if _, err := s.InstallFromPath(t.Context(), "foo", v2, "2", TypeExecutable); err == nil {
		t.Fatal("reinstall should fail when the catalog cannot be written")
	}

	assertFileContent(t, p.Path, "one")

	cur, err := s.FindPlugin("foo")
	if err != nil || cur == nil || cur.Version != "1" {
		t.Fatalf("catalog does not match the binary: %+v, %v", cur, err)
	}
	assertPluginsDirCount(t, s, 1)
}

// A reinstall must never make the published path disappear: a concurrent
// launch of the plugin would fail with ENOENT.
func TestInstall_ReinstallNeverLeavesDestMissing(t *testing.T) {
	dir := t.TempDir()
	v1 := writeTempFile(t, dir, "v1", "one")
	v2 := writeTempFile(t, dir, "v2", "two")
	s := newTestStore(t)

	p, err := s.InstallFromPath(t.Context(), "foo", v1, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}

	stopWatch := startPathWatcher(t, p.Path, func(err error) bool { return err != nil })

	for i := range 300 {
		src := v1
		if i%2 == 0 {
			src = v2
		}
		if _, err := s.InstallFromPath(t.Context(), "foo", src, "x", TypeExecutable); err != nil {
			t.Fatal(err)
		}
	}

	if n := stopWatch(); n != 0 {
		t.Fatalf("plugin path was missing %d times during reinstalls", n)
	}
	assertPluginsDirCount(t, s, 1)
}

func TestInstall_ReinstallOverSymlinkToFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits and symlinks are not reliable on Windows")
	}

	target := writeTempFile(t, t.TempDir(), "real", "old")

	// An unreadable target makes any implementation that opens, reads or
	// copies through the symlink fail; only replacing the link itself works.
	if err := os.Chmod(target, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0o644) })
	if f, err := os.Open(target); err == nil {
		_ = f.Close()
		t.Skip("mode 000 file is still readable (running as root?)")
	}

	s, dest, err := reinstallOverSymlink(t, target)
	checkReplacedSymlink(t, s, dest, err)

	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, target, "old")
}

func TestInstall_ReinstallOverDanglingSymlink(t *testing.T) {
	s, dest, err := reinstallOverSymlink(t, filepath.Join(t.TempDir(), "missing"))
	checkReplacedSymlink(t, s, dest, err)
}

func TestInstall_ReinstallOverSymlinkToDevZero(t *testing.T) {
	if _, err := os.Stat("/dev/zero"); err != nil {
		t.Skip("no /dev/zero")
	}
	s, dest, err := reinstallOverSymlink(t, "/dev/zero")
	checkReplacedSymlink(t, s, dest, err)
}

// Replacing an executable symlink must be a single atomic rename: the path
// may never be absent, or a concurrent launch fails with ENOENT.
func TestInstall_ReinstallOverSymlinkNeverLeavesDestMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	dir := t.TempDir()
	v1 := writeTempFile(t, dir, "v1", "new")
	realTarget := writeTempFile(t, dir, "real", "old")
	s := newEnsuredStore(t)

	dest := s.PluginPath("foo", TypeExecutable)
	plantLink := func() error {
		tmpLink := filepath.Join(s.PluginsDir(), ".planted")
		_ = os.Remove(tmpLink)
		if err := os.Symlink(realTarget, tmpLink); err != nil {
			return err
		}
		return os.Rename(tmpLink, dest) // atomic: dest never absent
	}
	if err := plantLink(); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	stopWatch := startPathWatcher(t, dest, func(err error) bool {
		return errors.Is(err, os.ErrNotExist)
	})

	err := runWithTimeout(
		t,
		60*time.Second,
		"reinstall loop did not finish",
		func() error {
			for range 300 {
				if _, err := s.InstallFromPath(t.Context(), "foo", v1, "x", TypeExecutable); err != nil {
					return err
				}
				if err := plantLink(); err != nil {
					return err
				}
			}
			return nil
		},
	)
	missing := stopWatch()
	if err != nil {
		t.Fatal(err)
	}
	if missing != 0 {
		t.Fatalf("plugin path was missing %d times while replacing a symlink", missing)
	}
}

// A directory at the plugin path cannot be replaced by a file. The install
// must fail cleanly: directory untouched, nothing left behind (rollback of
// non-regular entries is intentionally not attempted).
func TestInstall_DirectoryAtPluginPath(t *testing.T) {
	cases := []struct {
		name         string
		readOnlyRoot bool
	}{
		{name: "catalog-ok", readOnlyRoot: false},
		{name: "catalog-unwritable", readOnlyRoot: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v1 := writeTempFile(t, t.TempDir(), "v1", "new")
			s := newEnsuredStore(t)

			dest := s.PluginPath("foo", TypeExecutable)
			if err := os.MkdirAll(filepath.Join(dest, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			keepFile := writeTempFile(t, filepath.Join(dest, "sub"), "keep", "keep")

			if tc.readOnlyRoot {
				requireReadOnlyDir(t, s.Root)
			}

			err := runWithTimeout(
				t,
				10*time.Second,
				"install over a directory did not finish",
				func() error {
					_, err := s.InstallFromPath(t.Context(), "foo", v1, "1", TypeExecutable)
					return err
				},
			)
			if err == nil {
				t.Fatal("install over a directory should fail")
			}

			info, err := os.Lstat(dest)
			if err != nil || !info.IsDir() {
				t.Fatalf("directory at plugin path was replaced: %v, %v", info, err)
			}
			assertFileContent(t, keepFile, "keep")
			assertPluginsDirCount(t, s, 1)
		})
	}
}

// Cancellation handling tests.

func TestInstallFromPath_Cancelled(t *testing.T) {
	bin := writeTempFile(t, t.TempDir(), "bin", "x")
	s := newTestStore(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := s.InstallFromPath(ctx, "foo", bin, "1", TypeExecutable); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	assertPluginsDirCount(t, s, 0)
}

func TestCommitInstall_Cancelled(t *testing.T) {
	s := newEnsuredStore(t)
	staged := writeTempFile(t, s.PluginsDir(), "foo-tmp-1", "x")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	dest := s.PluginPath("foo", TypeExecutable)
	if err := s.commitInstall(ctx, staged, Plugin{Name: "foo", Path: dest}); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a cancelled install put the binary in place: %v", err)
	}
}

func TestCommitInstall_CancelledWhileWaitingForLock(t *testing.T) {
	s := newTestStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	plugin := Plugin{
		Name: "foo",
		Path: s.PluginPath("foo", TypeExecutable),
	}

	err := s.withWriteLock(func() error {
		go func() {
			done <- s.commitInstall(ctx, "unused", plugin)
		}()
		cancel()

		// commitInstall must return although the lock is still held.
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want context.Canceled", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
