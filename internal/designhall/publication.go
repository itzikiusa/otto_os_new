package designhall

import (
	"context"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/fsidentity"
	"sync"
)

// One fair publication boundary per canonical root/artifact, shared by aliases
// and request-scoped services. Entries are released when no owner/waiter remains.
var publicationLocks = struct {
	sync.Mutex
	entries map[publicationKey]*publicationLock
}{entries: map[publicationKey]*publicationLock{}}

type publicationKey struct{ root, id string }
type publicationLock struct {
	key    publicationKey
	refs   int
	mu     sync.Mutex
	active bool
	queue  []*publicationWaiter
}
type publicationWaiter struct {
	granted bool
	ready   chan struct{}
}
type PublicationGuard struct {
	once sync.Once
	lock *publicationLock
}

func (s *Service) LockWorkingCopy(ctx context.Context, id string) (*PublicationGuard, error) {
	return s.lockPublication(ctx, id)
}
func (s *Service) lockPublication(ctx context.Context, id string) (*PublicationGuard, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if e := os.MkdirAll(s.Root(), 0777); e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("design root: %v", e)}
	}
	root, e := fsidentity.Canonical(s.Root())
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("design root identity: %v", e)}
	}
	key := publicationKey{root, id}
	publicationLocks.Lock()
	lock := publicationLocks.entries[key]
	if lock == nil {
		lock = &publicationLock{key: key}
		publicationLocks.entries[key] = lock
	}
	lock.refs++
	publicationLocks.Unlock()
	w := &publicationWaiter{ready: make(chan struct{})}
	lock.mu.Lock()
	lock.queue = append(lock.queue, w)
	lock.pump()
	lock.mu.Unlock()
	select {
	case <-w.ready:
		return &PublicationGuard{lock: lock}, nil
	case <-ctx.Done():
		lock.mu.Lock()
		if w.granted {
			lock.active = false
		} else {
			for i, v := range lock.queue {
				if v == w {
					copy(lock.queue[i:], lock.queue[i+1:])
					lock.queue[len(lock.queue)-1] = nil
					lock.queue = lock.queue[:len(lock.queue)-1]
					break
				}
			}
		}
		lock.pump()
		lock.mu.Unlock()
		lock.drop()
		return nil, ctx.Err()
	}
}
func (l *publicationLock) pump() {
	if l.active || len(l.queue) == 0 {
		return
	}
	w := l.queue[0]
	l.queue[0] = nil
	l.queue = l.queue[1:]
	l.active = true
	w.granted = true
	close(w.ready)
}
func (l *publicationLock) drop() {
	publicationLocks.Lock()
	l.refs--
	if l.refs == 0 && publicationLocks.entries[l.key] == l {
		delete(publicationLocks.entries, l.key)
	}
	publicationLocks.Unlock()
}
func (g *PublicationGuard) Release() {
	if g == nil {
		return
	}
	g.once.Do(func() {
		l := g.lock
		l.mu.Lock()
		l.active = false
		l.pump()
		l.mu.Unlock()
		l.drop()
	})
}
