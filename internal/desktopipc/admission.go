//go:build darwin || linux

package desktopipc

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// AcknowledgmentMode is captured endpoint policy, never a peer-selected PID or
// registration claim. TransportOnly keeps the original version1 contract.
type AcknowledgmentMode uint8

const (
	TransportOnly AcknowledgmentMode = iota
	CollectorAdmission
)
const (
	admissionPending uint32 = iota
	admissionConfirming
	admissionConfirmed
	admissionAborted
)

// PendingPeer retains an authenticated connection before collector admission.
// Root composition must call the actual collector's RegisterDesktopPeer first,
// then ConfirmAdmission. Failure closes/joins that partial registration and this
// owner. Confirmation transfers live connection ownership to Peer; subsequent
// PendingPeer.Close only joins the completed handshake, not that connection.
type PendingPeer struct{ state *pendingAdmission }
type pendingAdmission struct {
	peer             *VerifiedPeer
	original         context.Context
	status           atomic.Uint32
	finishOnce       sync.Once
	finished, joined chan struct{}
}

func (PendingPeer) MarshalJSON() ([]byte, error) {
	return nil, errors.New("desktop IPC pending admission is not serializable")
}
func (*PendingPeer) UnmarshalJSON([]byte) error {
	return errors.New("desktop IPC pending admission has no JSON issuer")
}

var _ json.Marshaler = PendingPeer{}

func (s *Server) Accept(ctx context.Context) (*VerifiedPeer, error) {
	if s == nil || s.options.Mode != TransportOnly {
		return nil, ErrProtocol
	}
	return s.accept(ctx, true)
}
func (s *Server) AcceptPending(ctx context.Context) (*PendingPeer, error) {
	if s == nil || s.options.Mode != CollectorAdmission {
		return nil, ErrProtocol
	}
	peer, err := s.accept(ctx, false)
	if err != nil {
		return nil, err
	}
	pending := &pendingAdmission{peer: peer, original: ctx, finished: make(chan struct{}), joined: make(chan struct{})}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		pending.abort()
		return nil, ErrClosed
	}
	s.work.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.work.Done()
		defer close(pending.joined)
		select {
		case <-pending.finished:
		case <-ctx.Done():
		case <-peer.Done():
		}
		if pending.status.Load() == admissionConfirmed {
			return
		}
		pending.abort()
		<-peer.state.joined
	}()
	return &PendingPeer{pending}, nil
}
func (p *pendingAdmission) finish() { p.finishOnce.Do(func() { close(p.finished) }) }
func (p *pendingAdmission) abort() {
	for {
		current := p.status.Load()
		if current == admissionConfirmed {
			return
		}
		if current == admissionAborted {
			break
		}
		if p.status.CompareAndSwap(current, admissionAborted) {
			break
		}
	}
	p.peer.state.revoke()
	_ = p.peer.state.conn.Close()
	p.finish()
}
func (p *PendingPeer) Peer() *VerifiedPeer {
	if p == nil || p.state == nil {
		return nil
	}
	return p.state.peer
}
func (p *PendingPeer) ConfirmAdmission(ctx context.Context) error {
	if p == nil || p.state == nil || ctx == nil {
		return ErrUnauthorized
	}
	state := p.state
	if err := ctx.Err(); err != nil {
		state.abort()
		return err
	}
	if err := state.original.Err(); err != nil {
		state.abort()
		return err
	}
	if !state.status.CompareAndSwap(admissionPending, admissionConfirming) {
		return ErrClosed
	}
	// Recheck the authenticated identity and selected artifact at the final
	// authority boundary, retaining admission until the acknowledgment completes.
	lease, err := state.peer.Acquire(ctx, state.peer.state.inspector)
	if err != nil {
		state.abort()
		return err
	}
	defer lease.Release()
	conn := state.peer.state.conn
	// The original connection still has its bounded handshake deadline. Caller
	// cancellation also interrupts a blocked write without locking out Close.
	stop := closeOnCancel(ctx, conn)
	err = writeFull(conn, control("OTTO-REG", nil))
	stop()
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = state.original.Err()
	}
	if err == nil {
		err = state.peer.state.ctx.Err()
	}
	if err == nil {
		err = conn.SetDeadline(time.Time{})
	}
	if err != nil {
		state.abort()
		return err
	}
	if !state.status.CompareAndSwap(admissionConfirming, admissionConfirmed) {
		state.abort()
		return ErrClosed
	}
	state.finish()
	<-state.joined
	return nil
}
func (p *PendingPeer) Close(ctx context.Context) error {
	if p == nil || p.state == nil {
		return nil
	}
	if ctx == nil {
		return ErrUnauthorized
	}
	p.state.abort()
	select {
	case <-p.state.joined:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *PendingPeer) ShutdownComplete() bool {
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
