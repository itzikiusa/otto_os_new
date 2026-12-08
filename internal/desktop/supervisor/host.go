package supervisor

import (
	"context"
	"errors"
	"otto/internal/desktop/bridge"
	"sync"
)

// HostOptions are captured installation authority, not page-selected paths or
// window identifiers. Nil Commands selects the actual fixed Darwin runner.
// No install occurs until an explicit EnsureAndPublish/command call after bind.
type HostOptions struct {
	Bundle                                              *Bundle
	Peer                                                *PeerDeployment
	DistributionSeed                                    *DistributionSeed
	Home, DataDir, LogDir, Label, APIOrigin, AppVersion string
	UID                                                 uint32
	Commands                                            CommandRunner
	Clock                                               Clock
	Inspector                                           ProcessInspector
}

// Host completes the source command/event association without a synthetic event
// publisher during native host construction. Root binds the actual native
// EventRouter before exposing/loading local views and initiating startup ensure.
// Its lifecycle is separate from the development in-process daemon lifecycle.
type Host struct {
	service         *Service
	mu              sync.Mutex
	events          *bridge.EventRouter
	closed          bool
	peerEpoch       uint64
	peerSubscribers map[chan PeerChange]struct{}
}

var _ bridge.DaemonService = (*Host)(nil)

func NewHost(parent context.Context, o HostOptions) (*Host, error) {
	if o.Bundle == nil {
		return nil, errors.New("associated finished bundle is required")
	}
	if err := o.Bundle.Verify(); err != nil {
		return nil, err
	}
	if o.Peer != nil && o.Peer.Desktop.Path != o.Bundle.desktop {
		return nil, errors.New("peer desktop differs from associated bundle")
	}
	h := &Host{}
	s, err := New(parent, Options{Home: o.Home, DataDir: o.DataDir, LogDir: o.LogDir, Label: o.Label, APIOrigin: o.APIOrigin, AppVersion: o.AppVersion, UID: o.UID, Artifacts: o.Bundle.Artifacts(), Peer: o.Peer, DistributionSeed: o.DistributionSeed, Commands: o.Commands, Clock: o.Clock, Inspector: o.Inspector, Publish: h.publish})
	if err != nil {
		return nil, err
	}
	h.service = s
	return h, nil
}
func (h *Host) BindEvents(events *bridge.EventRouter) error {
	if h == nil {
		return bridge.ErrUnavailable
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ErrClosed
	}
	if events == nil {
		return errors.New("actual native event router is required")
	}
	if h.events != nil && h.events != events {
		return errors.New("installed daemon native event owner is already bound")
	}
	h.events = events
	return nil
}
func (h *Host) ready() error {
	if h == nil {
		return bridge.ErrUnavailable
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return ErrClosed
	}
	if h.service == nil || h.events == nil {
		return bridge.ErrUnavailable
	}
	return nil
}
func (h *Host) publish(ctx context.Context, report bridge.DaemonReport) error {
	h.mu.Lock()
	events, closed := h.events, h.closed
	h.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if events == nil {
		return bridge.ErrUnavailable
	}
	return events.DaemonState(ctx, report)
}
func (h *Host) DaemonStatus(ctx context.Context) (bridge.DaemonReport, error) {
	if err := h.ready(); err != nil {
		return bridge.DaemonReport{}, err
	}
	return h.service.DaemonStatus(ctx)
}
func (h *Host) DaemonStart(ctx context.Context) (bridge.DaemonReport, error) {
	return h.EnsureAndPublish(ctx)
}
func (h *Host) EnsureAndPublish(ctx context.Context) (bridge.DaemonReport, error) {
	if err := h.ready(); err != nil {
		return bridge.DaemonReport{}, err
	}
	defer h.peerCommandSettled()
	return h.service.EnsureAndPublish(ctx)
}
func (h *Host) DaemonRestart(ctx context.Context) (string, error) {
	if err := h.ready(); err != nil {
		return "", err
	}
	defer h.peerCommandSettled()
	return h.service.DaemonRestart(ctx)
}
func (h *Host) DaemonInstall(ctx context.Context) (string, error) {
	if err := h.ready(); err != nil {
		return "", err
	}
	defer h.peerCommandSettled()
	return h.service.DaemonInstall(ctx)
}

// Close fences native admission, cancels/joins only supervisor work, and retires
// the borrowed event pointer after callbacks have joined. It never bootouts the
// persistent installed daemon merely because its desktop shell has closed.
func (h *Host) Close(ctx context.Context) error {
	if h == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("nil close context")
	}
	h.mu.Lock()
	h.closed = true
	for ch := range h.peerSubscribers {
		close(ch)
		delete(h.peerSubscribers, ch)
	}
	h.mu.Unlock()
	if err := h.service.Close(ctx); err != nil {
		return err
	}
	h.mu.Lock()
	h.events = nil
	h.mu.Unlock()
	return nil
}
