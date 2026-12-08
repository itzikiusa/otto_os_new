//go:build darwin || linux

package desktopipc

import (
	"context"
	"errors"
	"net"
	"otto/internal/processidentity"
	"sync"
)

// VerifiedPeer is issued only by an authenticated accepted kernel connection.
// Its zero value grants nothing. No wire issuer or payload PID exists.
type VerifiedPeer struct{ state *peerState }
type peerState struct {
	ctx       context.Context
	cancel    context.CancelFunc
	inspector *processidentity.Inspector
	identity  processidentity.Basic
	trusted   *trustedFile
	conn      *net.UnixConn
	mu        sync.Mutex
	closed    bool
	work      sync.WaitGroup
	joined    chan struct{}
}
type Lease struct{ state *leaseState }
type leaseState struct {
	ctx      context.Context
	identity processidentity.Basic
	release  func()
	once     sync.Once
}

func (VerifiedPeer) MarshalJSON() ([]byte, error) {
	return nil, errors.New("desktop IPC capability is not serializable")
}
func (Lease) MarshalJSON() ([]byte, error) {
	return nil, errors.New("desktop IPC lease is not serializable")
}
func (p *peerState) done() <-chan struct{} {
	if p == nil || p.ctx == nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	return p.ctx.Done()
}
func (p *peerState) revoke() {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		p.cancel()
	}
	p.mu.Unlock()
}

// Acquire holds admitted sampling until Release. The future collector must keep
// this lease across actual sampling, not just copy Identity and release early.
func (p *peerState) acquire(ctx context.Context, inspector *processidentity.Inspector) (*Lease, error) {
	if ctx == nil {
		return nil, ErrUnauthorized
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.ctx == nil || p.inspector == nil || inspector != p.inspector {
		return nil, ErrUnauthorized
	}
	p.mu.Lock()
	if p.closed || p.ctx.Err() != nil {
		p.mu.Unlock()
		return nil, ErrClosed
	}
	p.work.Add(1)
	p.mu.Unlock()
	// Peer revocation is the parent of admitted sampling. Caller cancellation is
	// linked too, and Release joins that callback before relinquishing admission.
	owned, cancel := context.WithCancel(p.ctx)
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(done); cancel() })
	cleanup := func() {
		if !stop() {
			<-done
		}
		cancel()
		p.work.Done()
	}
	success := false
	defer func() {
		if !success {
			cleanup()
		}
	}()
	id, err := inspectPeer(owned, inspector, uint32(p.identity.PID), *p.identity.RealUID, p.trusted, &p.identity)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	closed := p.closed || p.ctx.Err() != nil
	p.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := owned.Err(); err != nil {
		return nil, err
	}
	success = true
	return &Lease{state: &leaseState{ctx: owned, identity: id, release: cleanup}}, nil
}

func (l *Lease) Identity() processidentity.Basic {
	if l == nil || l.state == nil {
		return processidentity.Basic{}
	}
	return cloneIdentity(l.state.identity)
}
func (l *Lease) Release() {
	if l != nil && l.state != nil {
		l.state.once.Do(func() {
			if l.state.release != nil {
				l.state.release()
			}
		})
	}
}
func (p *peerState) close(ctx context.Context) error {
	if p == nil || p.ctx == nil {
		return nil
	}
	if ctx == nil {
		return ErrUnauthorized
	}
	p.revoke()
	_ = p.conn.Close()
	select {
	case <-p.joined:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *VerifiedPeer) Done() <-chan struct{} {
	if p == nil {
		return (*peerState)(nil).done()
	}
	return p.state.done()
}
func (p *VerifiedPeer) Acquire(ctx context.Context, inspector *processidentity.Inspector) (*Lease, error) {
	if p == nil {
		return nil, ErrUnauthorized
	}
	return p.state.acquire(ctx, inspector)
}
func (p *VerifiedPeer) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	return p.state.close(ctx)
}

func (l *Lease) Context() context.Context {
	if l != nil && l.state != nil && l.state.ctx != nil {
		return l.state.ctx
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}
func (p *VerifiedPeer) ShutdownComplete() bool {
	if p == nil || p.state == nil {
		return true
	}
	select {
	case <-p.state.joined:
		return true
	default:
		return false
	}
}
func (*VerifiedPeer) UnmarshalJSON([]byte) error {
	return errors.New("desktop IPC capability has no JSON issuer")
}
func (*Lease) UnmarshalJSON([]byte) error { return errors.New("desktop IPC lease has no JSON issuer") }
