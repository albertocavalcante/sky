package bazeldebug

import (
	"context"
	"fmt"
	"maps"
	"math"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/google/go-dap"
)

type wireLoc struct {
	path string
	line uint32
}

type bpMember struct {
	clientPath string
	bpID       int
	respLine   int
}

type clientBPEntry struct {
	id         int
	clientPath string
	line1      uint32
	respLine   int
	candidates []string
}

type bpSnapshot struct {
	revision  uint64
	byWireLoc map[wireLoc][]bpMember
}

// A pause may arrive while a replacement is on the wire. Keep the two
// possible memberships and consult this exact publication's result when
// the outbox delivers the stop, even if later requests have completed.
type breakpointHit struct {
	previous []bpMember
	retained []bpMember
	accepted *atomic.Bool
}

func (hit breakpointHit) members() []bpMember {
	if hit.accepted != nil && hit.accepted.Load() {
		return hit.retained
	}
	return hit.previous
}

// A hit confirms one logical breakpoint at one server location. A change
// of output base can keep the ID while replacing the location.
type bpObservation struct {
	id  int
	loc wireLoc
}

type bpPublication struct {
	snapshot *bpSnapshot
	accepted *atomic.Bool
	hits     map[bpObservation]bool
}

// BreakpointCoordinator serializes all breakpoint mutations and whole-set
// publications to Bazel behind bpMu with a monotonic revision counter and an
// immutable wire-acknowledged snapshot for exact HIT_BREAKPOINT attribution.
type BreakpointCoordinator struct {
	bpMu          sync.Mutex
	resolver      *PathResolver
	client        *Client
	linesStartAt1 bool

	nextBPID     int
	revision     uint64
	byClientFile map[string][]clientBPEntry

	hitMu     sync.Mutex
	acked     *bpSnapshot
	pending   *bpPublication
	confirmed map[bpObservation]bool
}

// NewBreakpointCoordinator creates a BreakpointCoordinator backed by resolver
// and client.
func NewBreakpointCoordinator(resolver *PathResolver, client *Client, linesStartAt1 bool) *BreakpointCoordinator {
	c := &BreakpointCoordinator{
		resolver:      resolver,
		client:        client,
		linesStartAt1: linesStartAt1,
		byClientFile:  make(map[string][]clientBPEntry),
		confirmed:     make(map[bpObservation]bool),
	}
	c.acked = &bpSnapshot{}
	return c
}

