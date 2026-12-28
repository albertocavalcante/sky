package bazeldebug

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/albertocavalcante/dap-go/pathmap"
	"github.com/google/go-dap"
)

// PathResolverConfig configures a POSIX Bazel path resolver.
type PathResolverConfig struct {
	WorkspaceRoot         string
	OutputBase            string
	OutputBaseProvisional bool
	SubstitutePath        []pathmap.Rule
	RepoMappings          map[string]string
}

type externalRepoEntry struct {
	name           string
	serverDirs     []string // lexical and resolved <output_base>/external/<name>
	targetLexical  string
	targetResolved string
}

// PathResolver translates POSIX editor paths to one-or-more Bazel server
// candidate paths (and vice versa) across explicit rules, main-workspace
// lexical/symlinked paths, and dynamic <output_base>/external/* Bzlmod repos.
type PathResolver struct {
	mu     sync.RWMutex
	scanID uint64 // invalidates in-flight scans when a new scan or base supersedes them

	wsLexical  string
	wsResolved string

	outputBase            string
	outputBaseResolved    string
	outputBaseProvisional bool

	substitute   *pathmap.Mapper
	repoMappings map[string]string   // normalized repo dir name -> cleaned local dir
	externals    []externalRepoEntry // immutable after publication, replaced on rescan
}

// NewPathResolver initializes a PathResolver and performs an initial scan of
// <output_base>/external/* when an output base is known.
func NewPathResolver(cfg PathResolverConfig) *PathResolver {
	wsLex := ""
	wsRes := ""
	if strings.TrimSpace(cfg.WorkspaceRoot) != "" {
		wsLex = absoluteWorkspace(cfg.WorkspaceRoot)
		wsRes = evalSymlinksBestEffort(wsLex)
	}

	outBase := ""
	outRes := ""
	if strings.TrimSpace(cfg.OutputBase) != "" {
		outBase = filepath.Clean(cfg.OutputBase)
		outRes = evalSymlinksBestEffort(outBase)
	}

	repoMap := make(map[string]string, len(cfg.RepoMappings))
	for k, v := range cfg.RepoMappings {
		nk := strings.TrimPrefix(strings.TrimSpace(k), "@")
		nv := strings.TrimSpace(v)
		if nk != "" && nv != "" {
			repoMap[nk] = filepath.Clean(nv)
		}
	}

	r := &PathResolver{
		wsLexical:             wsLex,
		wsResolved:            wsRes,
		outputBase:            outBase,
		outputBaseResolved:    outRes,
		outputBaseProvisional: cfg.OutputBaseProvisional,
		substitute:            pathmap.New(cfg.SubstitutePath...),
		repoMappings:          repoMap,
	}
	if r.outputBase != "" {
		_ = r.ScanExternalRepos()
	}
	return r
}

func absoluteWorkspace(root string) string {
	if abs, err := filepath.Abs(root); err == nil {
		return abs
	}
	return filepath.Clean(root)
}

// IsSyntheticPath reports whether p is a Bazel virtual/synthetic Starlark path
// (such as /DEFAULT.WORKSPACE or <builtin>) that does not map to a real file.
func IsSyntheticPath(p string) bool {
	if p == "" {
		return false
	}
	if p == "/DEFAULT.WORKSPACE" || p == "DEFAULT.WORKSPACE" || strings.HasPrefix(p, "/DEFAULT.WORKSPACE.") {
		return true
	}
	return strings.HasPrefix(p, "<") && strings.HasSuffix(p, ">")
}

