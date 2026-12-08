package supervisor

import "otto/internal/desktop/bridge"

// PeerChange is an immutable deployment snapshot at a settled command epoch.
// A failed command also settles. Neither epoch nor snapshot promises readiness.
type PeerChange struct {
	Epoch        uint64
	Deployment   PeerDeployment
	GenerationID string
}

// SubscribePeerChanges atomically subscribes and queues the current snapshot.
// Slow consumers receive only the latest epoch. Unsubscribe is synchronous and
// idempotent; closing the Host also closes every subscriber. No task is spawned.
func (h *Host) SubscribePeerChanges() (<-chan PeerChange, func(), error) {
	if h == nil {
		return nil, nil, bridge.ErrUnavailable
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, nil, ErrClosed
	}
	if h.service == nil || h.service.options.Peer == nil {
		return nil, nil, bridge.ErrUnavailable
	}
	ch := make(chan PeerChange, 1)
	if h.peerSubscribers == nil {
		h.peerSubscribers = make(map[chan PeerChange]struct{})
	}
	h.peerSubscribers[ch] = struct{}{}
	ch <- h.peerChangeLocked()
	unsubscribe := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.peerSubscribers[ch]; ok {
			delete(h.peerSubscribers, ch)
			close(ch)
		}
	}
	return ch, unsubscribe, nil
}
func (h *Host) peerChangeLocked() PeerChange {
	return PeerChange{Epoch: h.peerEpoch, Deployment: *h.service.options.Peer, GenerationID: h.service.set.id}
}
func (h *Host) peerCommandSettled() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.service == nil || h.service.options.Peer == nil {
		return
	}
	h.peerEpoch++
	snapshot := h.peerChangeLocked()
	for ch := range h.peerSubscribers {
		select {
		case <-ch:
		default:
		}
		ch <- snapshot
	}
}
