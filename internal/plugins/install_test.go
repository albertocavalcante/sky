package plugins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestInstall_CrossFilesystem tests that plugin installation works across
// filesystem boundaries. This is a regression test for the os.Rename issue
// where moving files across different filesystems fails.
//
// Currently SKIPPED because the code uses os.Rename which doesn't work
// across filesystem boundaries. Should use copy+delete instead.
func TestInstall_CrossFilesystem(t *testing.T) {
	// This test would ideally use different filesystems, but that's hard
	// to do portably. Instead, we test the portable copy behavior.
	t.Skip("TODO: Implement cross-filesystem copy for plugin installation")
}

// TestCopyFile tests the copyFile helper function.
func TestCopyFile_Basic(t *testing.T) {
	dir := t.TempDir()

	srcFile := filepath.Join(dir, "src")
	dstFile := filepath.Join(dir, "dst")

	content := []byte("test content")
	if err := os.WriteFile(srcFile, content, 0644); err != nil {
		t.Fatalf("failed to write source file: %v", err)
	}

	err := copyFile(srcFile, dstFile, 0644)
	if err != nil {
		t.Fatalf("copyFile() error = %v", err)
	}

	got, err := os.ReadFile(dstFile)
	if err != nil {
		t.Fatalf("failed to read dst file: %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("copied content = %q, want %q", string(got), string(content))
	}
}

func TestCopyFile_PreservesMode(t *testing.T) {
	dir := t.TempDir()

	srcFile := filepath.Join(dir, "src")
	dstFile := filepath.Join(dir, "dst")

	content := []byte("#!/bin/sh\necho hello")
	if err := os.WriteFile(srcFile, content, 0755); err != nil {
		t.Fatalf("failed to write source file: %v", err)
	}

	// Copy with executable mode
	err := copyFile(srcFile, dstFile, 0755)
	if err != nil {
		t.Fatalf("copyFile() error = %v", err)
	}

	info, err := os.Stat(dstFile)
	if err != nil {
		t.Fatalf("failed to stat dst file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0100 == 0 {
		t.Error("copied file is not executable")
	}
	if got, err := os.ReadFile(dstFile); err != nil || string(got) != string(content) {
		t.Fatalf("copied content = %q, %v", got, err)
	}
}

func TestCopyFile_OverwritesExisting(t *testing.T) {
	dir := t.TempDir()

	srcFile := filepath.Join(dir, "src")
	dstFile := filepath.Join(dir, "dst")

	// Create existing destination
	if err := os.WriteFile(dstFile, []byte("old content"), 0644); err != nil {
		t.Fatalf("failed to write dst file: %v", err)
	}

	// Create source with new content
	newContent := []byte("new content")
	if err := os.WriteFile(srcFile, newContent, 0644); err != nil {
		t.Fatalf("failed to write source file: %v", err)
	}

	err := copyFile(srcFile, dstFile, 0644)
	if err != nil {
		t.Fatalf("copyFile() error = %v", err)
	}

	got, err := os.ReadFile(dstFile)
	if err != nil {
		t.Fatalf("failed to read dst file: %v", err)
	}
	if string(got) != string(newContent) {
		t.Errorf("copied content = %q, want %q", string(got), string(newContent))
	}
}

func TestCopyFile_NonexistentSource(t *testing.T) {
	dir := t.TempDir()

	srcFile := filepath.Join(dir, "nonexistent")
	dstFile := filepath.Join(dir, "dst")

	err := copyFile(srcFile, dstFile, 0644)
	if err == nil {
		t.Error("copyFile() with nonexistent source should return error")
	}
}

func TestCopyFile_CreatesDestDir(t *testing.T) {
	dir := t.TempDir()

	srcFile := filepath.Join(dir, "src")
	dstFile := filepath.Join(dir, "nonexistent", "dst")

	content := []byte("content")
	if err := os.WriteFile(srcFile, content, 0644); err != nil {
		t.Fatalf("failed to write source file: %v", err)
	}

	err := copyFile(srcFile, dstFile, 0644)
	if err != nil {
		t.Fatalf("copyFile() error = %v", err)
	}

	got, err := os.ReadFile(dstFile)
	if err != nil {
		t.Fatalf("failed to read dst file: %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("copied content = %q, want %q", string(got), string(content))
	}
}

// TestInstallPlugin_CreatesParentDirs tests that installation creates
// parent directories as needed.
func TestInstallPlugin_CreatesParentDirs(t *testing.T) {
	t.Skip("TODO: Test that Install creates parent directories")
}

// TestInstallPlugin_AtomicWrite tests that installation is atomic
// (uses temp file + rename pattern).
func TestInstallPlugin_AtomicWrite(t *testing.T) {
	t.Skip("TODO: Test atomic write behavior")
}

func TestRestoreBinaryReportsFailure(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "live")
	writeTestFile(t, dest, "live")
	if err := restoreBinary(filepath.Join(dir, "missing"), dest); err == nil {
		t.Fatal("restore with missing backup succeeded")
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "live" {
		t.Fatalf("live binary = %q, %v", got, err)
	}
}

func TestSearchMarketplaces_FilteringAndErrors(t *testing.T) {
	ctx := context.Background()

	// Empty store returns error.
	emptyStore := NewStore(t.TempDir())
	if _, err := emptyStore.SearchMarketplaces(ctx, "", ""); err == nil || !strings.Contains(err.Error(), "no marketplaces configured") {
		t.Fatalf("empty store SearchMarketplaces = %v, want no marketplaces configured", err)
	}

	dir := t.TempDir()
	store := NewStore(dir)
	idx1 := filepath.Join(dir, "m1.json")
	idx2 := filepath.Join(dir, "m2.json")
	writeTestFile(t, idx1, `{"plugins":[{"name":"alpha","description":"First tool","url":"https://example.com/a"}]}`)
	writeTestFile(t, idx2, `{"plugins":[{"name":"beta","description":"Lint helper","url":"https://example.com/b"}]}`)

	if err := store.UpsertMarketplace(Marketplace{Name: "m1", URL: idx1}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertMarketplace(Marketplace{Name: "m2", URL: idx2}); err != nil {
		t.Fatal(err)
	}

	// Empty query across all marketplaces returns both plugins.
	res, err := store.SearchMarketplaces(ctx, "", "")
	if err != nil || len(res) != 2 {
		t.Fatalf("empty query = %d results, err=%v; want 2, nil", len(res), err)
	}

	// Filter by marketplace name skips non-matching marketplaces.
	res, err = store.SearchMarketplaces(ctx, "", "m2")
	if err != nil || len(res) != 1 || res[0].Plugin.Name != "beta" {
		t.Fatalf("filter m2 = %+v, err=%v; want [beta]", res, err)
	}

	// Query matching description only.
	res, err = store.SearchMarketplaces(ctx, "HELPER", "")
	if err != nil || len(res) != 1 || res[0].Plugin.Name != "beta" {
		t.Fatalf("desc query = %+v, err=%v; want [beta]", res, err)
	}

	// Unknown marketplace name error.
	if _, err := store.SearchMarketplaces(ctx, "", "unknown"); err == nil || !strings.Contains(err.Error(), `marketplace "unknown" not configured`) {
		t.Fatalf("unknown marketplace = %v", err)
	}

	// No matches with and without marketplace filter.
	if _, err := store.SearchMarketplaces(ctx, "zzz", "m1"); err == nil || !strings.Contains(err.Error(), `no matches in marketplace "m1"`) {
		t.Fatalf("no match in m1 = %v", err)
	}
	if _, err := store.SearchMarketplaces(ctx, "zzz", ""); err == nil || !strings.Contains(err.Error(), `no plugins matched "zzz"`) {
		t.Fatalf("no match all = %v", err)
	}

	// Partial failure returns matching results AND an error.
	if err := store.UpsertMarketplace(Marketplace{Name: "broken", URL: filepath.Join(dir, "missing.json")}); err != nil {
		t.Fatal(err)
	}
	res, err = store.SearchMarketplaces(ctx, "alpha", "")
	if err == nil || !strings.Contains(err.Error(), "some marketplaces could not be searched") || len(res) != 1 {
		t.Fatalf("partial failure = %d results, err=%v; want 1 result + error", len(res), err)
	}

	// Zero matches with fetch errors includes marketplace errors.
	if _, err := store.SearchMarketplaces(ctx, "zzz", ""); err == nil || !strings.Contains(err.Error(), "marketplace errors") {
		t.Fatalf("zero matches with fetch err = %v", err)
	}
}

func TestResolveMarketplacePlugin_SecurityAndLimits(t *testing.T) {
	ctx := context.Background()

	// Invalid plugin name rejected before loading marketplaces.
	emptyStore := NewStore(t.TempDir())
	if _, _, err := emptyStore.ResolveMarketplacePlugin(ctx, "INVALID!", ""); err == nil {
		t.Fatal("expected invalid plugin name error")
	}
	if _, _, err := emptyStore.ResolveMarketplacePlugin(ctx, "alpha", ""); err == nil || !strings.Contains(err.Error(), "no marketplaces configured") {
		t.Fatalf("empty store resolve = %v", err)
	}

	// Remote marketplace returning a local plugin URL must be rejected.
	var status int = http.StatusOK
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	store := NewStore(t.TempDir())
	if err := store.UpsertMarketplace(Marketplace{Name: "remote", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}

	body = `{"plugins":[{"name":"evil","url":"/etc/passwd","type":"exe"}]}`
	if _, _, err := store.ResolveMarketplacePlugin(ctx, "evil", "remote"); err == nil || !strings.Contains(err.Error(), "must use an http:// or https:// url") {
		t.Fatalf("remote marketplace local URL = %v, want rejection", err)
	}

	// Non-200 HTTP status rejected.
	status = http.StatusInternalServerError
	if _, _, err := store.ResolveMarketplacePlugin(ctx, "evil", "remote"); err == nil || !strings.Contains(err.Error(), "unexpected status") {
		t.Fatalf("non-200 status = %v", err)
	}

	// Malformed JSON rejected.
	status = http.StatusOK
	body = `{not-json`
	if _, _, err := store.ResolveMarketplacePlugin(ctx, "evil", "remote"); err == nil {
		t.Fatal("malformed JSON should fail")
	}

	// Unknown marketplace and missing plugin errors.
	body = `{"plugins":[{"name":"good","url":"https://example.com/good","type":"exe"}]}`
	if _, _, err := store.ResolveMarketplacePlugin(ctx, "good", "nope"); err == nil || !strings.Contains(err.Error(), `marketplace "nope" not configured`) {
		t.Fatalf("unknown marketplace = %v", err)
	}
	if _, _, err := store.ResolveMarketplacePlugin(ctx, "missing", "remote"); err == nil || !strings.Contains(err.Error(), `plugin "missing" not found in marketplace "remote"`) {
		t.Fatalf("missing in named marketplace = %v", err)
	}
	if _, _, err := store.ResolveMarketplacePlugin(ctx, "missing", ""); err == nil || !strings.Contains(err.Error(), `plugin "missing" not found in marketplaces`) {
		t.Fatalf("missing in all marketplaces = %v", err)
	}

	// Exact maxMarketplaceIndexBytes boundary succeeds; +1 byte fails.
	prefix := `{"plugins":[{"name":"big","url":"https://example.com/big","type":"exe","description":"`
	suffix := `"}]}`
	exactPad := maxMarketplaceIndexBytes - len(prefix) - len(suffix)
	localExact := filepath.Join(t.TempDir(), "exact.json")
	writeTestFile(t, localExact, prefix+strings.Repeat("a", exactPad)+suffix)
	localOver := filepath.Join(t.TempDir(), "over.json")
	writeTestFile(t, localOver, prefix+strings.Repeat("a", exactPad+1)+suffix)

	sizeStore := NewStore(t.TempDir())
	if err := sizeStore.UpsertMarketplace(Marketplace{Name: "exact", URL: localExact}); err != nil {
		t.Fatal(err)
	}
	if _, p, err := sizeStore.ResolveMarketplacePlugin(ctx, "big", "exact"); err != nil || p.Name != "big" {
		t.Fatalf("exact maxMarketplaceIndexBytes = %+v, err=%v; want success", p, err)
	}
	if err := sizeStore.UpsertMarketplace(Marketplace{Name: "over", URL: localOver}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sizeStore.ResolveMarketplacePlugin(ctx, "big", "over"); err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Fatalf("over maxMarketplaceIndexBytes = %v, want size limit error", err)
	}
}
