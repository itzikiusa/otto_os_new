package websocket

import (
	"context"
	"net"
)

type eventLease struct {
	ctx        context.Context
	cancel     context.CancelFunc
	connection net.Conn
}

func (h *Events) admit(parent context.Context) (*eventLease, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	lease := &eventLease{ctx: ctx, cancel: cancel}
	h.leases[lease] = struct{}{}
	h.handlers.Add(1)
	return lease, true
}
func (h *Events) release(lease *eventLease) {
	lease.cancel()
	h.mu.Lock()
	delete(h.leases, lease)
	h.mu.Unlock()
	h.handlers.Done()
}
func (h *Events) bind(lease *eventLease, connection net.Conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || lease.ctx.Err() != nil {
		return false
	}
	lease.connection = connection
	return true
}

// Close cancels every admitted handler (including pre-upgrade authentication),
// closes hijacked sockets and joins all handler/UI/reader work. net/http.Server
// Shutdown does not own hijacked WebSockets; call this before closing the Store.
// It does not close the borrowed event Bus, authentication cache or repositories.
func (h *Events) Close() {
	h.mu.Lock()
	h.closed = true
	leases := make([]*eventLease, 0, len(h.leases))
	connections := make([]net.Conn, 0, len(h.leases))
	for lease := range h.leases {
		leases = append(leases, lease)
		if lease.connection != nil {
			connections = append(connections, lease.connection)
		}
	}
	h.mu.Unlock()
	for _, lease := range leases {
		lease.cancel()
	}
	for _, conn := range connections {
		_ = conn.Close()
	}
	h.handlers.Wait()
}
