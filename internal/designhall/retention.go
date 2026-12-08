package designhall

import (
	"context"
	"os"
	"otto/internal/chronotime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const DefaultPruneWindowSecs int64 = 600
const DefaultPruneMinAgeSecs int64 = 604800
const ScheduleEverySecs int64 = 86400

type SchedulerConfig struct {
	Forced                 *bool
	WindowSecs, MinAgeSecs int64
}

func SchedulerConfigFromLookup(get func(string) (string, bool)) SchedulerConfig {
	c := SchedulerConfig{WindowSecs: DefaultPruneWindowSecs, MinAgeSecs: DefaultPruneMinAgeSecs}
	if s, ok := get("OTTO_DESIGN_AUTO_PRUNE"); ok {
		switch asciiLower(strings.TrimSpace(s)) {
		case "1", "true", "on", "yes":
			v := true
			c.Forced = &v
		case "0", "false", "off", "no":
			v := false
			c.Forced = &v
		}
	}
	num := func(k string, d int64) int64 {
		if s, ok := get(k); ok {
			if n, e := strconv.ParseInt(strings.TrimSpace(s), 10, 64); e == nil && n > 0 {
				return n
			}
		}
		return d
	}
	c.WindowSecs = num("OTTO_DESIGN_PRUNE_WINDOW_SECS", c.WindowSecs)
	c.MinAgeSecs = num("OTTO_DESIGN_PRUNE_MIN_AGE_SECS", c.MinAgeSecs)
	return c
}
func (c SchedulerConfig) Effective(setting bool) bool {
	if c.Forced != nil {
		return *c.Forced
	}
	return setting
}
func RetentionDue(on bool, last *chronotime.Time, now chronotime.Time) bool {
	return on && (last == nil || now.Sub(*last).NumSeconds() >= ScheduleEverySecs)
}
func RetentionPlan(versions []VersionInfo, protected map[string]bool, windowSecs int64) []string {
	window := max(windowSecs, 1)
	sorted := append([]VersionInfo(nil), versions...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Seq < sorted[j].Seq })
	head := ""
	if len(sorted) > 0 {
		head = sorted[len(sorted)-1].ID
	}
	out := []string{}
	members := []VersionInfo{}
	var start *chronotime.Time
	flush := func() {
		for _, v := range members[:max(0, len(members)-1)] {
			out = append(out, v.ID)
		}
		members = members[:0]
	}
	for _, v := range sorted {
		if v.Kind != "autosave" {
			flush()
			start = nil
			continue
		}
		if start != nil && v.CreatedAt.Sub(*start).NumSeconds() < window {
			members = append(members, v)
		} else {
			flush()
			t := v.CreatedAt
			start = &t
			members = append(members, v)
		}
	}
	flush()
	retained := out[:0]
	for _, id := range out {
		if !protected[id] && id != head {
			retained = append(retained, id)
		}
	}
	return retained
}

type PruneReport struct {
	Applied          bool     `json:"applied"`
	ArtifactsScanned int      `json:"artifacts_scanned"`
	Versions         []string `json:"versions"`
	Blobs            []string `json:"blobs"`
	ReclaimableBytes uint64   `json:"reclaimable_bytes"`
	ReclaimableBlobs uint64   `json:"reclaimable_blobs"`
}
type ReclaimEstimate struct {
	Versions uint64 `json:"versions"`
	Blobs    uint64 `json:"blobs"`
	Bytes    uint64 `json:"bytes"`
}
type ScheduledPruneRun struct {
	At              string `json:"at"`
	VersionsRemoved int    `json:"versions_removed"`
	BlobsRemoved    int    `json:"blobs_removed"`
}
type StorageReport struct {
	BlobCount      uint64             `json:"blob_count"`
	BlobBytes      uint64             `json:"blob_bytes"`
	VersionCount   int64              `json:"version_count"`
	VersionBytes   int64              `json:"version_bytes"`
	AutoPrune      bool               `json:"auto_prune"`
	AutoTidy       bool               `json:"auto_tidy"`
	AutoTidyForced *bool              `json:"auto_tidy_forced"`
	MinAgeSecs     int64              `json:"min_age_secs"`
	Reclaimable    ReclaimEstimate    `json:"reclaimable"`
	LastPrune      *ScheduledPruneRun `json:"last_prune"`
}

var scheduledState = struct {
	sync.Mutex
	last *ScheduledPruneRun
}{}