// DiscoverProvisionalOutputBase inspects lock-free convenience symlinks
// (bazel-bin, bazel-out, bazel-<workspace>) in workspaceRoot without ever
// running `bazel info`. It returns the inferred output_base (if any) and a
// diagnostic warning string whenever provisional discovery or symlink conflict
// is detected.
func DiscoverProvisionalOutputBase(workspaceRoot string) (outputBase string, warning string) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return "", ""
	}
	wsLex := absoluteWorkspace(workspaceRoot)
	wsRes := evalSymlinksBestEffort(wsLex)

	linkNames := []string{"bazel-out", "bazel-bin"}
	if base := filepath.Base(wsLex); base != "" && base != "." && base != "/" {
		linkNames = append(linkNames, "bazel-"+base)
	}
	if base := filepath.Base(wsRes); base != "" && base != "." && base != "/" && base != filepath.Base(wsLex) {
		linkNames = append(linkNames, "bazel-"+base)
	}

	type foundLink struct {
		name       string
		outputBase string
	}
	var found []foundLink
	uniqueBases := make(map[string]struct{})

	for _, name := range linkNames {
		linkPath := filepath.Join(wsLex, name)
		fi, err := os.Lstat(linkPath)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(linkPath)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(wsLex, target)
		}
		target = filepath.Clean(target)
		base := extractOutputBaseFromExecroot(target)
		if base == "" {
			if resolved, err := filepath.EvalSymlinks(linkPath); err == nil {
				base = extractOutputBaseFromExecroot(resolved)
			}
		}
		if base == "" {
			continue
		}
		found = append(found, foundLink{name: name, outputBase: base})
		uniqueBases[base] = struct{}{}
	}

	if len(found) == 0 {
		return "", ""
	}

	chosen := found[0].outputBase
	if len(uniqueBases) > 1 {
		details := make([]string, 0, len(found))
		for _, f := range found {
			details = append(details, fmt.Sprintf("%s -> %s", f.name, f.outputBase))
		}
		return chosen, fmt.Sprintf(
			"Conflicting bazel-* symlinks (%s). Using %s provisionally. Set outputBase to resolve external breakpoints.",
			strings.Join(details, ", "),
			chosen,
		)
	}

	return chosen, fmt.Sprintf(
		"Using provisional output base %s from %s. Set outputBase to pin the intended directory.",
		chosen,
		found[0].name,
	)
}

func extractOutputBaseFromExecroot(p string) string {
	const marker = "/execroot/"
	idx := strings.LastIndex(p, marker)
	if idx <= 0 {
		return ""
	}
	return filepath.Clean(p[:idx])
}

// OutputBase returns the currently configured output_base and whether it is provisional.
func (r *PathResolver) OutputBase() (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.outputBase, r.outputBaseProvisional
}

// ScanExternalRepos scans <output_base>/external/* symlinks and top-level
// directories so one-to-many external repo overrides resolve dynamically.
func (r *PathResolver) ScanExternalRepos() error {
	r.mu.Lock()
	r.scanID++
	id, outLex, outRes := r.scanID, r.outputBase, r.outputBaseResolved
	r.mu.Unlock()

	scanned, err := scanExternalRepos(outLex, outRes)
	r.mu.Lock()
	if id == r.scanID {
		// Missing or unreadable directories must also retire old mappings.
		r.externals = scanned
	}
	r.mu.Unlock()
	return err
}

