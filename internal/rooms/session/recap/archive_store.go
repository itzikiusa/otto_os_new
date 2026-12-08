package recap

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type Store struct {
	Creation                   sync.Mutex
	Summary, Queued, Inference chan struct{}
	root                       string
	mu                         sync.Mutex
	archives                   map[string]*Archive
	jobsMu                     sync.Mutex
	jobs                       sync.WaitGroup
	closed                     bool
	jobsCtx                    context.Context
	jobsCancel                 context.CancelFunc
	jobsDone                   chan struct{}
}
type Archive struct {
	control atomic.Uint64
	path    string
	mu      sync.Mutex
	state   archiveState
	io      archiveIO
}
type archiveIO struct{ eventOpens, draftReads, indexBuilds int }
type offset struct{ seq, position uint64 }
type archiveState struct {
	indexed           bool
	indexIdentity     *JournalIdentity
	recoveryGap       *Event
	offsets           []offset
	journalBytes      uint64
	persistedAt       time.Time
	metadata          Metadata
	summaryGeneration uint64
	summaryCancel     context.CancelFunc
}

func OpenStore(root string) (*Store, error) {
	_, err := os.Stat(root)
	existed := err == nil
	if err := os.MkdirAll(root, 0777); err != nil {
		return nil, disk(err)
	}
	if !existed {
		if err := privateDir(root); err != nil {
			return nil, err
		}
	}
	if err := regular(root); err != nil {
		return nil, err
	}
	jobsCtx, jobsCancel := context.WithCancel(context.Background())
	s := &Store{jobsCtx: jobsCtx, jobsCancel: jobsCancel, jobsDone: make(chan struct{}), root: root, archives: map[string]*Archive{}, Summary: make(chan struct{}, 1), Queued: make(chan struct{}, 8), Inference: make(chan struct{}, 1)}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, disk(err)
	}
	for _, entry := range entries {
		id := entry.Name()
		if validID(id) != nil {
			continue
		}
		a, err := s.load(id)
		if err != nil {
			slog.Warn("room recap archive could not be loaded", "archive_id", id, "error", err)
			continue
		}
		a.mu.Lock()
		if a.state.metadata.Status != Stopped {
			a.state.metadata.Status = Stopped
			a.state.metadata.CaptureEpoch++
		}
		if a.state.metadata.SummaryStatus == SummaryRunning || a.state.metadata.SummaryStatus == SummaryQueued {
			a.state.metadata.SummaryStatus = SummaryError
			message := "Daemon restarted; generate the draft again"
			a.state.metadata.SummaryError = &message
		}
		a.SetCapture(a.state.metadata.CaptureEpoch, false)
		if err := a.saveLocked(); err != nil {
			slog.Warn("room recap archive restart state could not be saved", "archive_id", id, "error", err)
		}
		a.mu.Unlock()
	}
	return s, nil
}
func (s *Store) load(id string) (*Archive, error) {
	if err := validID(id); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.archives[id]; a != nil {
		if err := regular(s.root); err != nil {
			return nil, err
		}
		if err := regular(a.path); err != nil {
			return nil, err
		}
		return a, nil
	}
	path := filepath.Join(s.root, id)
	if err := regular(path); err != nil {
		return nil, err
	}
	if err := regular(filepath.Join(path, "metadata.json")); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(path, "metadata.json"))
	if err != nil {
		return nil, disk(err)
	}
	var metadata Metadata
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return nil, disk(err)
	}
	if metadata.ID != id {
		return nil, core.Error{Kind: core.Unauthorized}
	}
	a := &Archive{path: path, state: archiveState{metadata: metadata, persistedAt: time.Now(), offsets: []offset{}}}
	a.SetCapture(metadata.CaptureEpoch, metadata.Status == Capturing)
	s.archives[id] = a
	return a, nil
}
func (s *Store) Create(metadata Metadata) (*Archive, error) {
	path := filepath.Join(s.root, metadata.ID)
	if err := os.Mkdir(path, 0777); err != nil {
		return nil, disk(err)
	}
	if err := privateDir(path); err != nil {
		return nil, err
	}
	if err := os.Mkdir(filepath.Join(path, "images"), 0777); err != nil {
		return nil, disk(err)
	}
	if err := privateDir(filepath.Join(path, "images")); err != nil {
		return nil, err
	}
	a := &Archive{path: path, state: archiveState{indexed: true, offsets: []offset{}, metadata: metadata.clone(), persistedAt: time.Now()}}
	a.SetCapture(metadata.CaptureEpoch, metadata.Status == Capturing)
	if err := a.saveLocked(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(path, "events.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, disk(err)
	}
	_ = f.Close()
	s.mu.Lock()
	s.archives[metadata.ID] = a
	s.mu.Unlock()
	return a, nil
}
func (s *Store) List(owner string) []Metadata {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := []Metadata{}
	for _, a := range s.archives {
		m := a.Metadata()
		if m.OwnerID == owner {
			result = append(result, m)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].CreatedAt > result[j].CreatedAt })
	return result
}
func (s *Store) owned(id, owner string) (*Archive, error) {
	a, err := s.load(id)
	if err != nil {
		return nil, err
	}
	if a.Metadata().OwnerID != owner {
		return nil, core.Error{Kind: core.Forbidden, Detail: "This recap belongs to another owner"}
	}
	return a, nil
}
func (s *Store) Get(id, owner string) (*Archive, error) {
	a, err := s.owned(id, owner)
	if err != nil {
		return nil, err
	}
	if err := a.EnsureIndex(); err != nil {
		return nil, err
	}
	return a, nil
}

