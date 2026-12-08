package app

import (
	"context"
	"errors"
	"otto/internal/adoption"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/ownedchild"
	"otto/internal/desktop/supervisor"
	"otto/internal/processidentity"
	"sync"
)

var retainedSelectedOwnedRuns sync.Map

// Only RunSelected constructs this owner. Its child launcher and peer driver
// are original Go capabilities; JavaScript cannot supply either implementation.
type selectedOwnedRuntime struct {
	mu                     sync.Mutex
	ctx                    context.Context
	cancel                 context.CancelFunc
	boot                   SelectedOwnedBoot
	selection              adoption.HostSelection
	origin                 string
	committed              bool
	driver                 func(processidentity.Basic) (installedPeerDriver, error)
	host                   *nativebridge.Host
	child                  *selectedChildOwner
	peer                   *installedPeerLifetime
	started, closed        bool
	startupDone, watchDone chan struct{}
	startupErr             error
}

func newSelectedOwnedRuntime(parent context.Context, b SelectedOwnedBoot, selection adoption.HostSelection, origin string, committed bool, driver func(processidentity.Basic) (installedPeerDriver, error)) *selectedOwnedRuntime {
	ctx, cancel := context.WithCancel(parent)
	b.Environment = append([]string{}, b.Environment...)
	r := &selectedOwnedRuntime{ctx: ctx, cancel: cancel, boot: b, selection: selection, origin: origin, committed: committed, driver: driver, startupDone: make(chan struct{}), watchDone: make(chan struct{})}
	go func() {
		defer close(r.watchDone)
		<-r.startupDone
		r.mu.Lock()
		child, err := r.child, r.startupErr
		r.mu.Unlock()
		if child == nil {
			return
		}
		<-child.done
		r.mu.Lock()
		unexpected := !r.closed && err == nil
		r.mu.Unlock()
		if unexpected {
			r.cancel()
		}
	}()
	return r
}
func (r *selectedOwnedRuntime) bind(host *nativebridge.Host) error {
	if r == nil || host == nil {
		return bridge.ErrUnavailable
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.host != nil || r.closed || r.ctx.Err() != nil {
		return bridge.ErrUnavailable
	}
	r.host = host
	return nil
}
func (r *selectedOwnedRuntime) currentCaller(ctx context.Context, caller bridge.Caller) error {
	r.mu.Lock()
	host, closed := r.host, r.closed
	r.mu.Unlock()
	if host == nil || closed {
		return bridge.ErrUnavailable
	}
	return host.WithNativeCaller(ctx, caller, func(nativebridge.NativeView) error { return nil })
}
func (r *selectedOwnedRuntime) ensureStarted(ctx context.Context, caller bridge.Caller, first bool) error {
	if ctx == nil {
		return bridge.ErrUnavailable
	}
	if err := r.currentCaller(ctx, caller); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closed || r.committed == first || r.host == nil {
		r.mu.Unlock()
		return bridge.ErrUnavailable
	}
	starter := !r.started
	if starter {
		r.started = true
	}
	done := r.startupDone
	r.mu.Unlock()
	if starter {
		err := r.start(ctx, caller, first)
		r.mu.Lock()
		r.startupErr = err
		close(r.startupDone)
		r.mu.Unlock()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		r.mu.Lock()
		err := r.startupErr
		r.mu.Unlock()
		return err
	}
}
func (r *selectedOwnedRuntime) start(ctx context.Context, caller bridge.Caller, first bool) error {
	request := r.boot.Request
	var activation *adoption.Activation
	if first {
		if r.boot.CapturedOwner == nil {
			return bridge.ErrUnavailable
		}
		active, err := r.boot.Prepared.ActivateNormal(ctx, r.boot.CapturedOwner)
		if err != nil {
			return err
		}
		activation = active
		claim, err := active.StartupClaim(ctx)
		if err != nil {
			return err
		}
		request.Adoption = &claim
	} else {
		request.Adoption = nil
	} // Committed restart never replays old activation.
	if err := r.ctx.Err(); err != nil {
		return err
	}
	transfer, err := r.boot.Endpoint.Duplicate()
	if err != nil {
		return err
	}
	defer transfer.Close()
	launcher, err := ownedchild.NewLauncherWithListener(request, r.boot.Environment, r.boot.Stdout, r.boot.Stderr, transfer)
	if err != nil {
		return err
	}
	child := newSelectedChildOwner(r.ctx, request, launcher.Start, func(owner context.Context, ready ownedchild.Ready) error {
		if "http://"+ready.Address != r.origin {
			return errors.New("owned daemon Ready differs from retained original socket")
		}
		inspector, err := processidentity.NewInspector()
		if err != nil {
			return err
		}
		pid := launcher.ProcessID()
		if pid <= 0 {
			return errors.New("original selected child handle unavailable")
		}
		expected, err := inspector.InspectBasic(owner, processidentity.PID(pid))
		if err != nil {
			return err
		}
		if expected == nil || expected.Zombie || expected.RealUID == nil || expected.Executable == nil {
			return errors.New("original selected daemon incarnation unavailable")
		}
		driver, err := r.driver(ownedExpected(*expected))
		if err != nil {
			return err
		}
		deployment := supervisor.PeerDeployment{Desktop: supervisor.PeerArtifact{Path: request.Desktop.Path, SHA256: request.Desktop.SHA256}, Daemon: supervisor.PeerArtifact{Path: request.Daemon.Path, SHA256: request.Daemon.SHA256}, SocketPath: request.SocketPath, AllowWailsNativeOrigin: true}
		source := &oneOwnedPeerSource{change: supervisor.PeerChange{Epoch: 1, Deployment: deployment}}
		peer := newInstalledPeerState(r.ctx, source, driver)
		r.mu.Lock()
		r.peer = peer
		host, closed := r.host, r.closed
		r.mu.Unlock()
		if closed {
			return bridge.ErrUnavailable
		}
		bound := make(chan struct{})
		close(bound)
		if err := peer.bind(host, bound); err != nil {
			return err
		}
		// This is the current authorized continuity RPC's actual WK frame, already
		// attached by Wails and validated by WithNativeCaller. Admission must not
		// wait for OnDomReady behind the pre-App asynchronous continuity barrier.
		if err := r.currentCaller(owner, caller); err != nil {
			return err
		}
		if err := peer.documentReady(owner, host); err != nil {
			return err
		}
		return peer.awaitAdmission(owner, host)
	})
	r.mu.Lock()
	r.child = child
	closed := r.closed
	r.mu.Unlock()
	if closed {
		_ = child.Close(context.Background())
		return bridge.ErrUnavailable
	}
	if err := child.Start(ctx); err != nil {
		return err
	}
	if err := r.assertCurrent(ctx, caller); err != nil {
		return err
	}
	if activation != nil {
		return activation.MarkReady(ctx, selectedNativeReadyProof{runtime: r, caller: caller})
	}
	return nil
}
func (r *selectedOwnedRuntime) ActivateNormal(ctx context.Context, caller bridge.Caller) error {
	return r.ensureStarted(ctx, caller, true)
}
func (r *selectedOwnedRuntime) AssertNormalReady(ctx context.Context, caller bridge.Caller) error {
	if r.committed {
		if err := r.ensureStarted(ctx, caller, false); err != nil {
			return err
		}
	}
	return r.assertCurrent(ctx, caller)
}
func (r *selectedOwnedRuntime) assertCurrent(ctx context.Context, caller bridge.Caller) error {
	if err := r.currentCaller(ctx, caller); err != nil {
		return err
	}
	r.mu.Lock()
	peer, child, host, closed := r.peer, r.child, r.host, r.closed
	r.mu.Unlock()
	if closed || peer == nil || child == nil || child.ShutdownComplete() || r.ctx.Err() != nil {
		return bridge.ErrUnavailable
	}
	if r.boot.Endpoint.Origin() != r.origin {
		return bridge.ErrUnavailable
	}
	if err := peer.assertAdmission(ctx, host); err != nil {
		return err
	}
	return r.currentCaller(ctx, caller)
}

type selectedNativeReadyProof struct {
	runtime *selectedOwnedRuntime
	caller  bridge.Caller
}

func (p selectedNativeReadyProof) AssertReady(ctx context.Context, generation, origin string) error {
	if p.runtime == nil || generation != p.runtime.selection.Generation || origin != p.runtime.origin {
		return bridge.ErrUnauthorized
	}
	return p.runtime.assertCurrent(ctx, p.caller)
}
func (r *selectedOwnedRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("selected shutdown requires context")
	}
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		if !r.started {
			r.started = true
			close(r.startupDone)
		}
	}
	r.mu.Unlock()
	r.cancel()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.startupDone:
	}
	r.mu.Lock()
	peer, child := r.peer, r.child
	r.mu.Unlock()
	var peerErr, childErr error
	if peer != nil {
		peerErr = peer.Close(ctx)
	}
	if child != nil {
		childErr = child.Close(ctx)
	}
	select {
	case <-ctx.Done():
		return errors.Join(peerErr, childErr, ctx.Err())
	case <-r.watchDone:
	}
	return errors.Join(peerErr, childErr)
}
func (r *selectedOwnedRuntime) ShutdownComplete() bool {
	if r == nil {
		return true
	}
	select {
	case <-r.startupDone:
	default:
		return false
	}
	select {
	case <-r.watchDone:
	default:
		return false
	}
	r.mu.Lock()
	peer, child := r.peer, r.child
	r.mu.Unlock()
	return (peer == nil || peer.ShutdownComplete()) && (child == nil || child.ShutdownComplete())
}

// Cleanup diagnostics and borrower retirement are separate facts. The caller
// invokes this only after actual native cleanup succeeded and all original
// child/peer/watcher owners joined. The outer entry still owns final release.
func (r *selectedOwnedRuntime) markNativeRetired() {
	if r == nil || r.ctx == nil || !r.ShutdownComplete() {
		return
	}
	lease, ok := r.ctx.Value(continuityProfileContextKey{}).(*continuityProfileLease)
	if ok && lease != nil {
		lease.retired.Store(true)
	} // Never clears an unproved latch.
}
