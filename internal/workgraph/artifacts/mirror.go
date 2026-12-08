// Package artifacts mirrors transcript artifacts onto existing projected session
// work items. It never fabricates an item when the projector has not made one.
package artifacts

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"otto/internal/workgraph"
	"sync"
)

type Mirror struct {
	ctx     context.Context
	cancel  context.CancelFunc
	service *workgraph.Service
	mu      sync.Mutex
	closed  bool
	tasks   sync.WaitGroup
}

func New(parent context.Context, service *workgraph.Service) (*Mirror, error) {
	if parent == nil || service == nil || service.Repo() == nil {
		return nil, errors.New("artifact mirror requires lifetime and real workgraph service")
	}
	ctx, cancel := context.WithCancel(parent)
	return &Mirror{ctx: ctx, cancel: cancel, service: service}, nil
}
func (m *Mirror) admit(caller context.Context) (context.Context, func(), bool) {
	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		m.mu.Unlock()
		return nil, nil, false
	}
	m.tasks.Add(1)
	m.mu.Unlock()
	ctx, cancel := context.WithCancel(caller)
	stop := context.AfterFunc(m.ctx, cancel)
	return ctx, func() { stop(); cancel(); m.tasks.Done() }, true
}
func (m *Mirror) Close() { m.mu.Lock(); m.closed = true; m.mu.Unlock(); m.cancel(); m.tasks.Wait() }
func (m *Mirror) Register(caller context.Context, row sessionmodel.Session, a transcript.Artifact) {
	ctx, done, ok := m.admit(caller)
	if !ok {
		return
	}
	defer done()
	m.register(ctx, row, a)
}
func (m *Mirror) RegisterAll(caller context.Context, row sessionmodel.Session, arts []transcript.Artifact) {
	if len(arts) == 0 {
		return
	}
	ctx, done, ok := m.admit(caller)
	if !ok {
		return
	}
	defer done()
	m.registerAll(ctx, row, arts)
}

// ScheduleAll admits and clones before spawning, so request-owned buffers and
// context cancellation cannot mutate or abandon accepted mirror work.
func (m *Mirror) ScheduleAll(row sessionmodel.Session, arts []transcript.Artifact) bool {
	ctx, done, ok := m.admit(m.ctx)
	if !ok {
		return false
	}
	row = row.Clone()
	owned := make([]transcript.Artifact, len(arts))
	for i, a := range arts {
		a.Path = clone(a.Path)
		a.URL = clone(a.URL)
		a.MIME = clone(a.MIME)
		a.ProducedAt = clone(a.ProducedAt)
		owned[i] = a
	}
	go func() { defer done(); m.registerAll(ctx, row, owned) }()
	return true
}
func clone[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func workArtifactKey(a transcript.Artifact) (workgraph.ArtifactKind, *string, bool) {
	var kind workgraph.ArtifactKind
	switch a.Kind {
	case transcript.ArtifactPR:
		kind = workgraph.ArtifactPR
	case transcript.ArtifactReport:
		kind = workgraph.ArtifactReport
	case transcript.ArtifactURL:
		kind = workgraph.ArtifactLink
	case transcript.ArtifactFile, transcript.ArtifactImage:
		kind = workgraph.ArtifactFile
	default:
		return "", nil, false
	}
	ref := a.Path
	if ref == nil {
		ref = a.URL
	}
	return kind, ref, true
}
func (m *Mirror) insert(ctx context.Context, row sessionmodel.Session, item string, a transcript.Artifact, kind workgraph.ArtifactKind, ref *string) {
	raw, e := json.Marshal(a)
	if e != nil {
		raw = json.RawMessage(`null`)
	}
	_, _ = m.service.AddArtifact(ctx, workgraph.NewArtifact{WorkItemID: item, WorkspaceID: row.WorkspaceID, Kind: kind, Title: a.Label, Reference: ref, Payload: raw})
}
func (m *Mirror) register(ctx context.Context, row sessionmodel.Session, a transcript.Artifact) {
	item, e := m.service.Repo().FindBySource(ctx, row.WorkspaceID, workgraph.KindSession, row.ID)
	if e != nil || item == nil {
		return
	}
	kind, ref, ok := workArtifactKey(a)
	if !ok {
		return
	}
	if found, e := m.service.Repo().HasArtifact(ctx, item.ID, kind, ref); e == nil && found {
		return
	}
	m.insert(ctx, row, item.ID, a, kind, ref)
}
func (m *Mirror) registerAll(ctx context.Context, row sessionmodel.Session, arts []transcript.Artifact) {
	if len(arts) == 0 {
		return
	}
	item, e := m.service.Repo().FindBySource(ctx, row.WorkspaceID, workgraph.KindSession, row.ID)
	if e != nil || item == nil {
		return
	}
	known, e := m.service.Repo().ArtifactKeys(ctx, item.ID)
	if e != nil {
		return
	}
	for _, a := range arts {
		kind, ref, ok := workArtifactKey(a)
		if !ok {
			continue
		}
		key := workgraph.ArtifactKeyFor(kind, ref)
		if _, exists := known[key]; exists {
			continue
		}
		known[key] = struct{}{}
		m.insert(ctx, row, item.ID, a, kind, ref)
	}
}
