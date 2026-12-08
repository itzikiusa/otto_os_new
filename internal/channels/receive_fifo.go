package channels

import (
	"context"
	"sync"
)

// reserve fixes FIFO order synchronously, before transport preparation runs.
// The registry retains only active/queued identities; cancellation removes a
// waiter rather than spawning a detached goroutine to drain its predecessor.
type receiveFIFO[K comparable] struct {
	mu      sync.Mutex
	entries map[K][]*receiveTicket[K]
}
type receiveTicket[K comparable] struct {
	owner *receiveFIFO[K]
	key   K
	ready chan struct{}
	once  sync.Once
}

func (r *receiveFIFO[K]) reserve(key K) *receiveTicket[K] {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = make(map[K][]*receiveTicket[K])
	}
	ticket := &receiveTicket[K]{owner: r, key: key, ready: make(chan struct{})}
	queue := r.entries[key]
	if len(queue) == 0 {
		close(ticket.ready)
	}
	r.entries[key] = append(queue, ticket)
	return ticket
}
func (t *receiveTicket[K]) Wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		t.Close()
		return ctx.Err()
	case <-t.ready:
		return nil
	}
}
func (t *receiveTicket[K]) Close() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		r := t.owner
		r.mu.Lock()
		defer r.mu.Unlock()
		queue := r.entries[t.key]
		for i, entry := range queue {
			if entry != t {
				continue
			}
			copy(queue[i:], queue[i+1:])
			queue[len(queue)-1] = nil
			queue = queue[:len(queue)-1]
			if len(queue) == 0 {
				delete(r.entries, t.key)
			} else {
				r.entries[t.key] = queue
				if i == 0 {
					close(queue[0].ready)
				}
			}
			return
		}
	})
}
