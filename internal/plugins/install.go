package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// InstallFromPath installs a plugin binary from a local path.
func (s *Store) InstallFromPath(ctx context.Context, name, path, version string, pluginType PluginType) (Plugin, error) {
	return s.installFromPath(ctx, name, path, version, pluginType, maxDownloadBytes)
}

func (s *Store) installFromPath(ctx context.Context, name, path, version string, pluginType PluginType, limit int64) (Plugin, error) {
	if err := ValidateName(name); err != nil {
		return Plugin{}, err
	}
	if pluginType == "" {
		pluginType = TypeExecutable
	}
	if pluginType != TypeExecutable && pluginType != TypeWasm {
		return Plugin{}, fmt.Errorf("invalid plugin type %q", pluginType)
	}
	if path == "" {
		return Plugin{}, fmt.Errorf("install path is required")
	}
	if limit <= 0 {
		limit = maxDownloadBytes
	}

	src, err := openRegularFile(path)
	if err != nil {
		return Plugin{}, fmt.Errorf("open plugin: %w", err)
	}
	defer func() { _ = src.Close() }()

	if err := s.Ensure(); err != nil {
		return Plugin{}, err
	}

	dest := s.PluginPath(name, pluginType)
	tmp, err := os.CreateTemp(s.PluginsDir(), name+"-tmp-")
	if err != nil {
		return Plugin{}, fmt.Errorf("create temp: %w", err)
	}
	tmpName := tmp.Name()
	closed := false
	cleaned := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if cleaned {
			return
		}
		_ = os.Remove(tmpName)
	}()

	if err := copyLimited(tmp, contextReader{ctx, src}, limit); err != nil {
		return Plugin{}, fmt.Errorf("install plugin: %w", err)
	}
	// The source may be the installed binary. Close it before replacing that
	// path, since an open source handle can prevent replacement on Windows.
	if err := src.Close(); err != nil {
		return Plugin{}, fmt.Errorf("close plugin source: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return Plugin{}, fmt.Errorf("install plugin: %w", err)
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return Plugin{}, fmt.Errorf("install plugin: %w", err)
	}

	plugin := Plugin{
		Name:        name,
		Version:     version,
		Source:      path,
		InstalledAt: time.Now().UTC(),
		Path:        dest,
		Type:        pluginType,
	}
	cleaned = true // commitInstall owns the staged file from here on
	if err := s.commitInstall(ctx, tmpName, plugin); err != nil {
		_ = os.Remove(tmpName)
		return Plugin{}, err
	}
	return plugin, nil
}

// isHTTPURL reports whether raw uses an http:// or https:// scheme.
func isHTTPURL(raw string) bool {
	lower := strings.ToLower(raw)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// localPath accepts native paths and absolute local file URLs. Native paths
// are not URL-decoded; nonlocal authorities and URL components are rejected.
func localPath(source string) (string, error) {
	if !strings.HasPrefix(strings.ToLower(source), "file://") {
		return source, nil
	}
	u, err := url.Parse(source)
	if err != nil {
		return "", fmt.Errorf("invalid file URL: %w", err)
	}
	unsupported := u.User != nil ||
		(u.Host != "" && !strings.EqualFold(u.Host, "localhost")) ||
		u.RawQuery != "" ||
		u.ForceQuery ||
		strings.Contains(source, "#") ||
		u.Opaque != ""
	if unsupported {
		return "", fmt.Errorf("unsupported file URL %q", source)
	}
	path := u.Path
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("file URL must name an absolute local path")
	}
	return path, nil
}

// openRegularFile checks that path refers to a regular file both before and
// after opening so FIFOs cannot hang os.Open and devices cannot be read.
func openRegularFile(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("path %q is a directory", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("path %q is not a regular file", path)
	}
	f, err := openReadOnlyNonBlock(path)
	if err != nil {
		return nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("path %q is not a regular file", path)
	}
	return f, nil
}

