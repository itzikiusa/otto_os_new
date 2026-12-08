package designhall

import (
	"context"
	"log/slog"
	"otto/internal/events"
)

func (s *Service) gcBlobs(ctx context.Context, candidates []string) ([]string, error) {
	valid := []string{}
	for _, sha := range candidates {
		if IsSHA(sha) {
			valid = append(valid, sha)
		}
	}
	removed := []string{}
	if len(valid) == 0 {
		return removed, nil
	}
	g, e := s.blobs.GCGuard(ctx)
	if e != nil {
		return nil, e
	}
	defer g.Release()
	for _, sha := range valid {
		used, e := s.store.BlobInUse(ctx, sha)
		if e != nil {
			return nil, e
		}
		if !used {
			ok, e := s.blobs.Remove(ctx, sha)
			if e != nil {
				return nil, e
			}
			if ok {
				removed = append(removed, sha)
			}
		}
	}
	return removed, nil
}

// Explicit caller-owned sweep only: constructor never schedules deletion.
func (s *Service) SweepOrphanBlobs(ctx context.Context) ([]string, error) {
	g, e := s.blobs.GCGuard(ctx)
	if e != nil {
		return nil, e
	}
	defer g.Release()
	keep, e := s.store.ReferencedBlobs(ctx)
	if e != nil {
		return nil, e
	}
	removed := []string{}
	for _, sha := range s.blobs.List(ctx) {
		if !keep[sha] {
			ok, e := s.blobs.Remove(ctx, sha)
			if e != nil {
				return nil, e
			}
			if ok {
				removed = append(removed, sha)
			}
		}
	}
	return removed, nil
}
func (s *Service) HardDelete(ctx context.Context, id string) error {
	// Source hard_delete does not acquire the content publication lock. Keep its
	// actual SQL/GC linearization rather than invent a broader lock hierarchy.
	a, e := s.store.RequireArtifact(ctx, id)
	if e != nil {
		return e
	}
	candidates, e := s.store.DeleteArtifact(ctx, id)
	if e != nil {
		return e
	}
	if _, e = s.gcBlobs(ctx, candidates); e != nil {
		slog.Warn("design: hard-delete blob GC failed", "artifact", id, "error", e)
	}
	s.notifyConsumers(ctx, a, nil, "target_deleted", nil)
	s.emit(events.DesignArtifactUpdated{WorkspaceID: a.WorkspaceID, ArtifactID: a.ID, Format: a.Format, Change: "deleted"})
	return nil
}
