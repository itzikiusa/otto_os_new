package brokers

import (
	"context"
	"sync"
	"time"
)

const (
	// groupLagTTL matches predecessor GroupLagCache::LAG_TTL (30s).
	groupLagTTL = 30 * time.Second
	// groupCatalogTTL matches predecessor GroupLagCache::CATALOG_TTL (90s).
	groupCatalogTTL = 90 * time.Second
	// groupLagWait matches predecessor GroupLagCache::LAG_WAIT (1.2s).
	groupLagWait = 1200 * time.Millisecond
	// groupLagWorkers matches predecessor GroupLagCache::LAG_WORKERS (4).
	groupLagWorkers = 4
)

type groupLagEntry struct {
	at       time.Time
	totalLag *int64
	seq      uint64
}

type groupLagSweep struct {
	owner  *connectionGeneration
	cancel context.CancelFunc
	done   chan struct{}
}

type clusterGroupCatalog struct {
	owner      *connectionGeneration
	generation uint64
	fetchedAt  time.Time
	groups     []GroupSummary
	entries    map[string]groupLagEntry
	sweep      *groupLagSweep
}

// hasConsumerOffsets reports whether a group protocol type has committed offsets
// whose lag can be measured (consumer groups and simple assign() groups).
func hasConsumerOffsets(g GroupSummary) bool {
	return g.ProtocolType == "consumer" || g.ProtocolType == ""
}

func copyInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneGroupSummaries(groups []GroupSummary) []GroupSummary {
	out := make([]GroupSummary, len(groups))
	copy(out, groups)
	return out
}

func catalogEntriesFromSummaries(groups []GroupSummary) []GroupCatalogEntry {
	out := make([]GroupCatalogEntry, len(groups))
	for i := range groups {
		out[i] = GroupCatalogEntry{GroupSummary: groups[i]}
	}
	return out
}

func (s *Service) lagWait() time.Duration {
	if s.groupLagWaitTime > 0 {
		return s.groupLagWaitTime
	}
	return groupLagWait
}

func (s *Service) lagTTL() time.Duration {
	if s.groupLagTTLTime > 0 {
		return s.groupLagTTLTime
	}
	return groupLagTTL
}

func (s *Service) catalogTTL() time.Duration {
	if s.groupCatalogTime > 0 {
		return s.groupCatalogTime
	}
	return groupCatalogTTL
}

func (s *Service) isCurrentOwnerLocked(id string, owner *connectionGeneration) bool {
	if s.closed || owner == nil {
		return false
	}
	entry, exists := s.pool[id]
	return exists && entry.generation == owner
}

func (s *Service) detachGroupCatalogLocked(id string) context.CancelFunc {
	cat, ok := s.groupCatalogs[id]
	if !ok {
		return nil
	}
	delete(s.groupCatalogs, id)
	if cat.sweep != nil {
		cancel := cat.sweep.cancel
		cat.sweep = nil
		return cancel
	}
	return nil
}

func (s *Service) detachAllGroupCatalogsLocked() []context.CancelFunc {
	if len(s.groupCatalogs) == 0 {
		return nil
	}
	cancels := make([]context.CancelFunc, 0, len(s.groupCatalogs))
	for id, cat := range s.groupCatalogs {
		if cat.sweep != nil && cat.sweep.cancel != nil {
			cancels = append(cancels, cat.sweep.cancel)
			cat.sweep = nil
		}
		delete(s.groupCatalogs, id)
	}
	return cancels
}

func (s *Service) pruneExpiredGroupLagsLocked(now time.Time) {
	ttl := s.lagTTL()
	for _, cat := range s.groupCatalogs {
		for groupID, entry := range cat.entries {
			if now.Sub(entry.at) >= ttl {
				delete(cat.entries, groupID)
			}
		}
	}
}

func staleEligibleGroupsLocked(cat *clusterGroupCatalog, now time.Time, ttl time.Duration) []string {
	var stale []string
	for i := range cat.groups {
		g := cat.groups[i]
		if !hasConsumerOffsets(g) {
			continue
		}
		if entry, ok := cat.entries[g.GroupID]; ok && now.Sub(entry.at) < ttl {
			continue
		}
		stale = append(stale, g.GroupID)
	}
	return stale
}

func (s *Service) startGroupLagSweepLocked(
	id string,
	owner *connectionGeneration,
	cat *clusterGroupCatalog,
	initial []string,
) chan struct{} {
	sweepCtx, sweepCancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	sweep := &groupLagSweep{
		owner:  owner,
		cancel: sweepCancel,
		done:   done,
	}
	cat.sweep = sweep
	lease := owner.lease()
	s.background.Add(1)
	go s.runGroupLagSweep(id, owner, sweep, sweepCtx, lease, initial)
	return done
}