// commitInstall moves the staged binary into place, records the plugin and
// removes the previous binary, all under the store write lock. The previous
// binary is only removed if it lives inside this store's plugins directory and
// is not the freshly installed destination. Cancelling ctx has no effect once
// the lock is held, so the binary and the catalog are always replaced together.
func (s *Store) commitInstall(ctx context.Context, tmpName string, plugin Plugin) error {
	dest := plugin.Path
	return s.withWriteLockContext(ctx, func() error {
		plugins, err := s.loadPluginsNL()
		if err != nil {
			return err
		}
		s.removeAbandoned(plugins, tmpName)
		oldPath := ""
		for _, p := range plugins {
			if p.Name == plugin.Name {
				oldPath = s.storedPluginPath(p)
				break
			}
		}
		if err := os.Chmod(tmpName, 0o755); err != nil {
			return fmt.Errorf("chmod plugin: %w", err)
		}
		// Park the live binary under a backup name so a failed catalog write
		// can put it back; the catalog and the binary must never disagree.
		backup, err := s.parkBinary(dest, plugin.Name)
		if err != nil {
			return err
		}
		if err := replacePluginBinary(tmpName, dest); err != nil {
			if backup != "" {
				// dest was never touched; just drop the backup.
				_ = os.Remove(backup)
			}
			return fmt.Errorf("install plugin: %w", err)
		}
		if err := s.upsertPluginNL(plugin); err != nil {
			return errors.Join(err, restoreBinary(backup, dest))
		}
		if backup != "" {
			_ = os.Remove(backup)
		}
		if oldPath != "" && s.ownsBinary(oldPath) && !samePath(oldPath, dest) {
			if err := os.Remove(oldPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove previous plugin binary: %w", err)
			}
		}
		return nil
	})
}

// abandonedAfter is how long a staged file must be unchanged before another
// install may delete it. A download gives up after downloadIdleTimeout without
// data, so only an install that was suspended can lose its file. That install
// then fails before it changes anything.
const abandonedAfter = time.Hour