func LastScheduledPrune() *ScheduledPruneRun {
	scheduledState.Lock()
	defer scheduledState.Unlock()
	if scheduledState.last == nil {
		return nil
	}
	v := *scheduledState.last
	return &v
}
func (s *Service) RunScheduledOnce(ctx context.Context, c SchedulerConfig) (PruneReport, error) {
	r, e := s.PruneScheduled(ctx, c.WindowSecs, c.MinAgeSecs)
	if e != nil {
		return r, e
	}
	scheduledState.Lock()
	scheduledState.last = &ScheduledPruneRun{At: nowStamp(), VersionsRemoved: len(r.Versions), BlobsRemoved: len(r.Blobs)}
	scheduledState.Unlock()
	return r, nil
}
func (s *Service) Prune(ctx context.Context, id *string, apply bool, window int64) (PruneReport, error) {
	var ids []string
	var e error
	if id != nil {
		a, err := s.store.RequireArtifact(ctx, *id)
		if err != nil {
			return PruneReport{}, err
		}
		ids = []string{a.ID}
	} else {
		ids, e = s.store.AllArtifactIDs(ctx)
		if e != nil {
			return PruneReport{}, e
		}
	}
	r, e := s.pruneIDs(ctx, ids, apply, window, nil)
	if e != nil {
		return r, e
	}
	if apply && id == nil {
		e = s.addOrphans(ctx, &r)
	}
	return r, e
}
func (s *Service) addOrphans(ctx context.Context, r *PruneReport) error {
	orphans, e := s.SweepOrphanBlobs(ctx)
	if e != nil {
		return e
	}
	r.ReclaimableBlobs += uint64(len(orphans))
	r.Blobs = append(r.Blobs, orphans...)
	return nil
}
func (s *Service) PruneScheduled(ctx context.Context, window, minAge int64) (PruneReport, error) {
	return s.scheduledPass(ctx, window, minAge, true)
}
func (s *Service) PruneScheduledPreview(ctx context.Context, window, minAge int64) (PruneReport, error) {
	return s.scheduledPass(ctx, window, minAge, false)
}
func (s *Service) scheduledPass(ctx context.Context, window, minAge int64, apply bool) (PruneReport, error) {
	d, e := chronotime.DeltaSeconds(-max(minAge, 0))
	if e != nil {
		return PruneReport{}, e
	}
	cutoff, e := chronotime.Now().CheckedAdd(d)
	if e != nil {
		return PruneReport{}, e
	}
	ids, e := s.store.PruneCandidates(ctx, Stamp(cutoff))
	if e != nil {
		return PruneReport{}, e
	}
	r, e := s.pruneIDs(ctx, ids, apply, window, &cutoff)
	if e != nil {
		return r, e
	}
	if apply {
		e = s.addOrphans(ctx, &r)
	}
	return r, e
}
func (s *Service) pruneIDs(ctx context.Context, ids []string, apply bool, window int64, older *chronotime.Time) (PruneReport, error) {
	r := PruneReport{Applied: apply, ArtifactsScanned: len(ids), Versions: []string{}, Blobs: []string{}}
	if len(ids) == 0 {
		return r, nil
	}
	pins, e := s.store.PublishPinnedIndex(ctx)
	if e != nil {
		return r, e
	}
	for _, id := range ids {
		a, e := s.store.GetArtifact(ctx, id)
		if e != nil {
			return r, e
		}
		if a == nil {
			continue
		}
		infos, e := s.store.VersionInfos(ctx, id)
		if e != nil {
			return r, e
		}
		protected, e := s.store.ProtectedVersionsWith(ctx, *a, pins)
		if e != nil {
			return r, e
		}
		doomed := RetentionPlan(infos, protected, window)
		if older != nil {
			old := map[string]bool{}
			for _, v := range infos {
				if v.CreatedAt.Before(*older) {
					old[v.ID] = true
				}
			}
			kept := doomed[:0]
			for _, v := range doomed {
				if old[v] {
					kept = append(kept, v)
				}
			}
			doomed = kept
		}
		if len(doomed) == 0 {
			continue
		}
		if apply {
			deleted, e := s.store.DeleteVersions(ctx, doomed)
			if e != nil {
				return r, e
			}
			doomed = deleted.IDs
			r.ReclaimableBytes += uint64(max(deleted.ReclaimableBytes, 0))
			if len(deleted.Blobs) > 0 {
				g, e := s.blobs.GCGuard(ctx)
				if e != nil {
					return r, e
				}
				for _, sha := range deleted.Blobs {
					used, e := s.store.BlobInUse(ctx, sha)
					if e != nil {
						g.Release()
						return r, e
					}
					if !used {
						if _, e = s.blobs.Remove(ctx, sha); e != nil {
							g.Release()
							return r, e
						}
						r.Blobs = append(r.Blobs, sha)
					}
				}
				g.Release()
			}
		}
		r.Versions = append(r.Versions, doomed...)
	}
	if !apply {
		n, bytes, e := s.store.Reclaimable(ctx, r.Versions)
		if e != nil {
			return r, e
		}
		r.ReclaimableBytes = uint64(max(bytes, 0))
		r.ReclaimableBlobs = uint64(max(n, 0))
	} else {
		r.ReclaimableBlobs = uint64(len(r.Blobs))
	}
	return r, nil
}
func (s *Service) AutoTidySetting(ctx context.Context) (bool, error) { return s.store.AutoTidy(ctx) }
func (s *Service) SetAutoTidy(ctx context.Context, on bool) error {
	return s.store.SetAutoTidy(ctx, on)
}
func (s *Service) Storage(ctx context.Context) (StorageReport, error) {
	return s.StorageWithConfig(ctx, SchedulerConfigFromLookup(os.LookupEnv))
}
func (s *Service) StorageWithConfig(ctx context.Context, c SchedulerConfig) (StorageReport, error) {
	count, bytes := s.blobs.Usage(ctx)
	versions, vbytes, e := s.store.VersionTotals(ctx)
	if e != nil {
		return StorageReport{}, e
	}
	on, e := s.store.AutoTidy(ctx)
	if e != nil {
		return StorageReport{}, e
	}
	preview, e := s.PruneScheduledPreview(ctx, c.WindowSecs, c.MinAgeSecs)
	if e != nil {
		return StorageReport{}, e
	}
	return StorageReport{BlobCount: count, BlobBytes: bytes, VersionCount: versions, VersionBytes: vbytes, AutoPrune: c.Effective(on), AutoTidy: on, AutoTidyForced: c.Forced, MinAgeSecs: c.MinAgeSecs, Reclaimable: ReclaimEstimate{Versions: uint64(len(preview.Versions)), Blobs: preview.ReclaimableBlobs, Bytes: preview.ReclaimableBytes}, LastPrune: LastScheduledPrune()}, nil
}
