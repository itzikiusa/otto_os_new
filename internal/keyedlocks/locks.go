// Package keyedlocks provides cancellable FIFO locks whose entries are retained
// only by explicit handles, lock holders and waiters. It ports source KeyedLocks;
// Go owners must Close guards/handles instead of relying on Rust drop semantics.
package keyedlocks

import (
	"context"
	"errors"
	"sync"
)

var ErrClosedHandle = errors.New("keyed lock handle is closed")

type Locks[K comparable] struct {
	mu      sync.Mutex
	entries map[K]*entry
}
type entry struct {
	refs    int
	mu      sync.Mutex
	held    bool
	waiters []*waiter
}
type waiter struct {
	ready   chan struct{}
	granted bool
}

func New[K comparable]() *Locks[K] { return &Locks[K]{entries: make(map[K]*entry)} }
func (l *Locks[K]) retain(key K) *entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[K]*entry)
	}
	e := l.entries[key]
	if e == nil {
		e = &entry{}
		l.entries[key] = e
	}
	e.refs++
	return e
}
func (l *Locks[K]) retainEntry(e *entry) { l.mu.Lock(); e.refs++; l.mu.Unlock() }
func (l *Locks[K]) release(key K, e *entry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e.refs--
	if e.refs == 0 && l.entries[key] == e {
		delete(l.entries, key)
	}
}
func (l *Locks[K]) Len() int      { l.mu.Lock(); defer l.mu.Unlock(); return len(l.entries) }
func (l *Locks[K]) IsEmpty() bool { return l.Len() == 0 }
func (l *Locks[K]) Handle(key K) *Handle[K] {
	return &Handle[K]{owner: l, key: key, state: l.retain(key)}
}
func (l *Locks[K]) Lock(ctx context.Context, key K) (*Guard[K], error) {
	e := l.retain(key)
	if err := e.lock(ctx); err != nil {
		l.release(key, e)
		return nil, err
	}
	return &Guard[K]{owner: l, key: key, state: e}, nil
}
func (l *Locks[K]) TryLock(key K) (*Guard[K], bool) {
	e := l.retain(key)
	if !e.tryLock() {
		l.release(key, e)
		return nil, false
	}
	return &Guard[K]{owner: l, key: key, state: e}, true
}
func (e *entry) tryLock() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.held || len(e.waiters) > 0 {
		return false
	}
	e.held = true
	return true
}
func (e *entry) lock(ctx context.Context) error {
	e.mu.Lock()
	if err := ctx.Err(); err != nil {
		e.mu.Unlock()
		return err
	}
	if !e.held && len(e.waiters) == 0 {
		e.held = true
		e.mu.Unlock()
		return nil
	}
	w := &waiter{ready: make(chan struct{})}
	e.waiters = append(e.waiters, w)
	e.mu.Unlock()
	select {
	case <-w.ready:
		return nil
	case <-ctx.Done():
		e.mu.Lock()
		if w.granted {
			e.unlockHeld()
		} else {
			for i, v := range e.waiters {
				if v == w {
					copy(e.waiters[i:], e.waiters[i+1:])
					e.waiters[len(e.waiters)-1] = nil
					e.waiters = e.waiters[:len(e.waiters)-1]
					break
				}
			}
		}
		e.mu.Unlock()
		return ctx.Err()
	}
}

// unlockHeld transfers ownership directly, so TryLock cannot jump a queued Stop.
func (e *entry) unlockHeld() {
	if len(e.waiters) == 0 {
		e.held = false
		return
	}
	w := e.waiters[0]
	e.waiters[0] = nil
	e.waiters = e.waiters[1:]
	w.granted = true
	close(w.ready)
}
func (e *entry) unlock() { e.mu.Lock(); e.unlockHeld(); e.mu.Unlock() }

type Guard[K comparable] struct {
	once  sync.Once
	owner *Locks[K]
	key   K
	state *entry
}

func (g *Guard[K]) Close() {
	if g != nil {
		g.once.Do(func() { g.state.unlock(); g.owner.release(g.key, g.state) })
	}
}

type Handle[K comparable] struct {
	mu     sync.Mutex
	closed bool
	owner  *Locks[K]
	key    K
	state  *entry
}

func (h *Handle[K]) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.closed = true
		h.owner.release(h.key, h.state)
	}
}
func (h *Handle[K]) retain() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.owner.retainEntry(h.state)
	return true
}
func (h *Handle[K]) Lock(ctx context.Context) (*Guard[K], error) {
	if !h.retain() {
		return nil, ErrClosedHandle
	}
	if err := h.state.lock(ctx); err != nil {
		h.owner.release(h.key, h.state)
		return nil, err
	}
	return &Guard[K]{owner: h.owner, key: h.key, state: h.state}, nil
}
func (h *Handle[K]) TryLock() (*Guard[K], bool) {
	if !h.retain() {
		return nil, false
	}
	if !h.state.tryLock() {
		h.owner.release(h.key, h.state)
		return nil, false
	}
	return &Guard[K]{owner: h.owner, key: h.key, state: h.state}, true
}
