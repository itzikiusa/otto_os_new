package session

import (
	"context"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"sync"
)

// TerminalTicket captures one real process and membership generation before
// upgrade. It cannot ensure-live, follow a replacement, or write PTY bytes.
type TerminalTicket struct {
	s               *Service
	room            *Room
	member, session string
	generation      uint64
	handle          *pty.Handle
}
type TerminalLease struct {
	ticket  *TerminalTicket
	ctx     context.Context
	release func()
	attach  *sessionmanager.AttachGuard
	once    sync.Once
}

func (s *Service) PrepareTerminal(parent context.Context, id, member string) (*TerminalTicket, error) {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return nil, e
	}
	defer release()
	r, e := s.registry.Get(id)
	if e != nil {
		return nil, e
	}
	r.mu.Lock()
	m, e := r.admitted(member)
	if e != nil {
		r.mu.Unlock()
		return nil, e
	}
	if m.terminalActive {
		r.mu.Unlock()
		return nil, conflict("This member already has a terminal connection")
	}
	if !m.view.Connected {
		r.mu.Unlock()
		return nil, forbidden("Connect the room before viewing the terminal")
	}
	generation, sessionID, spawn := m.view.Generation, r.session, r.spawnSeq
	r.mu.Unlock()
	h := s.manager.LiveHandle(sessionID)
	if h == nil || h.HasExited() || h.SpawnSeq() != spawn {
		return nil, unauthorized()
	}
	return &TerminalTicket{s: s, room: r, member: member, session: sessionID, generation: generation, handle: h}, nil
}

// Begin performs the post-upgrade duplicate check atomically and holds the
// service's actual operation lifetime until this lease is closed.
func (t *TerminalTicket) Begin(parent context.Context) (*TerminalLease, error) {
	ctx, release, e := t.s.admitOperation(parent)
	if e != nil {
		return nil, e
	}
	r := t.room
	r.mu.Lock()
	if r.connected(t.member, t.generation) != nil {
		r.mu.Unlock()
		release()
		return nil, unauthorized()
	}
	if _, e = r.admitted(t.member); e != nil {
		r.mu.Unlock()
		release()
		return nil, e
	}
	if r.members[t.member].terminalActive {
		r.mu.Unlock()
		release()
		return nil, conflict("This member already has a terminal connection")
	}
	r.members[t.member].terminalActive = true
	r.mu.Unlock()
	attach := t.s.manager.Attach(t.session)
	return &TerminalLease{ticket: t, ctx: ctx, release: release, attach: attach}, nil
}
func (l *TerminalLease) Context() context.Context { return l.ctx }
func (l *TerminalLease) Close() {
	l.once.Do(func() {
		t := l.ticket
		r := t.room
		r.mu.Lock()
		if m := r.members[t.member]; m != nil && m.view.Generation == t.generation {
			m.terminalActive = false
		}
		r.mu.Unlock()
		l.attach.Close()
		l.release()
	})
}
func (l *TerminalLease) Valid() bool {
	t := l.ticket
	r := t.room
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.connected(t.member, t.generation) != nil {
		return false
	}
	_, e := r.admitted(t.member)
	return e == nil
}
func (l *TerminalLease) Current() bool {
	if !l.Valid() {
		return false
	}
	t := l.ticket
	h := t.s.manager.LiveHandle(t.session)
	return !t.handle.HasExited() && h != nil && h.SpawnSeq() == t.handle.SpawnSeq()
}
func (l *TerminalLease) Epoch() uint64                      { return l.ticket.handle.SpawnSeq() }
func (l *TerminalLease) HasExited() bool                    { return l.ticket.handle.HasExited() }
func (l *TerminalLease) WaitExit(ctx context.Context)       { _, _ = l.ticket.handle.Wait(ctx) }
func (l *TerminalLease) Subscribe() *pty.OutputSubscription { return l.ticket.handle.Subscribe() }
func (l *TerminalLease) Snapshot(lines uint64) pty.OutputSnapshot {
	return l.ticket.handle.SnapshotAndSubscribe(int(min(lines, 10000)))
}
func (l *TerminalLease) Notices() *Subscription { return l.ticket.room.Subscribe() }
func (l *TerminalLease) Input(ctx context.Context, epoch uint64, data []byte) error {
	if !l.Valid() {
		return unauthorized()
	}
	t := l.ticket
	return t.s.manager.RoomInput(ctx, t.session, t.room.id, t.member, epoch, data)
}
func (l *TerminalLease) Resize(ctx context.Context, epoch uint64, cols, rows uint16) error {
	if !l.Valid() {
		return unauthorized()
	}
	t := l.ticket
	return t.s.manager.RoomResize(ctx, t.session, t.room.id, t.member, epoch, cols, rows)
}
