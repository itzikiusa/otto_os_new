package app

import (
	"context"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

// The single native runner receives this Go-owned capability, never a page DTO.
// The ordinary development Boot and its owned daemon lifetime remain separate.
type nativeRunCapabilities struct {
	installed   *InstalledLifecycle
	owned       *installedPeerLifetime
	ownedDaemon OwnedDaemonLifetime
	selected    *selectedOwnedRuntime
}

func (c nativeRunCapabilities) services(services bridge.Services) bridge.Services {
	if c.installed != nil {
		services.Daemon = c.installed.host
	}
	return services
}
func (c nativeRunCapabilities) bindNative(host *nativebridge.Host) error {
	if c.selected != nil {
		return c.selected.bind(host)
	}
	if c.owned != nil {
		ready := make(chan struct{})
		close(ready)
		return c.owned.bind(host, ready)
	}
	if c.installed == nil {
		return nil
	}
	return c.installed.BindNativeHost(host)
}
func (c nativeRunCapabilities) nativeDocumentReady(ctx context.Context, host *nativebridge.Host) error {
	if c.selected != nil {
		return nil
	} // Selected admission is gated by actual authorized pre-App RPC, not page load completion.
	if c.owned != nil {
		return c.owned.documentReady(ctx, host)
	}
	if c.installed == nil {
		return nil
	}
	return c.installed.nativeDocumentReady(ctx, host)
}
func (c nativeRunCapabilities) restart(ctx context.Context) error {
	if c.installed == nil {
		return bridge.ErrUnavailable
	}
	_, err := c.installed.host.DaemonRestart(ctx)
	return err
}
func (c nativeRunCapabilities) closeBeforeNative(ctx context.Context, cleanup func() error) error {
	if c.selected != nil {
		err := c.selected.Close(ctx)
		if !c.selected.ShutdownComplete() {
			return errors.Join(err, errors.New("selected original child and native peer must join before native cleanup"))
		}
		nativeErr := cleanup()
		if nativeErr == nil {
			c.selected.markNativeRetired()
		}
		return errors.Join(err, nativeErr)
	}
	if c.owned != nil {
		err := c.owned.Close(ctx)
		if !c.owned.ShutdownComplete() {
			return errors.Join(err, errors.New("owned external native peer must join before native cleanup"))
		}
		if c.ownedDaemon == nil {
			return errors.Join(err, errors.New("owned original daemon lifetime unavailable before native cleanup"))
		}
		daemonErr := c.ownedDaemon.Close(ctx)
		if !c.ownedDaemon.ShutdownComplete() {
			return errors.Join(err, daemonErr, errors.New("owned original daemon Wait must join before native cleanup"))
		}
		return errors.Join(err, daemonErr, cleanup())
	}
	if c.installed == nil {
		return cleanup()
	}
	err := c.installed.Drain(ctx)
	if !c.installed.ShutdownComplete() {
		return errors.Join(err, errors.New("installed supervisor must join before native cleanup"))
	}
	return errors.Join(err, cleanup())
}

type installedNativeShell struct {
	run func(context.Context, Boot, nativeRunCapabilities) error
}

func (s *installedNativeShell) RunInstalled(ctx context.Context, b InstalledBoot) (observedRunErr error) {
	entryCtx, profileLease, profileOwner, entryErr := enterContinuityProfile(ctx, b.Continuity)
	if entryErr != nil {
		return entryErr
	}
	ctx = entryCtx
	defer func() { observedRunErr = finishContinuityProfile(profileLease, profileOwner, observedRunErr) }()

	if ctx == nil || s == nil || s.run == nil || b.Supervisor == nil || b.Lifecycle == nil || b.AssetHandler == nil {
		return errors.New("installed native shell requires captured assets, supervisor and lifecycle")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	b.Lifecycle.mu.Lock()
	paired := b.Lifecycle.host == b.Supervisor && !b.Lifecycle.closed && b.Lifecycle.ctx.Err() == nil
	b.Lifecycle.mu.Unlock()
	if !paired || b.APIOrigin == "" || b.APIOrigin != b.Supervisor.APIOrigin() {
		return errors.New("installed native shell authority does not match captured lifecycle and origin")
	}
	capabilities := nativeRunCapabilities{installed: b.Lifecycle}
	// The common runner drains before native teardown. This fallback owns failure
	// paths before its native cleanup graph has been constructed or bound.
	err := s.run(ctx, Boot{Version: b.Version, APIOrigin: b.APIOrigin, AssetHandler: b.AssetHandler, StateDir: b.StateDir, WindowState: b.WindowState, Continuity: b.Continuity}, capabilities)
	closeErr := b.Lifecycle.Drain(context.Background())
	retainContinuityProfile(profileLease, closeErr)
	return errors.Join(err, closeErr)
}
