package app

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/desktop/supervisor"
	"otto/internal/processidentity"
	"path/filepath"
	"strings"
	"sync"
)

type OwnedShell interface {
	RunOwned(context.Context, OwnedBoot) error
}

// OwnedDaemonLifetime is the captured original child owner, never a PID or a
// shared installed supervisor. Close joins its already-running sole Wait.
type OwnedDaemonLifetime interface {
	Close(context.Context) error
	ShutdownComplete() bool
}

type OwnedBoot struct {
	DaemonLifetime OwnedDaemonLifetime
	Continuity     *ContinuityBoot
	Version        string
	APIOrigin      string
	AssetHandler   http.Handler
	StateDir       string
	Peer           supervisor.PeerDeployment
	// Captured only from the original acquired child handle, not Ready or JS.
	ExpectedDaemon processidentity.Basic
}
type ownedNativeShell struct {
	run    func(context.Context, Boot, nativeRunCapabilities) error
	driver func(processidentity.Basic) (installedPeerDriver, error)
}

func NewOwnedNativeShell() (OwnedShell, error) {
	shell, e := NewNativeShell()
	if e != nil {
		return nil, e
	}
	common, ok := shell.(interface {
		run(context.Context, Boot, nativeRunCapabilities) error
	})
	if !ok {
		return nil, errors.New("shared native runner unavailable")
	}
	return &ownedNativeShell{run: common.run, driver: platformOwnedPeerDriver}, nil
}

// oneOwnedPeerSource is one immutable acquired child deployment. EOF is terminal:
// unlike installed mode, no supervisor command/retry can select another daemon.
type oneOwnedPeerSource struct {
	mu         sync.Mutex
	subscribed bool
	change     supervisor.PeerChange
}

func (s *oneOwnedPeerSource) SubscribePeerChanges() (<-chan supervisor.PeerChange, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subscribed {
		return nil, nil, errors.New("owned peer already subscribed")
	}
	s.subscribed = true
	c := make(chan supervisor.PeerChange, 1)
	c <- s.change
	var once sync.Once
	return c, func() { once.Do(func() { close(c) }) }, nil
}
func ownedExpected(v processidentity.Basic) processidentity.Basic {
	if v.RealUID != nil {
		x := *v.RealUID
		v.RealUID = &x
	}
	if v.Executable != nil {
		x := *v.Executable
		v.Executable = &x
	}
	return v
}
func (b OwnedBoot) validate() error {
	if b.DaemonLifetime == nil || b.AssetHandler == nil || b.ExpectedDaemon.PID == 0 || b.ExpectedDaemon.Zombie || b.ExpectedDaemon.RealUID == nil || b.ExpectedDaemon.Executable == nil || b.ExpectedDaemon.Birth.Seconds == 0 || !filepath.IsAbs(*b.ExpectedDaemon.Executable) {
		return errors.New("owned native shell requires its original live child incarnation and lifetime")
	}
	if _, e := ownedOrigin(strings.TrimPrefix(b.APIOrigin, "http://")); e != nil || !strings.HasPrefix(b.APIOrigin, "http://") {
		return errors.New("owned native shell requires its actual bound loopback origin")
	}
	if !b.Peer.AllowWailsNativeOrigin || !filepath.IsAbs(b.Peer.SocketPath) || !filepath.IsAbs(b.Peer.Daemon.Path) || !filepath.IsAbs(b.Peer.Desktop.Path) || len(b.Peer.Daemon.SHA256) != 64 || len(b.Peer.Desktop.SHA256) != 64 {
		return errors.New("owned native shell requires captured paired deployment selectors")
	}
	return nil
}
func (s *ownedNativeShell) RunOwned(ctx context.Context, b OwnedBoot) (observedRunErr error) {
	entryCtx, profileLease, profileOwner, entryErr := enterContinuityProfile(ctx, b.Continuity)
	if entryErr != nil {
		return entryErr
	}
	ctx = entryCtx
	defer func() { observedRunErr = finishContinuityProfile(profileLease, profileOwner, observedRunErr) }()

	if ctx == nil || s == nil || s.run == nil || s.driver == nil {
		return errors.New("owned native shell requires actual shared runner")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := b.validate(); e != nil {
		return e
	}
	driver, e := s.driver(ownedExpected(b.ExpectedDaemon))
	if e != nil {
		return e
	}
	source := &oneOwnedPeerSource{change: supervisor.PeerChange{Epoch: 1, Deployment: b.Peer}}
	peer := newInstalledPeerState(ctx, source, driver)
	observeOwnedNativePeer(peer, ownedExpected(b.ExpectedDaemon))
	// The original child Ready was already received; capture still waits for the
	// common runner's genuine document-ready signal and actual native attachment.
	e = s.run(ctx, Boot{Version: b.Version, APIOrigin: b.APIOrigin, AssetHandler: b.AssetHandler, StateDir: b.StateDir, Continuity: b.Continuity}, nativeRunCapabilities{owned: peer, ownedDaemon: b.DaemonLifetime})
	peerErr := peer.Close(context.Background())
	// This fallback also covers a runner error before native construction. The
	// normal quit path already joined this same original capability off-main.
	daemonErr := b.DaemonLifetime.Close(context.Background())
	if !b.DaemonLifetime.ShutdownComplete() {
		daemonErr = errors.Join(daemonErr, errors.New("owned original daemon Wait remains unjoined"))
	}
	closeErr := errors.Join(peerErr, daemonErr)
	retainContinuityProfile(profileLease, closeErr)
	return errors.Join(e, closeErr)
}