func (s *Service) runGroupLagSweep(
	id string,
	owner *connectionGeneration,
	sweep *groupLagSweep,
	sweepCtx context.Context,
	lease *ConnectionLease,
	initial []string,
) {
	defer s.background.Done()
	defer lease.Release()
	defer sweep.cancel()
	defer close(sweep.done)
	defer s.finishGroupLagSweep(id, owner, sweep)

	attempted := make(map[string]struct{}, len(initial))
	batch := initial
	for len(batch) > 0 {
		for _, g := range batch {
			attempted[g] = struct{}{}
		}
		if sweepCtx.Err() != nil {
			return
		}
		workerCount := min(groupLagWorkers, len(batch))
		jobs := make(chan string, len(batch))
		for _, g := range batch {
			jobs <- g
		}
		close(jobs)

		var wg sync.WaitGroup
		for i := 0; i < workerCount; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for groupID := range jobs {
					if sweepCtx.Err() != nil {
						return
					}
					lag, publish := s.computeGroupLag(sweepCtx, owner, groupID)
					if !publish {
						return
					}
					if !s.recordGroupLag(id, owner, groupID, lag) {
						return
					}
				}
			}()
		}
		wg.Wait()

		if sweepCtx.Err() != nil {
			return
		}
		batch = s.nextSweepTargets(id, owner, attempted)
	}
}

func (s *Service) computeGroupLag(ctx context.Context, owner *connectionGeneration, groupID string) (lag *int64, publish bool) {
	defer func() {
		if recover() != nil {
			lag = nil
			publish = ctx.Err() == nil
		}
	}()
	detail, err := owner.client.DescribeGroup(ctx, groupID)
	if ctx.Err() != nil {
		return nil, false
	}
	if err != nil || len(detail.Offsets) == 0 {
		return nil, true
	}
	total := detail.TotalLag
	return &total, true
}

func (s *Service) recordGroupLag(id string, owner *connectionGeneration, groupID string, lag *int64) bool {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isCurrentOwnerLocked(id, owner) {
		return false
	}
	cat := s.groupCatalogs[id]
	if cat == nil || cat.owner != owner {
		return false
	}
	s.groupLagSeq++
	cat.entries[groupID] = groupLagEntry{
		at:       now,
		totalLag: copyInt64Ptr(lag),
		seq:      s.groupLagSeq,
	}
	return true
}

func (s *Service) nextSweepTargets(id string, owner *connectionGeneration, attempted map[string]struct{}) []string {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isCurrentOwnerLocked(id, owner) {
		return nil
	}
	cat := s.groupCatalogs[id]
	if cat == nil || cat.owner != owner {
		return nil
	}
	ttl := s.lagTTL()
	var next []string
	for i := range cat.groups {
		g := cat.groups[i]
		if !hasConsumerOffsets(g) {
			continue
		}
		if _, seen := attempted[g.GroupID]; seen {
			continue
		}
		if entry, ok := cat.entries[g.GroupID]; ok && now.Sub(entry.at) < ttl {
			continue
		}
		next = append(next, g.GroupID)
	}
	return next
}

func (s *Service) finishGroupLagSweep(id string, owner *connectionGeneration, sweep *groupLagSweep) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cat := s.groupCatalogs[id]; cat != nil && cat.owner == owner && cat.sweep == sweep {
		cat.sweep = nil
	}
}