func scanExternalRepos(outLex, outRes string) ([]externalRepoEntry, error) {
	if outLex == "" {
		return nil, nil
	}
	extRoot := filepath.Join(outLex, "external")
	entries, err := os.ReadDir(extRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	scanned := make([]externalRepoEntry, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		serverLex := filepath.Join(outLex, "external", name)
		serverDirs := []string{serverLex}
		if outRes != "" && outRes != outLex {
			serverDirs = append(serverDirs, filepath.Join(outRes, "external", name))
		}

		mode := ent.Type()
		var targetLex, targetRes string
		if mode&os.ModeSymlink != 0 {
			rawTarget, rerr := os.Readlink(serverLex)
			if rerr == nil {
				if !filepath.IsAbs(rawTarget) {
					rawTarget = filepath.Join(extRoot, rawTarget)
				}
				targetLex = filepath.Clean(rawTarget)
			}
			if res, rerr := filepath.EvalSymlinks(serverLex); rerr == nil {
				targetRes = filepath.Clean(res)
			} else if targetLex != "" {
				targetRes = evalSymlinksBestEffort(targetLex)
			}
		} else if ent.IsDir() {
			targetLex = serverLex
			targetRes = evalSymlinksBestEffort(serverLex)
		} else {
			continue
		}

		if targetLex == "" && targetRes == "" {
			continue
		}
		scanned = append(scanned, externalRepoEntry{
			name:           name,
			serverDirs:     serverDirs,
			targetLexical:  targetLex,
			targetResolved: targetRes,
		})
	}

	sort.Slice(scanned, func(i, j int) bool {
		return scanned[i].name < scanned[j].name
	})

	return scanned, nil
}

// Build a complete replacement outside the resolver and adapter locks.
type outputBaseSnapshot struct {
	lexical   string
	resolved  string
	externals []externalRepoEntry
}

func loadOutputBase(base string) outputBaseSnapshot {
	base = filepath.Clean(base)
	resolved := evalSymlinksBestEffort(base)
	externals, _ := scanExternalRepos(base, resolved)
	return outputBaseSnapshot{lexical: base, resolved: resolved, externals: externals}
}

// UpdateOutputBase explicitly sets a non-provisional base and refreshes its mappings.
func (r *PathResolver) UpdateOutputBase(newOutputBase string) bool {
	if strings.TrimSpace(newOutputBase) == "" {
		return false
	}
	return r.installOutputBase(loadOutputBase(newOutputBase), false)
}

// previewOutputBase lets a first stack read sources using the base it
// discovered. Share only immutable configuration. Publishing that base to
// other workers must wait until the caller rechecks the stop epoch.
func (r *PathResolver) previewOutputBase(next outputBaseSnapshot) *PathResolver {
	if r == nil || next.lexical == "" {
		return r
	}
	return &PathResolver{
		wsLexical: r.wsLexical, wsResolved: r.wsResolved,
		substitute: r.substitute, repoMappings: r.repoMappings,
		outputBase: next.lexical, outputBaseResolved: next.resolved,
		externals: next.externals,
	}
}

func (r *PathResolver) installOutputBase(next outputBaseSnapshot, observed bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	// A concurrent observation or explicit update may have pinned the base
	// while the filesystem scan was running.
	if observed && r.outputBase != "" && !r.outputBaseProvisional {
		return false
	}
	if observed && r.outputBaseResolved == next.resolved {
		// A matching observation confirms the existing lexical path. Do not
		// overwrite a concurrent refresh of this same base's repositories.
		r.outputBaseProvisional = false
		return false
	}
	changed := r.outputBase != next.lexical || r.outputBaseResolved != next.resolved
	r.scanID++
	r.outputBase = next.lexical
	r.outputBaseResolved = next.resolved
	r.outputBaseProvisional = false
	r.externals = next.externals
	return changed
}

func (r *PathResolver) prepareObservation(serverPath string) (outputBaseSnapshot, bool) {
	if IsSyntheticPath(serverPath) || !filepath.IsAbs(serverPath) {
		return outputBaseSnapshot{}, false
	}
	if base, provisional := r.OutputBase(); base != "" && !provisional {
		return outputBaseSnapshot{}, false
	}
	clean := filepath.Clean(serverPath)
	base, rest, found := strings.Cut(clean, "/external/")
	repo, _, hasFile := strings.Cut(rest, "/")
	if !found || base == "" || !hasFile {
		return outputBaseSnapshot{}, false
	}
	// A package named external inside the workspace is not evidence of
	// Bazel's output base. Compare the parent, not an override's symlink target.
	if _, ok := matchSubpath(clean, r.wsLexical); ok {
		return outputBaseSnapshot{}, false
	}
	if _, ok := matchSubpath(clean, r.wsResolved); ok {
		return outputBaseSnapshot{}, false
	}
	if _, ok := matchSubpath(evalSymlinksBestEffort(base), r.wsResolved); ok {
		return outputBaseSnapshot{}, false
	}
	// A path alone cannot distinguish Bazel from an unrelated vendor
	// tree. Only confirm a locally visible output base with an execroot
	// and the named repository. Remote layouts need an explicit mapping.
	if info, err := os.Stat(filepath.Join(base, "execroot")); err != nil || !info.IsDir() {
		return outputBaseSnapshot{}, false
	}
	next := loadOutputBase(base)
	for _, ext := range next.externals {
		if ext.name == repo {
			if info, err := os.Stat(filepath.Join(base, "external", repo)); err == nil && info.IsDir() {
				return next, true
			}
			break
		}
	}
	return outputBaseSnapshot{}, false
}

// ObserveServerPath can recover an unknown or provisional output base from
// an external repository path. A confirmed or explicit base stays pinned.
func (r *PathResolver) ObserveServerPath(serverPath string) (newOutputBase string, changed bool) {
	next, ok := r.prepareObservation(serverPath)
	if ok && r.installOutputBase(next, true) {
		return next.lexical, true
	}
	return "", false
}

// MissingOutputBaseFor reports when a configured external repository cannot
// be expanded because no output base is known.
func (r *PathResolver) MissingOutputBaseFor(clientPath string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.outputBase != "" {
		return false
	}
	client := filepath.Clean(clientPath)
	resolved := evalSymlinksBestEffort(client)
	for _, dir := range r.repoMappings {
		if _, ok := matchSubpath(client, dir); ok {
			return true
		}
		if _, ok := matchSubpath(resolved, evalSymlinksBestEffort(dir)); ok {
			return true
		}
	}
	return false
}

// ToServerCandidates expands a client-side POSIX file path into all ordered,
// deduplicated Bazel server path candidates that may match Bazel's exact-string
// Location.path check.
func (r *PathResolver) ToServerCandidates(clientPath string) []string {
	if clientPath == "" || IsSyntheticPath(clientPath) {
		return nil
	}

	cLex := filepath.Clean(clientPath)
	cRes := evalSymlinksBestEffort(cLex)

	r.mu.RLock()
	wsLex := r.wsLexical
	wsRes := r.wsResolved
	outLex := r.outputBase
	outRes := r.outputBaseResolved
	repoMappings := r.repoMappings
	externals := r.externals
	r.mu.RUnlock()

	var out []string
	seen := make(map[string]struct{})
	add := func(p string) {
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		// A scanned or fallback alias must not let this file claim a
		// breakpoint whose explicit reverse mapping opens a different file.
		if local := r.explicitClientPath(p, outLex, outRes); local != "" &&
			local != cLex && local != cRes && evalSymlinksBestEffort(local) != cRes {
			return
		}
		out = append(out, p)
	}

	// 1. Explicit substitutePath rules (highest priority).
	addSubstitution := func(mapped string) {
		add(mapped)
		if outLex == "" || outRes == "" {
			return
		}
		if rel, ok := matchSubpath(mapped, filepath.Join(outLex, "external")); ok {
			add(filepath.Join(outRes, "external", rel))
		}
		if rel, ok := matchSubpath(mapped, filepath.Join(outRes, "external")); ok {
			add(filepath.Join(outLex, "external", rel))
		}
	}
	if mapped := r.substitute.ToServer(cLex); mapped != cLex {
		addSubstitution(mapped)
	}
	if cRes != "" && cRes != cLex {
		if mapped := r.substitute.ToServer(cRes); mapped != cRes {
			addSubstitution(mapped)
		}
	}

	// 2. Explicit repoMappings (sorted deterministically for stable output).
	if outLex != "" && len(repoMappings) > 0 {
		repoNames := make([]string, 0, len(repoMappings))
		for k := range repoMappings {
			repoNames = append(repoNames, k)
		}
		sort.Strings(repoNames)
		for _, repo := range repoNames {
			localDir := repoMappings[repo]
			localRes := evalSymlinksBestEffort(localDir)
			if rel, ok := matchSubpath(cLex, localDir); ok {
				add(filepath.Join(outLex, "external", repo, rel))
				if outRes != "" && outRes != outLex {
					add(filepath.Join(outRes, "external", repo, rel))
				}
			}
			if cRes != "" {
				if rel, ok := matchSubpath(cRes, localRes); ok {
					add(filepath.Join(outLex, "external", repo, rel))
					if outRes != "" && outRes != outLex {
						add(filepath.Join(outRes, "external", repo, rel))
					}
				}
			}
		}
	}

	// 3. Main-workspace lexical + EvalSymlinks-resolved root candidates.
	if wsLex != "" {
		if rel, ok := matchSubpath(cLex, wsLex); ok {
			add(filepath.Join(wsLex, rel))
			if wsRes != "" && wsRes != wsLex {
				add(filepath.Join(wsRes, rel))
			}
		}
	}
	if wsRes != "" {
		if rel, ok := matchSubpath(cLex, wsRes); ok {
			if wsLex != "" {
				add(filepath.Join(wsLex, rel))
			}
			add(filepath.Join(wsRes, rel))
		}
		if cRes != "" {
			if rel, ok := matchSubpath(cRes, wsRes); ok {
				if wsLex != "" {
					add(filepath.Join(wsLex, rel))
				}
				add(filepath.Join(wsRes, rel))
			}
		}
	}
	// Preserve resolved in-workspace symlink targets as distinct server candidates.
	if cRes != "" && cRes != cLex && len(out) > 0 {
		add(cRes)
	}

	// 4. Dynamic <output_base>/external/* scan (returns ALL matching entries for
	// one-to-many checkouts and nested overrides).
	for _, ext := range externals {
		if rel, ok := matchSubpath(cLex, ext.targetLexical); ok {
			for _, sd := range ext.serverDirs {
				add(filepath.Join(sd, rel))
			}
		}
		if cRes != "" && ext.targetResolved != "" {
			if rel, ok := matchSubpath(cRes, ext.targetResolved); ok {
				for _, sd := range ext.serverDirs {
					add(filepath.Join(sd, rel))
				}
			}
		}
		if ext.targetResolved != "" {
			if rel, ok := matchSubpath(cLex, ext.targetResolved); ok {
				for _, sd := range ext.serverDirs {
					add(filepath.Join(sd, rel))
				}
			}
		}
	}

	// 5. Fallback: include lexical and resolved path directly.
	if len(out) == 0 {
		add(cLex)
		if cRes != "" && cRes != cLex {
			add(cRes)
		}
	}
	return out
}

// explicitClientPath gives both directions the same precedence. The output
// base and its resolved path refer to the same external repositories.
func (r *PathResolver) explicitClientPath(server, outLex, outRes string) string {
	if mapped := r.substitute.ToClient(server); mapped != server {
		return mapped
	}
	for _, base := range uniqueNonEmpty(outLex, outRes) {
		rel, ok := matchSubpath(server, filepath.Join(base, "external"))
		if !ok {
			continue
		}
		if outLex != outRes {
			other := outLex
			if base == outLex {
				other = outRes
			}
			alias := filepath.Join(other, "external", rel)
			if mapped := r.substitute.ToClient(alias); mapped != alias {
				return mapped
			}
		}
		repo, file, _ := strings.Cut(rel, "/")
		if local, ok := r.repoMappings[repo]; ok {
			return filepath.Join(local, file)
		}
	}
	return ""
}

// ToClient maps a Bazel server path back to the client/editor path space.
func (r *PathResolver) ToClient(serverPath string) string {
	if serverPath == "" || IsSyntheticPath(serverPath) {
		return serverPath
	}

	sClean := filepath.Clean(serverPath)
	r.mu.RLock()
	wsLex := r.wsLexical
	wsRes := r.wsResolved
	outLex := r.outputBase
	outRes := r.outputBaseResolved
	externals := r.externals
	r.mu.RUnlock()

	if mapped := r.explicitClientPath(sClean, outLex, outRes); mapped != "" {
		return mapped
	}

	// Dynamic <output_base>/external/* (longest serverDir prefix wins).
	bestLen := -1
	bestTarget := ""
	for _, ext := range externals {
		target := ext.targetResolved
		if target == "" {
			target = ext.targetLexical
		}
		if target == "" {
			continue
		}
		for _, sd := range ext.serverDirs {
			if rel, ok := matchSubpath(sClean, sd); ok && len(sd) > bestLen {
				bestLen = len(sd)
				bestTarget = filepath.Join(target, rel)
			}
		}
	}
	if bestTarget != "" {
		sClean = bestTarget
	}

	// Main-workspace mapping back to lexical workspace root.
	if wsLex != "" && wsRes != "" && wsLex != wsRes {
		if rel, ok := matchSubpath(sClean, wsRes); ok {
			return filepath.Join(wsLex, rel)
		}
	}

	return sClean
}

// Only editor-provided roots grant access to local source. A path reported
// by Bazel or inferred from its output base does not authorize another root.
func (r *PathResolver) sourceRoot(serverPath string) (dir, name string) {
	local := r.ToClient(serverPath)
	roots := []string{r.wsLexical, r.wsResolved}
	for _, rule := range r.substitute.Rules() {
		roots = append(roots, rule.Client)
	}
	for _, mapped := range r.repoMappings {
		roots = append(roots, mapped)
	}
	for _, root := range roots {
		if !filepath.IsAbs(root) || len(root) <= len(dir) {
			continue
		}
		if rel, ok := matchSubpath(local, root); ok && filepath.IsLocal(rel) {
			dir, name = root, rel
		}
	}
	return dir, name
}

// ToClientSource checks for a regular file inside an editor-provided
// root at resolution time. The editor may open that path later, so this
// result does not establish file identity for a subsequent read.
func (r *PathResolver) ToClientSource(serverPath string) *dap.Source {
	if serverPath == "" {
		return nil
	}
	src := &dap.Source{Name: path.Base(serverPath), PresentationHint: "deemphasize"}
	if IsSyntheticPath(serverPath) {
		return src
	}
	src.Origin = "Source unavailable. Check workspaceRoot, substitutePath or repoMappings."
	dir, name := r.sourceRoot(serverPath)
	if dir == "" {
		return src
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return src
	}
	defer func() { _ = root.Close() }()
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return src
	}
	return &dap.Source{Name: filepath.Base(name), Path: filepath.Join(dir, name)}
}

func matchSubpath(candidate, root string) (string, bool) {
	if candidate == "" || root == "" {
		return "", false
	}
	c := filepath.Clean(candidate)
	r := filepath.Clean(root)
	if c == r {
		return "", true
	}
	prefix := r
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if strings.HasPrefix(c, prefix) {
		return c[len(prefix):], true
	}
	return "", false
}

func evalSymlinksBestEffort(p string) string {
	if p == "" {
		return ""
	}
	if res, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(res)
	}
	// Walk up to the deepest existing ancestor so non-existent files under a
	// symlinked directory (e.g. macOS /var -> /private/var) still resolve.
	dir := p
	var tail []string
	for {
		parent := filepath.Dir(dir)
		if parent == dir {
			return filepath.Clean(p)
		}
		tail = append(tail, filepath.Base(dir))
		dir = parent
		if res, err := filepath.EvalSymlinks(dir); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, res)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

func uniqueNonEmpty(vals ...string) []string {
	var out []string
	seen := make(map[string]struct{}, len(vals))
	for _, v := range vals {
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
