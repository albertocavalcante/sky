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

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// marketplaceJSON serializes a marketplace index; raw string interpolation
// breaks on Windows paths, whose backslashes are invalid JSON escapes.
func marketplaceJSON(t *testing.T, entries ...map[string]any) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"plugins": entries})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInstallFromMarketplace_BackslashPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("backslash is a path separator")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, `we\ird`)
	writeTestFile(t, bin, "x")
	sum := sha256.Sum256([]byte("x"))
	idx := filepath.Join(dir, "idx.json")
	writeTestFile(t, idx, marketplaceJSON(t, map[string]any{"name": "foo", "url": bin, "sha256": hex.EncodeToString(sum[:])}))
	s := NewStore(filepath.Join(dir, "root"))
	if err := s.UpsertMarketplace(Marketplace{Name: "m", URL: idx}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallFromMarketplace(context.Background(), "foo", "m"); err != nil {
		t.Fatal(err)
	}
}

func TestInstallFromMarketplace_RequiresChecksum(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	idx := filepath.Join(dir, "idx.json")
	writeTestFile(t, idx, marketplaceJSON(t, map[string]any{"name": "foo", "url": bin}))
	s := NewStore(filepath.Join(dir, "root"))
	if err := s.UpsertMarketplace(Marketplace{Name: "m", URL: idx}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallFromMarketplace(context.Background(), "foo", "m"); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("want checksum error, got %v", err)
	}
	// direct installs stay optional
	if _, err := s.InstallFromURL(context.Background(), "foo", bin, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
}

func TestInstallFromMarketplace_SourcePersisted(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	sum := sha256.Sum256([]byte("x"))
	idx := filepath.Join(dir, "idx.json")
	writeTestFile(t, idx, marketplaceJSON(t, map[string]any{"name": "foo", "url": bin, "sha256": hex.EncodeToString(sum[:])}))
	s := NewStore(filepath.Join(dir, "root"))
	if err := s.UpsertMarketplace(Marketplace{Name: "m", URL: idx}); err != nil {
		t.Fatal(err)
	}
	p, err := s.InstallFromMarketplace(context.Background(), "foo", "m")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.FindPlugin("foo")
	if got == nil || got.Source != p.Source || !strings.HasPrefix(got.Source, "m (") {
		t.Fatalf("source not persisted: %+v", got)
	}
}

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
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "123456")
	s := NewStore(filepath.Join(dir, "root"))
	_, err := s.installFromURL(context.Background(), "foo", bin, "", "", "", "", installOptions{limit: 5})
	if err == nil {
		t.Fatal("expected size error")
	}
	entries, _ := os.ReadDir(s.PluginsDir())
	if len(entries) != 0 {
		t.Fatalf("temp files left behind: %v", entries)
	}
}

func TestInstall_TypeChangeRemovesOldBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	s := NewStore(filepath.Join(dir, "root"))
	ctx := context.Background()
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

func TestInstall_InvalidType(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	s := NewStore(filepath.Join(dir, "root"))
	if _, err := s.InstallFromURL(context.Background(), "foo", bin, "", "", "", "bogus"); err == nil {
		t.Fatal("expected invalid type error")
	}
}

func TestMarketplace_InvalidTypeRejected(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "idx.json")
	writeTestFile(t, idx, marketplaceJSON(t, map[string]any{"name": "foo", "url": "u", "type": "bogus"}))
	s := NewStore(filepath.Join(dir, "root"))
	if err := s.UpsertMarketplace(Marketplace{Name: "m", URL: idx}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResolveMarketplacePlugin(context.Background(), "foo", "m"); err == nil {
		t.Fatal("expected invalid type error")
	}
}