// ListGroupsCatalog discovers cluster groups, installs a monotonically versioned
// catalog snapshot bound to the current pooled connection generation, hydrates
// eligible consumer-group lag up to the initial wait budget, and returns the
// projected rows atomically with the matching lag sequence cursor.
func (s *Service) ListGroupsCatalog(parent context.Context, id string) (GroupCatalogResponse, error) {
	if err := s.groupBlocked(id); err != nil {
		return GroupCatalogResponse{}, err
	}
	ctx, done, err := s.operation(parent)
	if err != nil {
		return GroupCatalogResponse{}, err
	}
	defer done()
	lease, err := s.clientFor(ctx, id)
	if err != nil {
		return GroupCatalogResponse{}, err
	}
	defer lease.Release()
	owner := lease.generation

	groups, err := owner.client.ListGroups(ctx)
	s.noteGroupResultFor(id, owner, err)
	if err != nil {
		return GroupCatalogResponse{}, err
	}

	now := time.Now()
	waitBudget := s.lagWait()
	var sweepDone chan struct{}
	var generation uint64
	var cancelOld context.CancelFunc

	s.mu.Lock()
	s.pruneExpiredGroupLagsLocked(now)
	if !s.isCurrentOwnerLocked(id, owner) {
		seq := s.groupLagSeq
		s.mu.Unlock()
		return GroupCatalogResponse{
			Generation: 0,
			Seq:        seq,
			LagPending: false,
			Groups:     catalogEntriesFromSummaries(groups),
		}, nil
	}
	cat := s.groupCatalogs[id]
	if cat != nil && cat.owner != owner {
		cancelOld = s.detachGroupCatalogLocked(id)
		cat = nil
	}
	if cat == nil {
		cat = &clusterGroupCatalog{
			owner:   owner,
			entries: make(map[string]groupLagEntry),
		}
		s.groupCatalogs[id] = cat
	}
	s.nextCatalogGen++
	generation = s.nextCatalogGen
	cat.generation = generation
	cat.fetchedAt = now
	cat.groups = cloneGroupSummaries(groups)

	stale := staleEligibleGroupsLocked(cat, now, s.lagTTL())
	if len(stale) > 0 {
		if cat.sweep != nil {
			sweepDone = cat.sweep.done
		} else {
			sweepDone = s.startGroupLagSweepLocked(id, owner, cat, stale)
		}
	}
	s.mu.Unlock()
	if cancelOld != nil {
		cancelOld()
	}

	if sweepDone != nil && waitBudget > 0 {
		timer := time.NewTimer(waitBudget)
		select {
		case <-sweepDone:
		case <-timer.C:
		case <-ctx.Done():
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
	if ctx.Err() != nil {
		return GroupCatalogResponse{}, ctx.Err()
	}

	projNow := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isCurrentOwnerLocked(id, owner) {
		return GroupCatalogResponse{
			Generation: 0,
			Seq:        s.groupLagSeq,
			LagPending: false,
			Groups:     catalogEntriesFromSummaries(groups),
		}, nil
	}
	cat = s.groupCatalogs[id]
	if cat == nil || cat.owner != owner {
		return GroupCatalogResponse{
			Generation: 0,
			Seq:        s.groupLagSeq,
			LagPending: false,
			Groups:     catalogEntriesFromSummaries(groups),
		}, nil
	}
	lagTTL := s.lagTTL()
	running := cat.sweep != nil
	entries := make([]GroupCatalogEntry, 0, len(groups))
	anyPending := false
	for i := range groups {
		g := groups[i]
		row := GroupCatalogEntry{GroupSummary: g}
		if hasConsumerOffsets(g) {
			if e, ok := cat.entries[g.GroupID]; ok && projNow.Sub(e.at) < lagTTL {
				row.TotalLag = copyInt64Ptr(e.totalLag)
			} else if running {
				row.LagPending = true
				anyPending = true
			}
		}
		entries = append(entries, row)
	}
	return GroupCatalogResponse{
		Generation: generation,
		Seq:        s.groupLagSeq,
		LagPending: anyPending,
		Groups:     entries,
	}, nil
}

// ListGroupsDeltas returns lag updates published strictly after `since` for a
// cached catalog snapshot without triggering broker group discovery. Returns
// `Resync: true` when the catalog is absent, expired, evicted, or has a
// mismatched generation.
func (s *Service) ListGroupsDeltas(parent context.Context, id string, expectedGen *uint64, since uint64) (GroupLagDeltasResponse, error) {
	_, done, err := s.operation(parent)
	if err != nil {
		return GroupLagDeltasResponse{}, err
	}
	defer done()
	if err := s.groupBlocked(id); err != nil {
		return GroupLagDeltasResponse{}, err
	}

	now := time.Now()
	var cancelSweep context.CancelFunc

	s.mu.Lock()
	cat, ok := s.groupCatalogs[id]
	if !ok || !s.isCurrentOwnerLocked(id, cat.owner) {
		if ok {
			cancelSweep = s.detachGroupCatalogLocked(id)
		}
		seq := s.groupLagSeq
		s.mu.Unlock()
		if cancelSweep != nil {
			cancelSweep()
		}
		return GroupLagDeltasResponse{
			Generation: 0,
			Seq:        seq,
			LagPending: false,
			Resync:     true,
			Deltas:     []GroupLagDelta{},
		}, nil
	}
	if now.Sub(cat.fetchedAt) >= s.catalogTTL() {
		gen := cat.generation
		seq := s.groupLagSeq
		cancelSweep = s.detachGroupCatalogLocked(id)
		s.mu.Unlock()
		if cancelSweep != nil {
			cancelSweep()
		}
		return GroupLagDeltasResponse{
			Generation: gen,
			Seq:        seq,
			LagPending: false,
			Resync:     true,
			Deltas:     []GroupLagDelta{},
		}, nil
	}
	if expectedGen != nil && *expectedGen != cat.generation {
		gen := cat.generation
		seq := s.groupLagSeq
		s.mu.Unlock()
		return GroupLagDeltasResponse{
			Generation: gen,
			Seq:        seq,
			LagPending: false,
			Resync:     true,
			Deltas:     []GroupLagDelta{},
		}, nil
	}

	through := s.groupLagSeq
	running := cat.sweep != nil
	lagTTL := s.lagTTL()
	deltas := []GroupLagDelta{}
	anyPending := false
	for i := range cat.groups {
		g := cat.groups[i]
		if !hasConsumerOffsets(g) {
			continue
		}
		if entry, exists := cat.entries[g.GroupID]; exists && now.Sub(entry.at) < lagTTL {
			if entry.seq > since {
				deltas = append(deltas, GroupLagDelta{
					GroupID:    g.GroupID,
					TotalLag:   copyInt64Ptr(entry.totalLag),
					LagPending: false,
				})
			}
			continue
		}
		if running {
			anyPending = true
		}
	}
	gen := cat.generation
	s.mu.Unlock()

	return GroupLagDeltasResponse{
		Generation: gen,
		Seq:        max(since, through),
		LagPending: anyPending,
		Resync:     false,
		Deltas:     deltas,
	}, nil
}