// stagedNameRe matches the names that installs give their staged files.
var stagedNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]*-tmp-[0-9]+$`)

// removeAbandoned deletes staged files that a killed install left behind. A
// plugin may have such a name itself, so installed binaries are kept: those in
// the catalog, and executable files in case the catalog was lost. It is
// best effort: a leftover must not fail this install. The caller holds the
// write lock.
func (s *Store) removeAbandoned(installed []Plugin, staged string) {
	entries, err := os.ReadDir(s.PluginsDir())
	if err != nil {
		return
	}
	keep := map[string]bool{filepath.Base(staged): true}
	for _, p := range installed {
		keep[filepath.Base(s.storedPluginPath(p))] = true
	}
	for _, entry := range entries {
		if keep[entry.Name()] || !entry.Type().IsRegular() || !stagedNameRe.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Mode().Perm()&0o111 != 0 {
			continue
		}
		if time.Since(info.ModTime()) > abandonedAfter {
			_ = os.Remove(filepath.Join(s.PluginsDir(), entry.Name()))
		}
	}
}

// parkBinary backs up an existing regular file at dest under a unique name in
// the plugins directory and returns that name. The live binary stays at dest
// the whole time (the backup is a hard link, or a copy where links are
// unsupported) so a concurrent launch never sees the path missing.
//
// Anything that is not a regular file (symlink, device, directory, ...) gets
// no backup: it is never followed or read, and the later os.Rename of the
// staged file replaces it atomically (a symlink is swapped in one step; a
// directory makes the rename fail before anything changes). Rollback of a
// failed catalog write is therefore only provided for regular-file plugins.
// An empty backup is returned when dest is absent or not a regular file.
func (s *Store) parkBinary(dest, name string) (backup string, err error) {
	info, err := os.Lstat(dest)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("stat plugin: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", nil
	}
	f, err := os.CreateTemp(s.PluginsDir(), name+"-bak-")
	if err != nil {
		return "", fmt.Errorf("create backup: %w", err)
	}
	backup = f.Name()
	_ = f.Close()
	// Free the reserved name; the write lock serialises installs.
	if err := os.Remove(backup); err != nil {
		return "", fmt.Errorf("create backup: %w", err)
	}
	if err := os.Link(dest, backup); err != nil {
		if err := copyFile(dest, backup, 0o755); err != nil {
			_ = os.Remove(backup)
			return "", fmt.Errorf("back up previous plugin binary: %w", err)
		}
	}
	return backup, nil
}

// restoreBinary undoes a committed rename by atomically moving the backup
// back over dest, or removing dest when there was no previous binary.
func restoreBinary(backup, dest string) error {
	if backup == "" {
		if err := os.Remove(dest); err != nil {
			return fmt.Errorf("remove uncommitted plugin: %w", err)
		}
		return nil
	}
	if err := replacePluginBinary(backup, dest); err != nil {
		return fmt.Errorf("restore previous plugin from %s: %w", backup, err)
	}
	return nil
}

// canonicalPath returns an absolute path with symlinks resolved as far as the
// path exists (the final components may not exist yet).
func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(resolved, filepath.Base(abs))
	}
	return abs
}

// samePath reports whether a and b name the same file. Existing paths are
// compared with os.SameFile, since string comparison is wrong on
// case-insensitive filesystems.
func samePath(a, b string) bool {
	if fa, err := os.Stat(a); err == nil {
		if fb, err := os.Stat(b); err == nil {
			return os.SameFile(fa, fb)
		}
	}
	return canonicalPath(a) == canonicalPath(b)
}

// ownsBinary reports whether path is a file directly inside this store's
// plugins directory (by its own location, not its symlink target).
func (s *Store) ownsBinary(path string) bool {
	// Do not follow the final component: it may be a symlink that lives
	// outside the store but points into it.
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	dir, err := os.Stat(filepath.Dir(abs))
	if err != nil {
		return false
	}
	plugins, err := os.Stat(s.PluginsDir())
	if err != nil {
		return false
	}
	return os.SameFile(dir, plugins)
}

// downloadIdleTimeout aborts a download whose body makes no progress for this long.
var downloadIdleTimeout = 30 * time.Second

// downloadTransport is shared by all downloads so keep-alive connections are
// reused instead of leaking one idle pool per install.
var downloadTransport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 20 * time.Second,
	IdleConnTimeout:       30 * time.Second,
	MaxIdleConnsPerHost:   2,
}

// maxDownloadBytes caps the size of a downloaded plugin.
const maxDownloadBytes = 256 << 20

// newDownloadClient returns an HTTP client with dial/header timeouts and no
// whole-body timeout; body stalls are caught by idleReader.
func newDownloadClient() *http.Client {
	return &http.Client{Transport: downloadTransport}
}

// idleReader cancels the request when no bytes arrive within the timeout.
type idleReader struct {
	r     io.Reader
	timer *time.Timer
	d     time.Duration
}

func newIdleReader(r io.Reader, d time.Duration, cancel context.CancelFunc) *idleReader {
	return &idleReader{r: r, d: d, timer: time.AfterFunc(d, cancel)}
}

func (i *idleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	i.timer.Reset(i.d)
	return n, err
}

func (i *idleReader) stop() { i.timer.Stop() }

// contextReader stops a copy when ctx is cancelled.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// copyLimited copies src to dst, failing if more than limit bytes are read.
func copyLimited(dst io.Writer, src io.Reader, limit int64) error {
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("plugin exceeds maximum size of %d bytes", limit)
	}
	return nil
}

// installOptions carries internal install parameters.
type installOptions struct {
	source      string
	requireSHA  bool
	requireHTTP bool
	limit       int64
}

// InstallFromURL installs a plugin binary from a URL.
func (s *Store) InstallFromURL(ctx context.Context, name, url, expectedSHA, version, description string, pluginType PluginType) (Plugin, error) {
	return s.installFromURL(ctx, name, url, expectedSHA, version, description, pluginType, installOptions{source: url})
}

func (s *Store) installFromURL(ctx context.Context, name, url, expectedSHA, version, description string, pluginType PluginType, opts installOptions) (Plugin, error) {
	if err := ValidateName(name); err != nil {
		return Plugin{}, err
	}
	if pluginType == "" {
		pluginType = TypeExecutable
	}
	if pluginType != TypeExecutable && pluginType != TypeWasm {
		return Plugin{}, fmt.Errorf("invalid plugin type %q", pluginType)
	}
	if url == "" {
		return Plugin{}, fmt.Errorf("install url is required")
	}
	if opts.requireHTTP && !isHTTPURL(url) {
		return Plugin{}, fmt.Errorf("plugin %q from remote marketplace must use an http:// or https:// url", name)
	}
	if opts.requireSHA && expectedSHA == "" {
		return Plugin{}, fmt.Errorf("plugin %q has no sha256 checksum in marketplace entry; refusing to install", name)
	}
	limit := opts.limit
	if limit <= 0 {
		limit = maxDownloadBytes
	}
	if err := s.Ensure(); err != nil {
		return Plugin{}, err
	}

	tmp, err := os.CreateTemp(s.PluginsDir(), name+"-tmp-")
	if err != nil {
		return Plugin{}, fmt.Errorf("create temp: %w", err)
	}

	cleaned := false
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if cleaned {
			return
		}
		_ = os.Remove(tmp.Name())
	}()

	hasher := sha256.New()
	writer := io.MultiWriter(tmp, hasher)

	if isHTTPURL(url) {
		client := newDownloadClient()
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		// Cover the header phase too; the idle reader takes over for the body.
		hdrTimer := time.AfterFunc(downloadIdleTimeout, cancel)
		defer hdrTimer.Stop()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return Plugin{}, fmt.Errorf("build request: %w", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return Plugin{}, fmt.Errorf("download plugin: %w", err)
		}
		hdrTimer.Stop()
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return Plugin{}, fmt.Errorf("download plugin: status %s", resp.Status)
		}
		body := newIdleReader(resp.Body, downloadIdleTimeout, cancel)
		defer body.stop()
		if err := copyLimited(writer, body, limit); err != nil {
			return Plugin{}, fmt.Errorf("download plugin: %w", err)
		}
	} else {
		path, err := localPath(url)
		if err != nil {
			return Plugin{}, err
		}
		src, err := openRegularFile(path)
		if err != nil {
			return Plugin{}, fmt.Errorf("open plugin: %w", err)
		}
		copyErr := copyLimited(writer, contextReader{ctx, src}, limit)
		// Close src before commitInstall so reinstalling from the live
		// destination path succeeds on Windows.
		closeErr := src.Close()
		if copyErr != nil {
			return Plugin{}, fmt.Errorf("copy plugin: %w", copyErr)
		}
		if closeErr != nil {
			return Plugin{}, fmt.Errorf("close plugin: %w", closeErr)
		}
	}

	if err := tmp.Sync(); err != nil {
		return Plugin{}, fmt.Errorf("finalize plugin: %w", err)
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return Plugin{}, fmt.Errorf("finalize plugin: %w", err)
	}
	if expectedSHA != "" {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(actual, expectedSHA) {
			return Plugin{}, fmt.Errorf("checksum mismatch: expected %s got %s", expectedSHA, actual)
		}
	}

	dest := s.PluginPath(name, pluginType)
	source := opts.source
	if source == "" {
		source = url
	}
	plugin := Plugin{
		Name:        name,
		Version:     version,
		Description: description,
		Source:      source,
		InstalledAt: time.Now().UTC(),
		Path:        dest,
		Type:        pluginType,
	}

	cleaned = true // commitInstall owns the staged file from here on
	if err := s.commitInstall(ctx, tmp.Name(), plugin); err != nil {
		_ = os.Remove(tmp.Name())
		return Plugin{}, err
	}
	return plugin, nil
}

// InstallFromMarketplace installs a plugin using configured marketplaces.
// A sha256 checksum is mandatory for marketplace entries.
func (s *Store) InstallFromMarketplace(ctx context.Context, name, marketplaceName string) (Plugin, error) {
	marketplace, entry, err := s.ResolveMarketplacePlugin(ctx, name, marketplaceName)
	if err != nil {
		return Plugin{}, err
	}

	pluginType := entry.Type
	if pluginType == "" {
		pluginType = TypeExecutable
	}

	return s.installFromURL(ctx, name, entry.URL, entry.SHA256, entry.Version, entry.Description, pluginType, installOptions{
		source:      fmt.Sprintf("%s (%s)", marketplace.Name, entry.URL),
		requireSHA:  true,
		requireHTTP: isHTTPURL(marketplace.URL),
	})
}

func copyFile(srcPath, destPath string, mode os.FileMode) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}

	dest, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer func() { _ = dest.Close() }()

	if _, err := io.Copy(dest, src); err != nil {
		return err
	}
	return dest.Sync()
}
