package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/spa"
	"path/filepath"
	"sync"
)

// InstalledShell uses the process main thread, as Shell does, but receives no
// owned in-process daemon. Its native cleanup must Drain before host teardown.
type InstalledShell interface {
	RunInstalled(context.Context, InstalledBoot) error
}
type InstalledBoot struct {
	Continuity   *ContinuityBoot
	Version      string
	APIOrigin    string
	AssetHandler http.Handler
	StateDir     string
	WindowState  *InstalledWindowState
	Supervisor   *supervisor.Host
	Lifecycle    *InstalledLifecycle
}
type InstalledOptions struct {
	Continuity *ContinuityBoot
	Version    string
	Supervisor *supervisor.Host
	Shell      InstalledShell
	// Assets must be selected from the captured finished bundle by composition.
	// This entrypoint never discovers a cwd distribution or reads user credentials.
	Assets   spa.AssetLoader
	StateDir string
	// WindowStateDataDir is the captured rewrite/profile data directory; it
	// never selects an ambient user profile. Root-to-desktop migration runs only
	// when a verified ownership proof is bound via Continuity or WindowState.
	WindowStateDataDir string
	WindowState        *InstalledWindowState
	OnWindowStateError func(error)
	// Peer is a copied supervisor-owned deployment selector, never readiness or
	// a page-supplied endpoint. NativeTelemetry requires the exact paired plan.
	Peer            *supervisor.PeerDeployment
	NativeTelemetry bool
}

// InstalledLifecycle owns background ensure, optional authenticated peer work,
// and the actual supervisor service. Construction is inert; only binding the
// actual native host starts work.
type InstalledLifecycle struct {
	mu                   sync.Mutex
	host                 *supervisor.Host
	ctx                  context.Context
	cancel               context.CancelFunc
	started, closed      bool
	startupDone, joined  chan struct{}
	report               bridge.DaemonReport
	startupErr, closeErr error
	closeOnce            sync.Once
	peer                 *installedPeerLifetime
}