// Detail binds a cold selected projection and its ordinary page read to
// the same owner-authorized journal descriptor.
func (s *Store) Detail(ctx context.Context, id, owner string, after uint64, limit int, project JournalProjector) (Detail, error) {
	if project == nil {
		a, err := s.Get(id, owner)
		if err != nil {
			return Detail{}, err
		}
		return a.Detail(after, limit)
	}
	a, err := s.owned(id, owner)
	if err != nil {
		return Detail{}, err
	}
	path, err := a.EventsPath()
	if err != nil {
		return Detail{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Detail{}, disk(err)
	}
	defer f.Close()
	return a.detail(ctx, after, limit, f, project)
}

const summaryLimitMessage = "This archive exceeds the 3 MiB summary input limit. Export the full timeline and summarize selected sections."

func (s *Store) GetSummary(id, owner string) (*Archive, error) {
	a, err := s.owned(id, owner)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if !a.state.indexed {
		path, err := a.EventsPath()
		if err != nil {
			a.mu.Unlock()
			return nil, err
		}
		info, err := os.Stat(path)
		if err != nil {
			a.mu.Unlock()
			return nil, disk(err)
		}
		if info.Size() > 3*1024*1024 {
			a.mu.Unlock()
			return nil, core.Error{Kind: core.Invalid, Detail: summaryLimitMessage}
		}
	}
	a.mu.Unlock()
	if err := a.EnsureIndex(); err != nil {
		return nil, err
	}
	return a, nil
}
func (s *Store) Revision(id, owner string) (Revision, error) {
	a, err := s.load(id)
	if err != nil {
		return Revision{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.metadata.OwnerID != owner {
		return Revision{}, core.Error{Kind: core.Forbidden, Detail: "This recap belongs to another owner"}
	}
	events, err := fileRevision(filepath.Join(a.path, "events.jsonl"))
	if err != nil {
		return Revision{}, err
	}
	if events == nil {
		return Revision{}, core.Error{Kind: core.Internal, Detail: "Recap archive: missing event journal"}
	}
	draft, err := fileRevision(filepath.Join(a.path, "draft.json"))
	if err != nil {
		return Revision{}, err
	}
	return Revision{Metadata: a.state.metadata.clone(), EventsRevision: fmt.Sprintf("%s:%d:%s", id, a.state.metadata.LastSeq, *events), DraftRevision: draft}, nil
}
func (a *Archive) Metadata() Metadata {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state.metadata.clone()
}
func (a *Archive) saveLocked() error {
	body, err := orderedjson.Marshal(a.state.metadata)
	if err != nil {
		return disk(err)
	}
	return atomicWrite(filepath.Join(a.path, "metadata.json"), body)
}
func (a *Archive) Accepts(epoch uint64) bool { return a.control.Load() == (epoch<<1)|1 }
func (a *Archive) SetCapture(epoch uint64, active bool) {
	value := epoch << 1
	if active {
		value |= 1
	}
	a.control.Store(value)
}
func (a *Archive) EventsPath() (string, error) {
	path := filepath.Join(a.path, "events.jsonl")
	if err := regular(path); err != nil {
		return "", err
	}
	return path, nil
}
func exists(path string) bool { _, err := os.Stat(path); return err == nil }
