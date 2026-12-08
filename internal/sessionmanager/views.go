package sessionmanager

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/pty"
	"sync"
	"time"
)

type GridState struct {
	Cols, Rows uint16
	Owner      *uint64
}

func cloneGrid(g GridState) GridState {
	if g.Owner != nil {
		v := *g.Owner
		g.Owner = &v
	}
	return g
}
func equalGrid(a, b GridState) bool {
	return a.Cols == b.Cols && a.Rows == b.Rows && ((a.Owner == nil && b.Owner == nil) || (a.Owner != nil && b.Owner != nil && *a.Owner == *b.Owner))
}
func (m *Manager) gridLocked(s *sessionState) GridState {
	g := GridState{}
	if s.handle != nil {
		g.Cols, g.Rows = s.handle.Size()
	}
	if s.owner != nil {
		if _, ok := s.conns[*s.owner]; ok {
			v := *s.owner
			g.Owner = &v
		}
	}
	return g
}
func (m *Manager) GridState(id string) GridState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[id]; s != nil {
		return m.gridLocked(s)
	}
	return GridState{}
}

// GridSubscription is a latest-value watch, not an unbounded event queue.
// Current borrows an owned copy; Changed returns only subsequent changes.
type GridSubscription struct {
	manager       *Manager
	slot          *sessionState
	state         GridState
	version, seen uint64
	changed       chan struct{}
	closed        bool
}

func (m *Manager) GridWatch(id string) *GridSubscription {
	m.mu.Lock()
	s := m.slotLocked(id)
	defer m.mu.Unlock()
	sub := &GridSubscription{manager: m, slot: s, state: m.gridLocked(s), changed: make(chan struct{})}
	if s.removed {
		sub.closed = true
		close(sub.changed)
		return sub
	}
	s.grids[sub] = struct{}{}
	return sub
}
func (s *GridSubscription) Current() GridState {
	s.manager.mu.Lock()
	defer s.manager.mu.Unlock()
	return cloneGrid(s.state)
}
func (s *GridSubscription) Changed(ctx context.Context) (GridState, error) {
	for {
		s.manager.mu.Lock()
		if s.closed {
			s.manager.mu.Unlock()
			return GridState{}, io.EOF
		}
		if s.version != s.seen {
			s.seen = s.version
			v := cloneGrid(s.state)
			s.manager.mu.Unlock()
			return v, nil
		}
		ch := s.changed
		s.manager.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return GridState{}, ctx.Err()
		}
	}
}
func (s *GridSubscription) Close() {
	s.manager.mu.Lock()
	defer s.manager.mu.Unlock()
	if !s.closed {
		s.closed = true
		delete(s.slot.grids, s)
		close(s.changed)
		s.manager.pruneTransientSlotLocked(s.slot)
	}
}
func (m *Manager) publishGridLocked(s *sessionState) {
	if len(s.grids) == 0 {
		return
	}
	g := m.gridLocked(s)
	for sub := range s.grids {
		if !equalGrid(g, sub.state) {
			sub.state = cloneGrid(g)
			sub.version++
			close(sub.changed)
			sub.changed = make(chan struct{})
		}
	}
}
func (m *Manager) PublishGrid(id string) {
	s := m.inputSlot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishGridLocked(s)
}

type AttachGuard struct {
	manager *Manager
	slot    *sessionState
	conn    uint64
	once    sync.Once
}

func (g *AttachGuard) ConnID() uint64 { return g.conn }
func (g *AttachGuard) Close() {
	g.once.Do(func() {
		s := g.slot
		g.manager.mu.Lock()
		defer g.manager.mu.Unlock()
		delete(s.conns, g.conn)
		s.touched = time.Now()
		g.manager.publishGridLocked(s)
		g.manager.pruneTransientSlotLocked(s)
	})
}
func (m *Manager) Attach(id string) *AttachGuard {
	conn := connectionSequence.Add(1)
	m.mu.Lock()
	s := m.slotLocked(id)
	defer m.mu.Unlock()
	if s.removed {
		return &AttachGuard{manager: m, slot: s, conn: conn}
	}
	if len(s.conns) == 0 && s.handle != nil {
		s.handle.SetHistoryCap(pty.EmulatorScrollbackLines)
	}
	s.conns[conn] = struct{}{}
	s.touched = time.Now()
	m.publishGridLocked(s)
	return &AttachGuard{manager: m, slot: s, conn: conn}
}
func (m *Manager) AttachedCount(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[id]; s != nil {
		return len(s.conns)
	}
	return 0
}

type ViewState struct {
	Live    bool
	Viewers uint32
	Held    bool
}

