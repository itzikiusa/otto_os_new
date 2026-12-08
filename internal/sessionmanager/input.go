package sessionmanager

import (
	"context"
	"fmt"
	"otto/internal/core"
	"otto/internal/pty"
)

func (m *Manager) liveFor(s *sessionState) (*pty.Handle, error) {
	m.mu.Lock()
	h := s.handle
	native := s.native != nil
	m.mu.Unlock()
	if h == nil && native {
		return nil, failure(core.Conflict, "native Codex transport has no provider thread yet; terminal input and resize are unavailable")
	}
	if h == nil {
		return nil, failure(core.Conflict, "session is not live")
	}
	return h, nil
}
func (m *Manager) Input(ctx context.Context, id string, data []byte) error {
	if original, ok := ctx.Value(ownedTurnContextKey{}).(*SessionRetirement); ok {
		if original == nil || original.id != id || m.OwnedTurnCurrent(ctx, original) != nil {
			return failure(core.Conflict, "original prompt generation changed")
		}
		return m.inputForGeneration(ctx, id, data, original.original)
	}
	return m.inputForGeneration(ctx, id, data, nil)
}

// A live-output callback belongs to one captured PTY incarnation. The existing
// authority checks still decide input; an old observer cannot target a replacement.
func (m *Manager) inputForGeneration(ctx context.Context, id string, data []byte, expected *pty.Handle) error {
	s := m.promptSlot(ctx, id)
	if s == nil {
		return failure(core.Conflict, "original input slot unavailable")
	}
	s.control.Lock()
	h, e := m.liveFor(s)
	if e == nil && expected != nil && h != expected {
		e = failure(core.Conflict, "shared process has changed")
	}
	if e == nil {
		e = s.authority.automation(h.SpawnSeq())
	}
	var auth *pty.InputAuthorization
	if e == nil {
		auth = s.authority.authorization()
	}
	s.control.Unlock()
	if e != nil {
		return e
	}
	m.noteEngaged(s)
	return m.writeCapturePTY(ctx, id, h, data, auth)
}
func (m *Manager) HumanInput(ctx context.Context, id, user string, scoped, userInitiated bool, data []byte) error {
	s := m.inputSlot(id)
	s.control.Lock()
	h, e := m.liveFor(s)
	if e == nil {
		e = s.authority.human(user, scoped, !userInitiated, h.SpawnSeq())
	}
	var auth *pty.InputAuthorization
	if e == nil {
		auth = s.authority.authorization()
	}
	s.control.Unlock()
	if e != nil {
		return e
	}
	if userInitiated {
		m.noteEngaged(s)
	}
	return m.writeCapturePTY(ctx, id, h, data, auth)
}
func (m *Manager) resize(ctx context.Context, id string, s *sessionState, h *pty.Handle, cols, rows uint16) error {
	oldCols, oldRows := h.Size()
	if oldCols == cols && oldRows == rows {
		return nil
	}
	if e := h.Resize(cols, rows); e != nil {
		return e
	}
	m.PublishGrid(id)
	// Lifecycle serialization prevents a predecessor's delayed grid write from
	// overwriting a replacement. Persist the current size, never stale arguments.
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	m.mu.Lock()
	same := s.handle == h
	m.mu.Unlock()
	if same {
		c, r := h.Size()
		patch := []byte(fmtGrid(c, r))
		_ = m.repo.MergeMeta(context.WithoutCancel(ctx), id, patch)
	}
	return nil
}
func fmtGrid(c, r uint16) string { return fmt.Sprintf(`{"pty_cols":%d,"pty_rows":%d}`, c, r) }
func (m *Manager) Resize(ctx context.Context, id string, cols, rows uint16) error {
	if e := pty.ValidateResize(cols, rows); e != nil {
		return e
	}
	s := m.inputSlot(id)
	s.control.Lock()
	defer s.control.Unlock()
	h, e := m.liveFor(s)
	if e != nil {
		return e
	}
	if e = s.authority.automation(h.SpawnSeq()); e != nil {
		return e
	}
	return m.resize(ctx, id, s, h, cols, rows)
}
func (m *Manager) HumanResize(ctx context.Context, id, user string, scoped bool, cols, rows uint16) error {
	if e := pty.ValidateResize(cols, rows); e != nil {
		return e
	}
	s := m.inputSlot(id)
	s.control.Lock()
	defer s.control.Unlock()
	h, e := m.liveFor(s)
	if e != nil {
		return e
	}
	if e = s.authority.human(user, scoped, true, h.SpawnSeq()); e != nil {
		return e
	}
	return m.resize(ctx, id, s, h, cols, rows)
}
func (m *Manager) HumanClaimSize(ctx context.Context, id, user string, scoped bool, conn uint64) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	s := m.inputSlot(id)
	s.control.Lock()
	defer s.control.Unlock()
	h, e := m.liveFor(s)
	if e != nil {
		return e
	}
	if e = s.authority.human(user, scoped, true, h.SpawnSeq()); e != nil {
		return e
	}
	m.NoteInputAuthority(id, conn)
	return nil
}
func (m *Manager) BeginRoomAuthority(ctx context.Context, id, room, owner, host string) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	s := m.inputSlot(id)
	s.control.Lock()
	defer s.control.Unlock()
	m.mu.Lock()
	if nativeAliveLocked(s) {
		epoch := s.native.epoch
		m.mu.Unlock()
		return s.authority.begin(room, owner, host, epoch)
	}
	m.mu.Unlock()
	h, e := m.liveFor(s)
	if e != nil {
		return e
	}
	return s.authority.begin(room, owner, host, h.SpawnSeq())
}
func (m *Manager) SetRoomDriver(ctx context.Context, id, room string, member *string) (uint64, error) {
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	s := m.inputSlot(id)
	s.control.Lock()
	defer s.control.Unlock()
	return s.authority.grant(room, member)
}
func (m *Manager) FenceRoomConnection(ctx context.Context, id, room, member string) (uint64, error) {
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	s := m.inputSlot(id)
	s.control.Lock()
	defer s.control.Unlock()
	return s.authority.connect(room, member)
}
func (m *Manager) EndRoomAuthority(id, room string) {
	s := m.inputSlot(id)
	s.control.Lock()
	defer s.control.Unlock()
	s.authority.end(room)
}
func (m *Manager) RoomAuthoritySnapshot(id string) *RoomAuthoritySnapshot {
	s := m.inputSlot(id)
	s.control.Lock()
	defer s.control.Unlock()
	return s.authority.snapshot()
}
func (m *Manager) RoomInput(ctx context.Context, id, room, member string, epoch uint64, data []byte) error {
	s := m.inputSlot(id)
	s.control.Lock()
	h, e := m.liveFor(s)
	if e == nil {
		e = s.authority.checkRoom(room, member, epoch, h.SpawnSeq())
	}
	var auth *pty.InputAuthorization
	if e == nil {
		auth = s.authority.authorization()
	}
	s.control.Unlock()
	if e != nil {
		return e
	}
	m.noteEngaged(s)
	return m.writeCapturePTY(ctx, id, h, data, auth)
}
func (m *Manager) RoomResize(ctx context.Context, id, room, member string, epoch uint64, cols, rows uint16) error {
	if e := pty.ValidateResize(cols, rows); e != nil {
		return e
	}
	s := m.inputSlot(id)
	s.control.Lock()
	defer s.control.Unlock()
	h, e := m.liveFor(s)
	if e != nil {
		return e
	}
	if e = s.authority.checkRoom(room, member, epoch, h.SpawnSeq()); e != nil {
		return e
	}
	return m.resize(ctx, id, s, h, cols, rows)
}
