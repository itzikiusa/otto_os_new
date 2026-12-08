package session

import (
	"context"
	"time"
)

// ProjectNotice computes source delivery from current room state. A nil notice
// represents any receiver error (including lag); room/stale-socket termination
// checks precede that error, just as in the source select branch.
func (s *Service) ProjectNotice(parent context.Context, id, member string, generation uint64, n *Notice) (*Event, bool) {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return nil, false
	}
	defer release()
	r, e := s.registry.Get(id)
	if e != nil {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended {
		return &Event{Type: "ended", Reason: "Room ended"}, false
	}
	if r.connected(member, generation) != nil {
		return &Event{Type: "ended", Reason: "Membership ended or reconnected elsewhere"}, false
	}
	if n == nil {
		return nil, false
	}
	if n.State {
		if s.syncAuthority(r) != nil {
			return nil, false
		}
		snapshot, e := r.snapshot(member)
		if e != nil {
			return nil, true
		}
		return &Event{Type: "snapshot", Room: &snapshot}, true
	}
	if n.To != nil && *n.To != member {
		return nil, true
	}
	if _, e = r.admitted(member); e != nil {
		return nil, true
	}
	if n.Event.Type == "annotation" {
		if n.Event.Annotation == nil {
			return nil, true
		}
		found := false
		for _, mark := range r.marks {
			found = found || mark.ID == n.Event.Annotation.ID
		}
		if !found {
			return nil, true
		}
	}
	event := n.clone().Event
	return &event, true
}
func (s *Service) SocketAlive(parent context.Context, id, member string, generation uint64) bool {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return false
	}
	defer release()
	r, e := s.registry.Get(id)
	if e != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.connected(member, generation) == nil && r.now().Sub(r.members[member].heartbeat) < 10*time.Second
}

func (s *Service) SocketCurrent(parent context.Context, id, member string, generation uint64) bool {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return false
	}
	defer release()
	r, e := s.registry.Get(id)
	if e != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.connected(member, generation) == nil
}