func TestMarketplace_ReportsFetchErrorsBeforeFallback(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	writeTestFile(t, good, marketplaceJSON(t, map[string]any{"name": "foo", "url": "u"}))
	s := NewStore(filepath.Join(dir, "root"))
	for _, m := range []Marketplace{{Name: "bad", URL: filepath.Join(dir, "missing.json")}, {Name: "good", URL: good}} {
		if err := s.UpsertMarketplace(m); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	if res, err := s.SearchMarketplaces(ctx, "foo", ""); err == nil || len(res) != 1 || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("search: %v %v", res, err)
	}
	if _, _, err := s.ResolveMarketplacePlugin(ctx, "foo", ""); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("unnamed resolve: %v", err)
	}
	if _, _, err := s.ResolveMarketplacePlugin(ctx, "foo", "good"); err != nil {
		t.Fatalf("named resolve: %v", err)
	}
	_, _, err := s.ResolveMarketplacePlugin(ctx, "nope", "")
	if err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Fatalf("want error mentioning fetch failure, got %v", err)
	}
}

func TestInstall_CleanupDoesNotDeleteOtherStore(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	a := NewStore(filepath.Join(dir, "a"))
	if _, err := a.InstallFromURL(context.Background(), "foo", bin, "", "", "", TypeExecutable); err != nil {
		t.Fatal(err)
	}
	// Copy A's catalog into B, so it records A's binary path.
	b := NewStore(filepath.Join(dir, "b"))
	if err := b.Ensure(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(a.PluginsFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.PluginsFile(), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := b.InstallFromURL(context.Background(), "foo", bin, "", "", "", TypeWasm); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.PluginPath("foo", TypeExecutable)); err != nil {
		t.Fatalf("store A binary deleted by store B install: %v", err)
	}
}

func TestInstall_PathAliasKeepsDest(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	rel := NewStore("root")
	if _, err := rel.InstallFromURL(context.Background(), "foo", bin, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	abs := NewStore(filepath.Join(dir, "root"))
	p, err := abs.InstallFromURL(context.Background(), "foo", bin, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.Path); err != nil {
		t.Fatalf("freshly installed binary removed: %v", err)
	}
}

func TestInstallFromPath_RemovesPreviousBinaryOfOtherType(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	s := NewStore(filepath.Join(dir, "root"))
	if _, err := s.InstallFromPath(context.Background(), "foo", bin, "", TypeExecutable); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallFromPath(context.Background(), "foo", bin, "", TypeWasm); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.PluginPath("foo", TypeExecutable)); !os.IsNotExist(err) {
		t.Fatalf("previous binary should be removed, stat err=%v", err)
	}
	entries, _ := os.ReadDir(s.PluginsDir())
	for _, e := range entries {
		if strings.Contains(e.Name(), "-tmp-") {
			t.Fatalf("leftover temp %s", e.Name())
		}
	}
}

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
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	s := NewStore(filepath.Join(t.TempDir(), "root"))
	done := make(chan error, 1)
	go func() {
		_, err := s.InstallFromURL(context.Background(), "foo", srv.URL, "", "", "", "")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error for stalled download")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("download hung on a stalled body")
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

	s := NewStore(filepath.Join(t.TempDir(), "root"))
	for i := 0; i < 3; i++ {
		if _, err := s.InstallFromURL(context.Background(), "foo", srv.URL, "", "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if n := conns.Load(); n != 1 {
		t.Fatalf("want 1 reused connection, got %d", n)
	}
}

func TestUpdatePluginMetadata_SkipsReinstalledPlugin(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	s := NewStore(filepath.Join(dir, "root"))
	old, err := s.InstallFromPath(context.Background(), "foo", bin, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	// A concurrent reinstall replaces the entry after it was inspected.
	time.Sleep(2 * time.Millisecond)
	if _, err := s.InstallFromPath(context.Background(), "foo", bin, "2", TypeWasm); err != nil {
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

func TestInstall_CleanupDoesNotDeleteSymlinkOutsideStore(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	s := NewStore(filepath.Join(dir, "root"))
	p, err := s.InstallFromURL(context.Background(), "foo", bin, "", "", "", TypeExecutable)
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
	data = []byte(strings.ReplaceAll(string(data), filepath.ToSlash(p.Path), filepath.ToSlash(link)))
	if err := os.WriteFile(s.PluginsFile(), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallFromURL(context.Background(), "foo", bin, "", "", "", TypeWasm); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("symlink outside store deleted: %v", err)
	}
}

func TestUpdatePluginMetadata_DoesNotMutateEarlierResult(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	root := filepath.Join(dir, "root")
	s := NewStore(root)
	p, err := s.InstallFromPath(context.Background(), "foo", bin, "1", TypeExecutable)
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

	if runtime.GOOS == "windows" {
		return
	}
	// A failed save must not leave the change in the cache.
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	if f, err := os.CreateTemp(root, "probe-"); err == nil {
		_ = f.Close()
		return // writable despite 0555 (running as root)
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
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	t.Setenv("SKY_CONFIG_DIR", "rel-root")
	s, err := DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(s.Root) {
		t.Fatalf("store root not absolute: %q", s.Root)
	}
	p, err := s.InstallFromPath(context.Background(), "foo", bin, "1", TypeExecutable)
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
	root := filepath.Join(dir, "root")
	s := NewStore(root)
	if err := s.Ensure(); err != nil {
		t.Fatal(err)
	}
	// An older version persisted a path relative to the working directory.
	rel := filepath.Join("root", "plugins", "foo")
	data, err := json.Marshal([]Plugin{{Name: "foo", Path: rel, Type: TypeExecutable}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.PluginsFile(), data, 0o644); err != nil {
		t.Fatal(err)
	}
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

func TestInstall_FailedReinstallKeepsPreviousBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permission bits do not restrict writes on Windows")
	}
	dir := t.TempDir()
	v1 := filepath.Join(dir, "v1")
	v2 := filepath.Join(dir, "v2")
	writeTestFile(t, v1, "one")
	writeTestFile(t, v2, "two")
	root := filepath.Join(dir, "root")
	s := NewStore(root)
	p, err := s.InstallFromPath(context.Background(), "foo", v1, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	// A read-only root makes the catalog write fail (the lock file exists
	// already) while the plugins directory stays writable.
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	if f, err := os.CreateTemp(root, "probe-"); err == nil {
		_ = f.Close()
		t.Skip("read-only directory is still writable (running as root?)")
	}

	if _, err := s.InstallFromPath(context.Background(), "foo", v2, "2", TypeExecutable); err == nil {
		t.Fatal("reinstall should fail when the catalog cannot be written")
	}
	got, err := os.ReadFile(p.Path)
	if err != nil || string(got) != "one" {
		t.Fatalf("previous binary lost: %q, %v", got, err)
	}
	cur, err := s.FindPlugin("foo")
	if err != nil || cur == nil || cur.Version != "1" {
		t.Fatalf("catalog does not match the binary: %+v, %v", cur, err)
	}
	entries, _ := os.ReadDir(s.PluginsDir())
	if len(entries) != 1 {
		t.Fatalf("leftover files in plugins dir: %v", entries)
	}
}

// A reinstall must never make the published path disappear: a concurrent
// launch of the plugin would fail with ENOENT.
func TestInstall_ReinstallNeverLeavesDestMissing(t *testing.T) {
	dir := t.TempDir()
	v1 := filepath.Join(dir, "v1")
	v2 := filepath.Join(dir, "v2")
	writeTestFile(t, v1, "one")
	writeTestFile(t, v2, "two")
	s := NewStore(filepath.Join(dir, "root"))
	p, err := s.InstallFromPath(context.Background(), "foo", v1, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}

	var missing atomic.Int64
	stop := make(chan struct{})
	started := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		close(started)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := os.Stat(p.Path); err != nil {
				missing.Add(1)
			}
		}
	}()
	<-started
	for i := 0; i < 300; i++ {
		src := v1
		if i%2 == 0 {
			src = v2
		}
		if _, err := s.InstallFromPath(context.Background(), "foo", src, "x", TypeExecutable); err != nil {
			close(stop)
			wg.Wait()
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	if n := missing.Load(); n != 0 {
		t.Fatalf("plugin path was missing %d times during reinstalls", n)
	}
	entries, _ := os.ReadDir(s.PluginsDir())
	if len(entries) != 1 {
		t.Fatalf("leftover files in plugins dir: %v", entries)
	}
}

// reinstallOverSymlink points the plugin path at target (a symlink) and
// reinstalls over it with a deadline so a regression cannot hang the suite.
func reinstallOverSymlink(t *testing.T, target string) (*Store, string, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	v1 := filepath.Join(dir, "v1")
	writeTestFile(t, v1, "new")
	s := NewStore(filepath.Join(dir, "root"))
	if err := s.Ensure(); err != nil {
		t.Fatal(err)
	}
	dest := s.PluginPath("foo", TypeExecutable)
	if err := os.Symlink(target, dest); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	type result struct{ err error }
	done := make(chan result, 1)
	go func() {
		_, err := s.InstallFromPath(context.Background(), "foo", v1, "1", TypeExecutable)
		done <- result{err}
	}()
	select {
	case r := <-done:
		return s, dest, r.err
	case <-time.After(10 * time.Second):
		// Stop the runaway backup so the temp dir can be cleaned up.
		t.Fatal("reinstall over a symlink did not finish (unbounded backup copy?)")
		return nil, "", nil
	}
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
	if got, _ := os.ReadFile(dest); string(got) != "new" {
		t.Fatalf("dest content = %q", got)
	}
	entries, _ := os.ReadDir(s.PluginsDir())
	if len(entries) != 1 {
		t.Fatalf("leftover files in plugins dir: %v", entries)
	}
}

func TestInstall_ReinstallOverSymlinkToFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits and symlinks are not reliable on Windows")
	}
	target := filepath.Join(t.TempDir(), "real")
	writeTestFile(t, target, "old")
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
	if got, _ := os.ReadFile(target); string(got) != "old" {
		t.Fatalf("symlink target was modified: %q", got)
	}
}

// Replacing an executable symlink must be a single atomic rename: the path
// may never be absent, or a concurrent launch fails with ENOENT.
func TestInstall_ReinstallOverSymlinkNeverLeavesDestMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	v1 := filepath.Join(dir, "v1")
	real := filepath.Join(dir, "real")
	writeTestFile(t, v1, "new")
	writeTestFile(t, real, "old")
	s := NewStore(filepath.Join(dir, "root"))
	if err := s.Ensure(); err != nil {
		t.Fatal(err)
	}
	dest := s.PluginPath("foo", TypeExecutable)
	plantLink := func() error {
		tmpLink := filepath.Join(s.PluginsDir(), ".planted")
		_ = os.Remove(tmpLink)
		if err := os.Symlink(real, tmpLink); err != nil {
			return err
		}
		return os.Rename(tmpLink, dest) // atomic: dest never absent
	}
	if err := plantLink(); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	var missing atomic.Int64
	stop := make(chan struct{})
	started := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		close(started)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := os.Stat(dest); errors.Is(err, os.ErrNotExist) {
				missing.Add(1)
			}
		}
	}()
	<-started
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 300; i++ {
			if _, err := s.InstallFromPath(context.Background(), "foo", v1, "x", TypeExecutable); err != nil {
				done <- err
				return
			}
			if err := plantLink(); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	var err error
	select {
	case err = <-done:
	case <-time.After(60 * time.Second):
		close(stop)
		t.Fatal("reinstall loop did not finish")
	}
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if n := missing.Load(); n != 0 {
		t.Fatalf("plugin path was missing %d times while replacing a symlink", n)
	}
}

// A directory at the plugin path cannot be replaced by a file. The install
// must fail cleanly: directory untouched, nothing left behind (rollback of
// non-regular entries is intentionally not attempted).
func TestInstall_DirectoryAtPluginPath(t *testing.T) {
	for _, tc := range []string{"catalog-ok", "catalog-unwritable"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			v1 := filepath.Join(dir, "v1")
			writeTestFile(t, v1, "new")
			root := filepath.Join(dir, "root")
			s := NewStore(root)
			if err := s.Ensure(); err != nil {
				t.Fatal(err)
			}
			dest := s.PluginPath("foo", TypeExecutable)
			if err := os.MkdirAll(filepath.Join(dest, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(dest, "sub", "keep"), "keep")
			if tc == "catalog-unwritable" {
				if runtime.GOOS == "windows" {
					t.Skip("directory permission bits do not restrict writes on Windows")
				}
				if err := os.Chmod(root, 0o555); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
			}

			done := make(chan error, 1)
			go func() {
				_, err := s.InstallFromPath(context.Background(), "foo", v1, "1", TypeExecutable)
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("install over a directory should fail")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("install over a directory did not finish")
			}
			info, err := os.Lstat(dest)
			if err != nil || !info.IsDir() {
				t.Fatalf("directory at plugin path was replaced: %v, %v", info, err)
			}
			if got, _ := os.ReadFile(filepath.Join(dest, "sub", "keep")); string(got) != "keep" {
				t.Fatalf("directory contents changed: %q", got)
			}
			entries, _ := os.ReadDir(s.PluginsDir())
			if len(entries) != 1 {
				t.Fatalf("leftover files in plugins dir: %v", entries)
			}
		})
	}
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

func TestInstallFromMarketplace_RemoteRejectsLocalPaths(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.txt")
	writeTestFile(t, secret, "top-secret-local-file")
	secretSum := sha256.Sum256([]byte("top-secret-local-file"))
	secretHex := hex.EncodeToString(secretSum[:])

	remoteBin := []byte("remote-plugin-binary")
	remoteSum := sha256.Sum256(remoteBin)
	remoteHex := hex.EncodeToString(remoteSum[:])

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write([]byte(marketplaceJSON(t,
				map[string]any{"name": "abs-local", "url": secret, "sha256": strings.Repeat("0", 64)},
				map[string]any{"name": "file-scheme", "url": "file://" + secret, "sha256": strings.Repeat("0", 64)},
				map[string]any{"name": "rel-local", "url": "relative/path", "sha256": strings.Repeat("0", 64)},
				map[string]any{"name": "good-http", "url": srvURL + "/bin", "sha256": remoteHex},
			)))
		case "/bin":
			_, _ = w.Write(remoteBin)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	srvURL = srv.URL

	s := NewStore(filepath.Join(dir, "root"))
	if err := s.UpsertMarketplace(Marketplace{Name: "remote", URL: srv.URL + "/index.json"}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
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

	_, err := fetchMarketplaceIndex(context.Background(), Marketplace{Name: "huge", URL: srv.URL})
	if err == nil {
		t.Fatal("expected error for oversized marketplace index")
	}
}

func TestInstallFromPath_InvalidTypeRejected(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	s := NewStore(filepath.Join(dir, "root"))
	if _, err := s.InstallFromPath(context.Background(), "foo", bin, "1.0", "bogus"); err == nil {
		t.Fatal("expected invalid plugin type error from InstallFromPath")
	}
}

func TestInstallFromPath_TooLarge(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "123456")
	s := NewStore(filepath.Join(dir, "root"))
	if _, err := s.installFromPath(context.Background(), "foo", bin, "1.0", TypeExecutable, 5); err == nil {
		t.Fatal("expected size error from installFromPath")
	}
	entries, _ := os.ReadDir(s.PluginsDir())
	if len(entries) != 0 {
		t.Fatalf("temp files left behind: %v", entries)
	}
}

func TestInstall_RejectsNonRegularDevice(t *testing.T) {
	if info, err := os.Stat("/dev/null"); err != nil || info.Mode().IsRegular() {
		t.Skip("/dev/null is not an available non-regular device")
	}
	s := NewStore(filepath.Join(t.TempDir(), "root"))
	if _, err := s.InstallFromPath(context.Background(), "foo", "/dev/null", "1.0", TypeExecutable); err == nil {
		t.Fatal("InstallFromPath must reject non-regular file /dev/null")
	}
	if _, err := s.InstallFromURL(context.Background(), "foo", "file:///dev/null", "", "1.0", "", TypeExecutable); err == nil {
		t.Fatal("InstallFromURL must reject non-regular file /dev/null")
	}
}

func TestLocalFileURLsDecodeSpaces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sp ace")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "tool")
	writeTestFile(t, binary, "binary")
	index := filepath.Join(dir, "my index.json")
	writeTestFile(t, index, marketplaceJSON(t, map[string]any{"name": "tool", "url": "unused"}))
	fileURL := func(path string) string {
		path = filepath.ToSlash(path)
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		return "file://" + strings.ReplaceAll(path, " ", "%20")
	}
	store := NewStore(t.TempDir())
	plugin, err := store.InstallFromURL(context.Background(), "tool", fileURL(binary), "", "", "", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(plugin.Path); err != nil || string(data) != "binary" {
		t.Fatalf("binary=%q err=%v", data, err)
	}
	if err := store.UpsertMarketplace(Marketplace{Name: "local", URL: fileURL(index)}); err != nil {
		t.Fatal(err)
	}
	results, err := store.SearchMarketplaces(context.Background(), "tool", "local")
	if err != nil || len(results) != 1 {
		t.Fatalf("results=%v err=%v", results, err)
	}
}

func TestLocalPathRejectsAmbiguousFileURLs(t *testing.T) {
	for _, source := range []string{"file://server/share/plugin", "file://user@localhost/tmp/plugin", "file:///tmp/plugin?x=1", "file:///tmp/plugin#fragment", "file:///tmp/plugin%zz"} {
		if got, err := localPath(source); err == nil {
			t.Errorf("localPath(%q)=%q, want error", source, got)
		}
	}
	if got, err := localPath("native%20name"); err != nil || got != "native%20name" {
		t.Fatalf("native path=%q err=%v", got, err)
	}
}

func TestInstallFromPath_Cancelled(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	s := NewStore(filepath.Join(dir, "root"))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.InstallFromPath(ctx, "foo", bin, "1", TypeExecutable); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if entries, err := os.ReadDir(s.PluginsDir()); err != nil || len(entries) != 0 {
		t.Errorf("plugins directory = %v, %v, want it empty", entries, err)
	}
}

func TestCommitInstall_Cancelled(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "root"))
	if err := s.Ensure(); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(s.PluginsDir(), "foo-tmp-1")
	writeTestFile(t, staged, "x")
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

func TestInstall_RemovesAbandonedFiles(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeTestFile(t, bin, "x")
	s := NewStore(filepath.Join(dir, "root"))
	// A plugin may be named like a staged file.
	installed, err := s.InstallFromPath(t.Context(), "own-tmp-1", bin, "1", TypeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string, mode os.FileMode, age time.Duration) string {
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
	abandoned := []string{put("foo-tmp-123", 0o600, old), put("a-b-tmp-9", 0o600, old)}
	kept := []string{
		put(filepath.Base(installed.Path), 0o755, old),
		put("foo-tmp-456", 0o600, abandonedAfter/2), // may still be downloading
		put("foo-bak-123", 0o600, old),              // may be the only copy of a plugin
		put("notes-tmp-x", 0o600, old),
	}
	if runtime.GOOS != "windows" {
		// Windows has no executable bit; there, installed programs end in .exe.
		kept = append(kept, put("lost-tmp-1", 0o755, old)) // installed, but missing from the catalog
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

func TestCommitInstall_CancelledWhileWaitingForLock(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "root"))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	err := s.withWriteLock(func() error {
		go func() {
			done <- s.commitInstall(ctx, "unused", Plugin{Name: "foo", Path: s.PluginPath("foo", TypeExecutable)})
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
