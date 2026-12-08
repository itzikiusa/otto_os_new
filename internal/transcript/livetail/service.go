// Package livetail owns bounded incremental transcript folds and publishes the
// real daemon bus events. Its process-wide registry fences retired generations.
package livetail

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/events"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"otto/internal/transcript/filecache"
	"otto/internal/transcript/hostfold"
	"otto/internal/workgraph/artifacts"
	"strconv"
	"sync"
	"time"
)

const (
	Poll            = 700 * time.Millisecond
	MaxTails        = 64
	ExitGrace       = 60 * time.Second
	IdleStop        = 2 * time.Minute
	SettleWait      = 15 * time.Second
	FallbackRefresh = 15 * time.Second
	BranchEvery     = 10 * time.Second
)

type Options struct {
	Mirror   *artifacts.Mirror
	Shutdown context.Context
	Manager  *sessionmanager.Manager
	Events   *events.Bus
	DataDir  string
}
type Service struct {
	o      Options
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
	wg     sync.WaitGroup
	closed bool
}
type registryEntry struct {
	touched time.Time
	live    *live
	owner   *Service
}

var registry = struct {
	sync.Mutex
	entries map[string]*registryEntry
}{entries: map[string]*registryEntry{}}

func New(o Options) (*Service, error) {
	if o.Mirror == nil || o.Shutdown == nil || o.Manager == nil || o.Events == nil || o.DataDir == "" {
		return nil, errors.New("livetail: actual workgraph mirror, shutdown context, manager, event bus and data directory required")
	}
	ctx, cancel := context.WithCancel(o.Shutdown)
	s := &Service{o: o, ctx: ctx, cancel: cancel}
	go func() { <-ctx.Done(); s.Close() }()
	return s, nil
}
func (s *Service) Close() {
	s.once.Do(func() {
		s.cancel()
		registry.Lock()
		s.closed = true
		for id, e := range registry.entries {
			if e.owner == s {
				delete(registry.entries, id)
			}
		}
		registry.Unlock()
		s.wg.Wait()
	})
}
func (s *Service) Touch(row sessionmodel.Session, p transcript.Provider, path string) {
	registry.Lock()
	if s.closed {
		registry.Unlock()
		return
	}
	if e := registry.entries[row.ID]; e != nil && e.live.provider == p && e.live.path == path {
		e.touched = time.Now()
		registry.Unlock()
		return
	}
	if len(registry.entries) >= MaxTails && registry.entries[row.ID] == nil {
		registry.Unlock()
		return
	}
	lv := &live{provider: p, path: path, settled: make(chan struct{})}
	registry.entries[row.ID] = &registryEntry{time.Now(), lv, s}
	s.wg.Add(1)
	registry.Unlock()
	go s.run(row, lv)
}
func (s *Service) Stop(id string) { registry.Lock(); delete(registry.entries, id); registry.Unlock() }
func Active() int                 { registry.Lock(); defer registry.Unlock(); return len(registry.entries) }
func current(id string, lv *live) bool {
	registry.Lock()
	defer registry.Unlock()
	e := registry.entries[id]
	if e == nil || e.live != lv {
		return false
	}
	if time.Since(e.touched) >= IdleStop {
		delete(registry.entries, id)
		return false
	}
	return true
}
func publishCurrent(id string, lv *live, fn func()) bool {
	registry.Lock()
	defer registry.Unlock()
	e := registry.entries[id]
	if e == nil || e.live != lv {
		return false
	}
	fn()
	return true
}
func liveOf(id string, p transcript.Provider, path string) *live {
	registry.Lock()
	defer registry.Unlock()
	e := registry.entries[id]
	if e == nil || e.live.provider != p || e.live.path != path {
		return nil
	}
	return e.live
}
func settle(ctx context.Context, lv *live) {
	timer := time.NewTimer(SettleWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	case <-lv.settled:
	}
}
func (s *Service) Page(ctx context.Context, id string, p transcript.Provider, path string, before *uint64, limit int, wait bool) *transcript.Transcript {
	lv := liveOf(id, p, path)
	if lv == nil {
		return nil
	}
	if wait {
		settle(ctx, lv)
	}
	lv.mu.Lock()
	defer lv.mu.Unlock()
	st := lv.state
	if st == nil {
		return nil
	}
	if st.refresh(p, path) != nil {
		st.release()
		lv.state = nil
		return nil
	}
	var metas []transcript.SubagentMeta
	if before == nil {
		metas = st.subagents.Tree()
	}
	page := st.folder.Page(before, limit, metas)
	return &page
}
func (s *Service) Tool(id string, p transcript.Provider, path, tool string) (*transcript.Block, bool) {
	lv := liveOf(id, p, path)
	if lv == nil {
		return nil, false
	}
	lv.mu.Lock()
	defer lv.mu.Unlock()
	if lv.state == nil {
		return nil, false
	}
	return lv.state.folder.ToolBlock(tool), true
}
func (s *Service) Artifacts(ctx context.Context, id string, p transcript.Provider, path string) ([]transcript.Artifact, bool) {
	lv := liveOf(id, p, path)
	if lv == nil {
		return nil, false
	}
	settle(ctx, lv)
	lv.mu.Lock()
	defer lv.mu.Unlock()
	if lv.state == nil {
		return nil, false
	}
	return lv.state.folder.Artifacts(), true
}

