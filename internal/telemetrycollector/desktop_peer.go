//go:build darwin || linux

package telemetrycollector

import (
	"context"
	"errors"
	"otto/internal/desktopipc"
	"otto/internal/processidentity"
	"sync"
)

// peerDesktopOwner is issued only from an actual kernel-authenticated live IPC
// peer. It cannot be manufactured from a PID, JSON receipt or native facts DTO.
// Each sampling lease remains held through the last publication fence.
type peerDesktopOwner struct {
	peer            *desktopipc.VerifiedPeer
	stopOnce        sync.Once
	stopped, joined chan struct{}
}

func (p *peerDesktopOwner) Identity(ctx context.Context, i *processidentity.Inspector) (processidentity.Basic, error) {
	lease, err := p.peer.Acquire(ctx, i)
	if err != nil {
		return processidentity.Basic{}, err
	}
	defer lease.Release()
	return lease.Identity(), nil
}
func (p *peerDesktopOwner) Done() <-chan struct{} { return p.peer.Done() }
func (p *peerDesktopOwner) sampleLease(ctx context.Context, i *processidentity.Inspector) (context.Context, func(), error) {
	lease, err := p.peer.Acquire(ctx, i)
	if err != nil {
		return nil, nil, err
	}
	return lease.Context(), lease.Release, nil
}
func (p *peerDesktopOwner) stop() { p.stopOnce.Do(func() { close(p.stopped) }) }
func (p *peerDesktopOwner) join(ctx context.Context) error {
	select {
	case <-p.joined:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RegisterDesktopPeer is additive to RegisterDesktopHost. Authentication of the
// transport is not telemetry admission: native-pending mode, live shared sampler,
// exact Inspector and actual host coalition are still required. Config consent
// remains the existing sampler's authority; this call does not enable it.
func (s *Service) RegisterDesktopPeer(ctx context.Context, peer *desktopipc.VerifiedPeer) (*DesktopRegistration, error) {
	if ctx == nil || peer == nil {
		return nil, errors.New("desktop telemetry requires an actual live kernel peer")
	}
	s.mu.Lock()
	sampler, closed, mode := s.sampler, s.closed, s.hostMode
	s.mu.Unlock()
	if mode != HostModeNativePending {
		return nil, errors.New("desktop telemetry registration requires native-pending host mode")
	}
	if closed || sampler == nil {
		return nil, errors.New("desktop telemetry requires a live managed sampler")
	}
	inspector, ok := sampler.identity.(*processidentity.Inspector)
	if !ok || inspector == nil {
		return nil, errors.New("desktop telemetry requires its actual shared inspector")
	}
	lease, err := peer.Acquire(ctx, inspector)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	id := lease.Identity()
	if _, present, err := sampler.raw.ResourceCoalition(lease.Context(), id); err != nil || !present {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("native desktop resource coalition is unavailable")
	}
	if err := lease.Context().Err(); err != nil {
		return nil, err
	}
	owner := &peerDesktopOwner{peer: peer, stopped: make(chan struct{}), joined: make(chan struct{})}
	registration := newDesktopRegistration(s, inspector, owner, id, inspector, sampler.raw)
	s.mu.Lock()
	if s.closed || s.sampler != sampler || s.hostMode != HostModeNativePending || s.desktop != nil {
		s.mu.Unlock()
		return nil, errors.New("desktop telemetry registration changed or already exists")
	}
	// Join ownership is registered under the same close fence as publication. A
	// timed-out detached registration cannot let Service.Close release its state.
	s.jobs.Add(1)
	s.desktop = registration
	s.mu.Unlock()
	go func() {
		defer s.endJob()
		defer close(owner.joined)
		select {
		case <-owner.Done():
		case <-owner.stopped:
		case <-s.stopContext.Done():
		}
		_ = registration.closeRegistration(context.Background())
	}()
	return registration, nil
}

func (p *peerDesktopOwner) shutdownComplete() bool {
	select {
	case <-p.joined:
		return true
	default:
		return false
	}
}