// ObserveView takes one snapshot of an existing slot. A saved-only row does
// not allocate a slot or enter the provider lifecycle.
func (m *Manager) ObserveView(ctx context.Context, id string) ViewState {
	m.mu.Lock()
	s := m.sessions[id]
	if s == nil {
		m.mu.Unlock()
		return ViewState{}
	}
	handle := s.handle
	view := ViewState{Live: handle != nil || nativeAliveLocked(s), Viewers: uint32(len(s.conns))}
	m.mu.Unlock()
	view.Held = handle != nil && handle.Holder() != nil && m.PersistenceEnabled(ctx)
	return view
}

func (m *Manager) IsAttached(id string) bool { return m.AttachedCount(id) > 0 }
func (m *Manager) MayResize(id string, conn uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	return s == nil || s.owner == nil || *s.owner == conn
}
func (m *Manager) NoteInputAuthority(id string, conn uint64) { m.ClaimInputAuthority(id, conn) }
func (m *Manager) ClaimInputAuthority(id string, conn uint64) *uint64 {
	s := m.inputSlot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	var prev *uint64
	if s.owner != nil {
		v := *s.owner
		prev = &v
	}
	s.owner = &conn
	m.publishGridLocked(s)
	return prev
}
func (m *Manager) RevertInputAuthority(id string, conn uint64, previous *uint64) {
	s := m.inputSlot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.owner != nil && *s.owner == conn {
		s.owner = nil
		if previous != nil {
			v := *previous
			s.owner = &v
		}
		m.publishGridLocked(s)
	}
}
func (m *Manager) NoteView(id string) {
	s, err := m.checkedSlot(context.Background(), id)
	if err != nil {
		var typed core.Error
		if !errors.As(err, &typed) || typed.Kind != core.NotFound {
			slog.Warn("record viewed session", "session", id, "error", err)
		}
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.removed {
		return
	}
	s.viewed = time.Now()
	s.touched = s.viewed
}

func (m *Manager) ViewedWithin(id string, hold time.Duration) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	return s != nil && !s.viewed.IsZero() && time.Since(s.viewed) < hold
}
func (m *Manager) IsWatched(id string) bool {
	return m.IsAttached(id) || m.ViewedWithin(id, ViewHold) || m.EngineTurnOpen(id)
}

type TurnHold struct {
	active  bool
	manager *Manager
	slot    *sessionState
	once    sync.Once
}

func (m *Manager) HoldForTurn(id string) *TurnHold {
	m.mu.Lock()
	s := m.slotLocked(id)
	active := !s.removed
	if active {
		s.turns++
	}
	m.mu.Unlock()
	return &TurnHold{manager: m, slot: s, active: active}
}
func (g *TurnHold) Close() {
	g.once.Do(func() {
		if !g.active {
			return
		}
		g.manager.mu.Lock()
		defer g.manager.mu.Unlock()
		g.slot.turns--
		g.manager.pruneTransientSlotLocked(g.slot)
	})
}
func (m *Manager) EngineTurnOpen(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	return s != nil && s.turns > 0
}

type EvictionSubscription struct {
	manager          *Manager
	slot             *sessionState
	pending, skipped uint64
	changed          chan struct{}
	closed           bool
}

func (m *Manager) EvictSignal(id string) *EvictionSubscription {
	m.mu.Lock()
	s := m.slotLocked(id)
	defer m.mu.Unlock()
	sub := &EvictionSubscription{manager: m, slot: s, changed: make(chan struct{})}
	if s.removed {
		sub.closed = true
		close(sub.changed)
		return sub
	}
	s.evictions[sub] = struct{}{}
	return sub
}
func (m *Manager) Evict(id string) {
	s := m.inputSlot(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	for sub := range s.evictions {
		if sub.pending == 0 {
			close(sub.changed)
		}
		if sub.pending == 8 {
			sub.skipped++
		} else {
			sub.pending++
		}
	}
}
func (s *EvictionSubscription) Recv(ctx context.Context) error {
	for {
		s.manager.mu.Lock()
		if s.closed {
			s.manager.mu.Unlock()
			return io.EOF
		}
		if s.skipped > 0 {
			n := s.skipped
			s.skipped = 0
			s.manager.mu.Unlock()
			return &events.LaggedError{Skipped: n}
		}
		if s.pending > 0 {
			s.pending--
			if s.pending == 0 {
				s.changed = make(chan struct{})
			}
			s.manager.mu.Unlock()
			return nil
		}
		ch := s.changed
		s.manager.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
func (s *EvictionSubscription) Close() {
	s.manager.mu.Lock()
	defer s.manager.mu.Unlock()
	if !s.closed {
		s.closed = true
		delete(s.slot.evictions, s)
		if s.pending == 0 {
			close(s.changed)
		}
		s.manager.pruneTransientSlotLocked(s.slot)
	}
}