type fallbackStamp struct {
	size     int64
	modified time.Time
	exists   bool
}

func fileStamp(path string) fallbackStamp {
	m, e := os.Stat(path)
	if e != nil {
		return fallbackStamp{}
	}
	return fallbackStamp{m.Size(), m.ModTime(), true}
}
func (s *Service) run(row sessionmodel.Session, lv *live) {
	defer s.wg.Done()
	settled := false
	defer func() {
		if !settled {
			close(lv.settled)
		}
		lv.mu.Lock()
		if lv.state != nil {
			lv.state.release()
			lv.state = nil
		}
		lv.mu.Unlock()
		registry.Lock()
		if e := registry.entries[row.ID]; e != nil && e.live == lv {
			delete(registry.entries, row.ID)
		}
		registry.Unlock()
		_ = recover()
	}()
	opts := func() transcript.FoldOpts { return hostfold.Options(s.o.DataDir, lv.provider, lv.path) }
	known := map[string]bool{}
	_ = filecache.WithWorker(func() error {
		if !current(row.ID, lv) {
			return nil
		}
		st, e := refold(lv.provider, lv.path, opts())
		if e != nil {
			return e
		}
		for _, a := range st.folder.Artifacts() {
			known[a.ID] = true
		}
		lv.mu.Lock()
		lv.state = st
		lv.mu.Unlock()
		return nil
	})
	close(lv.settled)
	settled = true
	if !current(row.ID, lv) {
		return
	}
	var fallbackPrevious *fallbackStamp
	fallbackAt := time.Now()
	var exited time.Time
	var lastScreen *ScreenParts
	branchAt := time.Now().Add(-BranchEvery)
	var branch *string
	cwd := row.CWD
	var meta map[string]any
	json.Unmarshal(row.Meta, &meta)
	if nested, ok := meta["nested_cwd"].(string); ok {
		cwd = nested
	}
	for {
		timer := time.NewTimer(Poll)
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if !current(row.ID, lv) {
			return
		}
		if s.o.Manager.IsLive(row.ID) {
			exited = time.Time{}
		} else if exited.IsZero() {
			exited = time.Now()
		} else if time.Since(exited) >= ExitGrace {
			return
		}
		if handle := s.o.Manager.LiveHandle(row.ID); handle != nil {
			if time.Since(branchAt) >= BranchEvery {
				branchAt = time.Now()
				branch = GitBranch(cwd)
			}
			if !current(row.ID, lv) {
				return
			}
			parts := SplitScreen(handle.ScreenRows())
			if lastScreen == nil || *lastScreen != parts {
				if !publishCurrent(row.ID, lv, func() {
					_ = s.o.Events.PublishStream(events.TranscriptLive{WorkspaceID: row.WorkspaceID, SessionID: row.ID, Text: parts.Draft, Input: parts.Input, Status: parts.Status, Branch: branch})
				}) {
					return
				}
				lastScreen = &parts
			}
		}
		var out *stepResult
		func() {
			lv.mu.Lock()
			defer lv.mu.Unlock()
			if lv.state != nil {
				out = lv.state.step(lv, opts, known)
				if lv.state.retired {
					lv.state.release()
					lv.state = nil
					known = map[string]bool{}
				}
			} else {
				known = map[string]bool{}
				if time.Since(fallbackAt) >= FallbackRefresh {
					fallbackAt = time.Now()
					stamp := fileStamp(lv.path)
					if fallbackPrevious == nil || stamp != *fallbackPrevious {
						cursor := uint64(0)
						if stamp.exists {
							cursor = uint64(stamp.size)
						}
						out = &stepResult{cursor: strconv.FormatUint(cursor, 10), oversize: true}
					}
					fallbackPrevious = &stamp
				}
			}
		}()
		if !current(row.ID, lv) {
			return
		}
		if out == nil {
			continue
		}
		turns := out.turns
		if out.oversize {
			turns = []json.RawMessage{}
		}
		if !publishCurrent(row.ID, lv, func() {
			_ = s.o.Events.PublishStream(events.TranscriptAppended{WorkspaceID: row.WorkspaceID, SessionID: row.ID, Cursor: out.cursor, Turns: turns})
		}) {
			return
		}
		for _, a := range out.artifacts {
			raw := json.RawMessage(transcript.SourceJSON(a))
			if !publishCurrent(row.ID, lv, func() {
				_, _ = s.o.Events.Publish(events.ArtifactAdded{WorkspaceID: row.WorkspaceID, SessionID: row.ID, Artifact: raw})
			}) {
				return
			}
			s.o.Mirror.Register(s.ctx, row, a)
		}
	}
}