// SetFileBreakpoints validates, expands, deduplicates, merges, and publishes
// the whole breakpoint set atomically to Bazel.
//
// Ordering invariant:
//  1. Validate unsupported fields (condition, hitCondition, logMessage) FIRST.
//  2. Expand server candidates via PathResolver SECOND.
//  3. Resolve intra-file duplicates and cross-file shared (serverPath, line)
//     membership THIRD.
func (c *BreakpointCoordinator) SetFileBreakpoints(
	ctx context.Context,
	clientPath string,
	requested []dap.SourceBreakpoint,
) ([]dap.Breakpoint, error) {
	c.bpMu.Lock()
	defer c.bpMu.Unlock()

	resp := make([]dap.Breakpoint, len(requested))

	// Stage 1: Validate synthetic path and per-breakpoint unsupported fields FIRST.
	if IsSyntheticPath(clientPath) {
		for i, sbp := range requested {
			c.nextBPID++
			resp[i] = dap.Breakpoint{
				Id:       c.nextBPID,
				Verified: false,
				Line:     sbp.Line,
				Message:  fmt.Sprintf("cannot set breakpoints on synthetic Bazel path %q", clientPath),
			}
		}
		return resp, nil
	}

	type validatedItem struct {
		idx      int
		id       int
		line1    uint32
		respLine int
	}

	valid := make([]validatedItem, 0, len(requested))
	previousIDs := make(map[uint32]int)
	for _, old := range c.byClientFile[clientPath] {
		previousIDs[old.line1] = old.id
	}
	for i, sbp := range requested {
		c.nextBPID++
		bpID := c.nextBPID

		line1 := c.clientToOneBased(sbp.Line)
		if line1 == 0 {
			resp[i] = dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Line:     sbp.Line,
				Message:  "breakpoint line is outside the range supported by Bazel",
			}
			continue
		}
		if sbp.Condition != "" {
			resp[i] = dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Line:     sbp.Line,
				Message:  "conditional breakpoints are not supported by the Bazel debugger",
			}
			continue
		}
		if sbp.HitCondition != "" {
			resp[i] = dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Line:     sbp.Line,
				Message:  "hit count breakpoints are not supported by Bazel Starlark debugger",
			}
			continue
		}
		if sbp.LogMessage != "" {
			resp[i] = dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Line:     sbp.Line,
				Message:  "logpoints are not supported by Bazel Starlark debugger",
			}
			continue
		}

		if sbp.Column != 0 {
			resp[i] = dap.Breakpoint{
				Id:       bpID,
				Verified: false,
				Line:     sbp.Line,
				Message:  "column breakpoints are not supported by the Bazel debugger",
			}
			continue
		}

		if id, ok := previousIDs[line1]; ok {
			bpID = id
			delete(previousIDs, line1)
		}
		valid = append(valid, validatedItem{
			idx:      i,
			id:       bpID,
			line1:    line1,
			respLine: sbp.Line,
		})
	}

	// Stage 2: Expand candidates SECOND.
	candidates := c.resolver.ToServerCandidates(clientPath)
	missingBase := c.resolver.MissingOutputBaseFor(clientPath)

	// Stage 3: Resolve intra-file duplicates on resolved (serverPath, line) THIRD.
	fileEntries := make([]clientBPEntry, 0, len(valid))
	seenFileLocs := make(map[wireLoc]struct{})

	for _, item := range valid {
		if len(candidates) == 0 {
			resp[item.idx] = dap.Breakpoint{
				Id:       item.id,
				Verified: false,
				Line:     item.respLine,
				Message:  fmt.Sprintf("unable to resolve path %q for Bazel", clientPath),
			}
			continue
		}

		uniqueCands := make([]string, 0, len(candidates))
		for _, cand := range candidates {
			wl := wireLoc{path: cand, line: item.line1}
			if _, dup := seenFileLocs[wl]; dup {
				continue
			}
			seenFileLocs[wl] = struct{}{}
			uniqueCands = append(uniqueCands, cand)
		}

		if len(uniqueCands) == 0 {
			resp[item.idx] = dap.Breakpoint{
				Id:       item.id,
				Verified: false,
				Line:     item.respLine,
				Message:  "duplicate breakpoint on line",
			}
			continue
		}

		fileEntries = append(fileEntries, clientBPEntry{
			id:         item.id,
			clientPath: clientPath,
			line1:      item.line1,
			respLine:   item.respLine,
			candidates: uniqueCands,
		})
		message := "Sent to Bazel, waiting for a hit"
		if missingBase {
			message = "Set outputBase to enable breakpoints in this repoMappings directory"
		}
		resp[item.idx] = dap.Breakpoint{
			Id:       item.id,
			Verified: false,
			Message:  message,
			Line:     item.respLine,
			Source:   &dap.Source{Path: clientPath},
		}
	}

	prevEntries, hadPrev := c.byClientFile[clientPath]
	if len(fileEntries) == 0 {
		delete(c.byClientFile, clientPath)
	} else {
		c.byClientFile[clientPath] = fileEntries
	}

	if err := c.publishLocked(ctx); err != nil {
		// Preserve the last acknowledged intent. If Bazel may have applied
		// the change, the client has already retired the session.
		if hadPrev {
			c.byClientFile[clientPath] = prevEntries
		} else {
			delete(c.byClientFile, clientPath)
		}
		return nil, err
	}

	c.hitMu.Lock()
	verified := make(map[int]bool)
	for hit := range c.confirmed {
		verified[hit.id] = true
	}
	for i := range resp {
		if resp[i].Source != nil && verified[resp[i].Id] {
			resp[i].Verified = true
			if !missingBase {
				resp[i].Message = ""
			}
		}
	}
	c.hitMu.Unlock()
	return resp, nil
}

// Republish re-expands all active client breakpoints using the current
// PathResolver state and publishes the updated whole set to Bazel.
func (c *BreakpointCoordinator) Republish(ctx context.Context) error {
	c.bpMu.Lock()
	defer c.bpMu.Unlock()

	if len(c.byClientFile) == 0 {
		return nil
	}
	previous := maps.Clone(c.byClientFile)
	for clientPath, entries := range c.byClientFile {
		cands := c.resolver.ToServerCandidates(clientPath)
		if len(cands) == 0 {
			continue
		}
		updated := make([]clientBPEntry, len(entries))
		for i, e := range entries {
			e.candidates = append([]string(nil), cands...)
			updated[i] = e
		}
		c.byClientFile[clientPath] = updated
	}
	if err := c.publishLocked(ctx); err != nil {
		c.byClientFile = previous
		return err
	}
	return nil
}

