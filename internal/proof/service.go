package proof

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"unicode/utf8"

	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"otto/internal/state"
)

type Options struct {
	Store          *state.Store
	Events         *events.Bus
	MediaDirectory string
}
type packLock struct {
	permit chan struct{}
	refs   int
}
type Service struct {
	repo   *Repository
	events *events.Bus
	mu     sync.Mutex
	locks  map[string]*packLock
}

// New borrows real store/event lifetimes. It never discovers a profile or starts
// background commands; internal gate callers remain responsible for host policy.
func New(options Options) (*Service, error) {
	if options.Store == nil || options.Store.Reader == nil || options.Store.Writer == nil || options.Events == nil {
		return nil, errors.New("proof requires actual state and event bus")
	}
	return &Service{repo: NewRepository(options.Store).WithMediaDir(options.MediaDirectory), events: options.Events, locks: map[string]*packLock{}}, nil
}
func (s *Service) Repository() *Repository { return s.repo }

// UsesStore checks host composition identity without exposing the borrowed pool.
func (s *Service) UsesStore(store *state.Store) bool { return s.repo.store == store }
func (s *Service) Gate(ctx context.Context, kind WorkItemKind, item, workspace, title, by string) (Pack, error) {
	return s.repo.EnsurePack(ctx, workspace, kind, item, title, by)
}
func ContentSHA256(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}
func Preview(content string) (string, bool) {
	if len(content) <= PreviewCap {
		return content, false
	}
	return content[:utf8Cut(content, PreviewCap)], true
}
func utf8Cut(s string, limit int) int {
	cut := min(len(s), limit)
	for cut > 0 && cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return cut
}
func prepareContent(content string) (string, *orderedjson.Object) {
	redacted := redact.RedactText(content)
	count := 0
	for _, hit := range redacted.Hits {
		count += hit.Count
	}
	value := redacted.Value
	truncated := len(value) > StoreCap
	if truncated {
		value = value[:utf8Cut(value, StoreCap)] + "\n…(truncated)"
	}
	patch := orderedjson.New()
	patch.Set("ref_kind", "inline")
	patch.Set("redactions", count)
	patch.Set("truncated", truncated)
	return value, patch
}
func mergeMetadata(base any, patch *orderedjson.Object) any {
	raw, err := orderedjson.Marshal(base)
	var obj *orderedjson.Object
	if err == nil {
		v, _ := orderedjson.Decode(raw)
		obj, _ = v.(*orderedjson.Object)
	}
	if obj == nil {
		obj = orderedjson.New()
	}
	patch.Range(func(k string, v any) bool { obj.Set(k, v); return true })
	return obj
}
func (s *Service) UpsertContentArtifact(ctx context.Context, pack Pack, kind ArtifactKind, title, content string, status ArtifactStatus, metadata any, by string) (Artifact, error) {
	stored, patch := prepareContent(content)
	return s.repo.UpsertArtifactByTitle(ctx, pack.ID, pack.WorkspaceID, kind, title, &stored, status, mergeMetadata(metadata, patch), by)
}
func (s *Service) lock(ctx context.Context, id string) (func(), error) {
	s.mu.Lock()
	l := s.locks[id]
	if l == nil {
		l = &packLock{permit: make(chan struct{}, 1)}
		s.locks[id] = l
	}
	l.refs++
	s.mu.Unlock()
	releaseRef := func() {
		s.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(s.locks, id)
		}
		s.mu.Unlock()
	}
	select {
	case l.permit <- struct{}{}:
		return func() { <-l.permit; releaseRef() }, nil
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
}
func (s *Service) RecomputeAndEmit(ctx context.Context, id string) (Pack, error) {
	unlock, err := s.lock(ctx, id)
	if err != nil {
		return Pack{}, err
	}
	defer unlock()
	pack, err := s.repo.GetPack(ctx, id)
	if err != nil {
		return Pack{}, err
	}
	arts, err := s.repo.ListArtifactsMeta(ctx, id)
	if err != nil {
		return Pack{}, err
	}
	policy := s.PolicyForPack(ctx, pack)
	status := DeriveStatusWithPolicy(pack, arts, policy)
	risk := ComputeRisk(arts)
	done := ComputeDoneContract(pack, arts, policy).Score
	if err = s.repo.SetStatusRiskDone(ctx, id, status, risk, done); err != nil {
		return Pack{}, err
	}
	pack.Status = status
	pack.RiskScore = risk
	pack.DoneScore = done
	badges := events.List[string]{}
	for _, badge := range ComputeBadges(pack, arts) {
		badges = append(badges, string(badge))
	}
	count := uint32(len(arts))
	_, _ = s.events.Publish(events.ProofPackUpdated{WorkspaceID: pack.WorkspaceID, ProofPackID: id, WorkItemKind: string(pack.WorkItemKind), WorkItemID: pack.WorkItemID, Status: string(status), RiskScore: risk, DoneScore: done, Badges: &badges, ArtifactCount: &count})
	return s.repo.GetPack(ctx, id)
}
