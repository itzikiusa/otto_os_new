package sessionmanager

import (
	"math"
	"otto/internal/core"
	"otto/internal/pty"
	"sync/atomic"
)

type RoomAuthoritySnapshot struct {
	RoomID string
	Driver *string
	Epoch  uint64
}
type roomLease struct {
	room, owner, host string
	spawn             uint64
	driver            *string
}
type authorityState struct {
	epoch       uint64
	writerEpoch atomic.Uint64
	room        *roomLease
}

func failure(kind core.Kind, detail string) error { return core.Error{Kind: kind, Detail: detail} }
func (a *authorityState) advance() (uint64, error) {
	if a.epoch == math.MaxUint64 {
		return 0, failure(core.Conflict, "terminal control epoch exhausted")
	}
	a.epoch++
	a.writerEpoch.Store(a.epoch)
	return a.epoch, nil
}
func (a *authorityState) authorization() *pty.InputAuthorization {
	return &pty.InputAuthorization{Epoch: &a.writerEpoch, Expected: a.epoch}
}
func (a *authorityState) begin(room, owner, host string, spawn uint64) error {
	if a.room != nil {
		return failure(core.Conflict, "session already has an active room")
	}
	if _, e := a.advance(); e != nil {
		return e
	}
	a.room = &roomLease{room: room, owner: owner, host: host, spawn: spawn}
	return nil
}
func (a *authorityState) grant(room string, member *string) (uint64, error) {
	if a.room == nil || a.room.room != room {
		return 0, failure(core.Forbidden, "room authority has ended")
	}
	var driver *string
	if member != nil && *member != a.room.host {
		v := *member
		driver = &v
	}
	n, e := a.advance()
	if e == nil {
		a.room.driver = driver
	}
	return n, e
}
func (a *authorityState) connect(room, member string) (uint64, error) {
	if a.room == nil || a.room.room != room {
		return 0, failure(core.Forbidden, "room authority has ended")
	}
	driver := a.room.driver
	if member == a.room.host || (driver != nil && *driver == member) {
		driver = nil
	}
	return a.grant(room, driver)
}
func (a *authorityState) checkRoom(room, member string, epoch, spawn uint64) error {
	r := a.room
	if r == nil || r.room != room {
		return failure(core.Forbidden, "room authority has ended")
	}
	if r.spawn != spawn {
		return failure(core.Conflict, "shared process has changed")
	}
	driver := r.host
	if r.driver != nil {
		driver = *r.driver
	}
	if epoch != a.epoch || member != driver {
		return failure(core.Forbidden, "terminal control changed; request control again")
	}
	return nil
}
func (a *authorityState) human(user string, scoped, passive bool, spawn uint64) error {
	r := a.room
	if r == nil {
		return nil
	}
	if scoped || r.owner != user {
		return failure(core.Forbidden, "session input is controlled by its room host")
	}
	if r.spawn != spawn {
		return failure(core.Conflict, "shared process has changed")
	}
	if r.driver != nil {
		if passive {
			return failure(core.Forbidden, "another room participant controls input")
		}
		if _, e := a.advance(); e != nil {
			return e
		}
		r.driver = nil
	}
	return nil
}
func (a *authorityState) automation(spawn uint64) error {
	if r := a.room; r != nil {
		if r.spawn != spawn {
			if _, e := a.advance(); e != nil {
				return e
			}
			a.room = nil
		} else if r.driver != nil {
			if _, e := a.advance(); e != nil {
				return e
			}
			r.driver = nil
		}
	}
	return nil
}
func (a *authorityState) snapshot() *RoomAuthoritySnapshot {
	if a.room == nil {
		return nil
	}
	var d *string
	if a.room.driver != nil {
		v := *a.room.driver
		d = &v
	}
	return &RoomAuthoritySnapshot{a.room.room, d, a.epoch}
}
func (a *authorityState) end(room string) {
	if a.room != nil && a.room.room == room {
		a.room = nil
		if a.epoch < math.MaxUint64 {
			a.epoch++
		}
		a.writerEpoch.Store(a.epoch)
	}
}