// AttributeHit records the location in wire order without waiting for
// publication. Only acknowledged breakpoints are eligible for a hit.
func (c *BreakpointCoordinator) AttributeHit(loc *ProtoLocation) breakpointHit {
	if loc == nil {
		return breakpointHit{}
	}
	c.hitMu.Lock()
	defer c.hitMu.Unlock()
	wl := wireLoc{path: loc.Path, line: loc.LineNumber}
	hit := breakpointHit{previous: c.acked.byWireLoc[wl]}
	for _, member := range hit.previous {
		c.confirmed[bpObservation{member.bpID, wl}] = true
	}
	if p := c.pending; p != nil {
		// A later acknowledgement cannot prove the server had applied
		// the replacement when it stopped. Only credit IDs present in
		// both sets. A rejected replacement leaves the old IDs intact.
		hit.accepted = p.accepted
		active := make(map[int]bool, len(hit.previous))
		for _, member := range hit.previous {
			active[member.bpID] = true
		}
		for _, member := range p.snapshot.byWireLoc[wl] {
			if active[member.bpID] {
				hit.retained = append(hit.retained, member)
				p.hits[bpObservation{member.bpID, wl}] = true
			}
		}
	}
	return hit
}

// AckedRevision returns the revision number of the latest wire-acknowledged
// breakpoint snapshot.
func (c *BreakpointCoordinator) AckedRevision() uint64 {
	c.hitMu.Lock()
	defer c.hitMu.Unlock()
	return c.acked.revision
}

func (c *BreakpointCoordinator) publishLocked(ctx context.Context) error {
	c.revision++
	rev := c.revision

	snap := c.buildSnapshotLocked(rev)
	wireBPs := flattenSnapshot(snap)

	req := &DebugRequest{
		SetBreakpoints: &SetBreakpointsRequest{
			Breakpoints: wireBPs,
		},
	}

	publication := &bpPublication{snapshot: snap, accepted: new(atomic.Bool), hits: make(map[bpObservation]bool)}
	c.hitMu.Lock()
	// Carry evidence forward only for locations still owned by the
	// same ID. AttributeHit updates both sets until Bazel replies.
	for loc, members := range snap.byWireLoc {
		for _, member := range members {
			hit := bpObservation{member.bpID, loc}
			if c.confirmed[hit] {
				publication.hits[hit] = true
			}
		}
	}
	c.pending = publication
	c.hitMu.Unlock()
	ev, err := c.client.CallWithWireHook(ctx, req, func(respEv *DebugEvent) {
		// Commit the immutable snapshot synchronously on actorLoop at the exact
		// wire position of SetBreakpointsResponse.
		c.hitMu.Lock()
		if respEv.Error == nil {
			c.acked = snap
			c.confirmed = publication.hits
			publication.accepted.Store(true)
		}
		c.pending = nil
		c.hitMu.Unlock()
	})
	if err != nil {
		c.hitMu.Lock()
		c.pending = nil
		c.hitMu.Unlock()
		return err
	}
	if ev.Error != nil {
		return fmt.Errorf("bazel SetBreakpoints failed: %s", ev.Error.Message)
	}
	return nil
}

func (c *BreakpointCoordinator) buildSnapshotLocked(rev uint64) *bpSnapshot {
	byLoc := make(map[wireLoc][]bpMember)

	clientPaths := make([]string, 0, len(c.byClientFile))
	for p := range c.byClientFile {
		clientPaths = append(clientPaths, p)
	}
	sort.Strings(clientPaths)

	for _, cp := range clientPaths {
		for _, entry := range c.byClientFile[cp] {
			member := bpMember{
				clientPath: entry.clientPath,
				bpID:       entry.id,
				respLine:   entry.respLine,
			}
			for _, serverPath := range entry.candidates {
				wl := wireLoc{path: serverPath, line: entry.line1}
				byLoc[wl] = append(byLoc[wl], member)
			}
		}
	}

	return &bpSnapshot{
		revision:  rev,
		byWireLoc: byLoc,
	}
}

func flattenSnapshot(snap *bpSnapshot) []ProtoBreakpoint {
	locs := make([]wireLoc, 0, len(snap.byWireLoc))
	for wl := range snap.byWireLoc {
		locs = append(locs, wl)
	}
	sort.Slice(locs, func(i, j int) bool {
		if locs[i].path != locs[j].path {
			return locs[i].path < locs[j].path
		}
		return locs[i].line < locs[j].line
	})

	out := make([]ProtoBreakpoint, 0, len(locs))
	for _, wl := range locs {
		out = append(out, ProtoBreakpoint{
			Location: &ProtoLocation{
				Path:       wl.path,
				LineNumber: wl.line,
			},
		})
	}
	return out
}

func (c *BreakpointCoordinator) clientToOneBased(line int) uint32 {
	if line < 0 || uint64(line) > math.MaxUint32 {
		return 0
	}
	n := uint32(line)
	if !c.linesStartAt1 {
		if n == math.MaxUint32 {
			return 0
		}
		n++
	}
	return n
}
