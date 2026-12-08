package dbviewer

import (
	"context"
	"otto/internal/core"
	"sync"
)

// Operation ownership joins real work, including detached native/file leases.
// Closing admission cancels their owned contexts but does not claim they exited.
type operationOwner struct {
	mu     sync.Mutex
	root   context.Context
	cancel context.CancelFunc
	closed bool
	count  int
	joined chan struct{}
}
type operationLease struct {
	owner  *operationOwner
	live   bool // protected by owner.mu
	cancel context.CancelFunc
	stop   func() bool
}

func newOperationOwner() *operationOwner {
	ctx, cancel := context.WithCancel(context.Background())
	return &operationOwner{root: ctx, cancel: cancel, joined: make(chan struct{})}
}
func (o *operationOwner) admit(ctx context.Context) (context.Context, *operationLease, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "database service is closed"}
	}
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	owned, cancel := context.WithCancel(ctx)
	lease := &operationLease{owner: o, live: true, cancel: cancel}
	lease.stop = context.AfterFunc(o.root, cancel)
	o.count++
	return owned, lease, nil
}
func (l *operationLease) retain() *operationLease {
	if l == nil {
		return nil
	}
	o := l.owner
	o.mu.Lock()
	defer o.mu.Unlock()
	if !l.live {
		return nil
	}
	o.count++
	return &operationLease{owner: o, live: true}
}
func (l *operationLease) release() {
	if l == nil {
		return
	}
	o := l.owner
	o.mu.Lock()
	if !l.live {
		o.mu.Unlock()
		return
	}
	l.live = false
	o.count--
	if o.closed && o.count == 0 {
		close(o.joined)
	}
	o.mu.Unlock()
	if l.stop != nil {
		l.stop()
	}
	if l.cancel != nil {
		l.cancel()
	}
}
func (o *operationOwner) closeAdmission() <-chan struct{} {
	o.mu.Lock()
	if !o.closed {
		o.closed = true
		if o.count == 0 {
			close(o.joined)
		}
	}
	done := o.joined
	o.mu.Unlock()
	o.cancel()
	return done
}

// AdmitOperation owns the entire host operation until release, even if the
// request stopped waiting. Detached callers must admit AFTER WithoutCancel.
func (s *Service) AdmitOperation(ctx context.Context) (context.Context, func(), error) {
	owned, lease, e := s.operations.admit(ctx)
	if e != nil {
		return nil, nil, e
	}
	return owned, lease.release, nil
}