func NewInstalledLifecycle(parent context.Context, host *supervisor.Host) (*InstalledLifecycle, error) {
	if parent == nil || host == nil || host.APIOrigin() == "" {
		return nil, errors.New("installed desktop requires its actual live supervisor")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	return &InstalledLifecycle{host: host, ctx: ctx, cancel: cancel, startupDone: make(chan struct{}), joined: make(chan struct{})}, nil
}

// BindNativeHost must run before exposing local documents. The native Host owns
// the exact EventRouter used by its privileged transport; page identifiers do
// not select this binding. Native capture still waits for the genuine shared
// runner document callback; only the real REG exchange can admit the collector.
func (l *InstalledLifecycle) BindNativeHost(host *nativebridge.Host) error {
	if host == nil {
		return errors.New("actual native host is required")
	}
	if err := l.bindEvents(host.Events()); err != nil {
		return err
	}
	if l.peer != nil {
		return l.peer.bind(host, l.startupDone)
	}
	return nil
}

// This trusted Go callback is signaled only by the same shared Wails runner's
// actual document-ready hook. The platform capture still validates attachment.
func (l *InstalledLifecycle) nativeDocumentReady(ctx context.Context, host *nativebridge.Host) error {
	if l == nil || l.peer == nil {
		return nil
	}
	return l.peer.documentReady(ctx, host)
}

// Portable fixtures bind a genuine Go EventRouter without claiming AppKit proof.
func (l *InstalledLifecycle) bindEvents(events *bridge.EventRouter) error {
	if l == nil || events == nil {
		return errors.New("actual installed native event router is required")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.started || l.ctx.Err() != nil {
		return errors.New("installed native startup already accepted or closed")
	}
	if err := l.host.BindEvents(events); err != nil {
		return err
	}
	l.started = true
	go func() {
		report, err := l.host.EnsureAndPublish(l.ctx)
		l.mu.Lock()
		l.report, l.startupErr = report, err
		l.mu.Unlock()
		close(l.startupDone)
	}()
	return nil
}
func (l *InstalledLifecycle) StartupDone() <-chan struct{} {
	if l == nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	return l.startupDone
}

// StartupResult preserves nonfatal startup diagnostics. A failed health report
// never cancels the UI or manufactures a successful daemon registration.
func (l *InstalledLifecycle) StartupResult() (bridge.DaemonReport, error, bool) {
	if l == nil {
		return bridge.DaemonReport{}, errors.New("installed owner unavailable"), true
	}
	select {
	case <-l.startupDone:
	default:
		return bridge.DaemonReport{}, nil, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	report := l.report
	if report.DaemonVersion != nil {
		version := *report.DaemonVersion
		report.DaemonVersion = &version
	}
	return report, l.startupErr, l.started
}
func (l *InstalledLifecycle) Drain(ctx context.Context) error {
	if l == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("nil installed drain context")
	}
	l.closeOnce.Do(func() {
		l.mu.Lock()
		l.closed = true
		l.cancel()
		if !l.started {
			close(l.startupDone)
		}
		l.mu.Unlock()
		go func() {
			peerDone := make(chan error, 1)
			go func() { peerDone <- l.peer.Close(context.Background()) }()
			// Host.Close fences all four commands, cancels/joins owned supervisor work,
			// and retires event publication. Fence it while peer cleanup is held;
			// both owners join before the actual native Host can be torn down.
			// Closing the supervisor never bootouts the persistent daemon job.
			hostErr := l.host.Close(context.Background())
			l.closeErr = errors.Join(<-peerDone, hostErr)
			<-l.startupDone
			close(l.joined)
		}()
	})
	select {
	case <-l.joined:
		return l.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (l *InstalledLifecycle) ShutdownComplete() bool {
	if l == nil {
		return true
	}
	select {
	case <-l.joined:
		return true
	default:
		return false
	}
}

// RunInstalled serves the native UI before daemon readiness. Unlike Run it
// creates no Server, waits on no Ready channel, and never kills the installed
// daemon when the shell exits. Startup diagnostics remain observable separately.
func RunInstalled(ctx context.Context, o InstalledOptions) (observedRunErr error) {
	entryCtx, profileLease, profileOwner, entryErr := enterContinuityProfile(ctx, o.Continuity)
	if entryErr != nil {
		return entryErr
	}
	ctx = entryCtx
	defer func() { observedRunErr = finishContinuityProfile(profileLease, profileOwner, observedRunErr) }()

	if ctx == nil || o.Supervisor == nil || o.Shell == nil || o.Assets == nil {
		return errors.New("installed desktop requires captured supervisor, shell and finished UI assets")
	}
	if o.NativeTelemetry != (o.Peer != nil) {
		return errors.New("installed native telemetry requires an explicit paired peer endpoint and opt-in")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if index, ok := o.Assets("index.html"); !ok || len(index) == 0 {
		return errors.New("installed UI index.html is missing or empty")
	}
	origin := o.Supervisor.APIOrigin()
	pluginDataDir := o.WindowStateDataDir
	if pluginDataDir == "" && o.StateDir != "" {
		pluginDataDir = filepath.Dir(o.StateDir)
	}
	assets, err := spa.NewNativeWithFirstPartyPlugins(o.Assets, origin, spa.ResolveFirstPartyPluginDir(os.LookupEnv, pluginDataDir))
	if err != nil {
		return err
	}
	lifecycle, err := NewInstalledLifecycle(ctx, o.Supervisor)
	if err != nil {
		return err
	}
	if o.Peer != nil {
		lifecycle.peer, err = newInstalledPeer(lifecycle.ctx, o.Supervisor, *o.Peer)
		if err != nil {
			lifecycle.cancel()
			return err
		}
	}
	windowState := newInstalledWindowStateFromOptions(o)
	shellErr := o.Shell.RunInstalled(ctx, InstalledBoot{Version: o.Version, APIOrigin: origin, AssetHandler: assets, StateDir: o.StateDir, WindowState: windowState, Supervisor: o.Supervisor, Lifecycle: lifecycle, Continuity: o.Continuity})
	// The native shell also drains before bridge cleanup; this closes early-error
	// paths and retains reachable ownership until all background work has joined.
	closeErr := lifecycle.Drain(context.Background())
	retainContinuityProfile(profileLease, closeErr)
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), shellErr, closeErr)
	}
	return errors.Join(shellErr, closeErr)
}
