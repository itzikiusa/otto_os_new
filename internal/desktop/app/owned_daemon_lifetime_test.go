package app

import (
	"context"
	"errors"
	"otto/internal/processidentity"
	"sync/atomic"
	"testing"
	"time"
)

type appDaemonLifetimeProbe struct {
	close  func(context.Context) error
	joined atomic.Bool
}

func (p *appDaemonLifetimeProbe) Close(ctx context.Context) error { return p.close(ctx) }
func (p *appDaemonLifetimeProbe) ShutdownComplete() bool          { return p.joined.Load() }

func TestOwnedDaemonCapabilityIsCapturedAndJoinsBeforeNativeRetirement(t *testing.T) {
	entered, release, native := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var peer *installedPeerLifetime
	lifetime := &appDaemonLifetimeProbe{}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	lifetime.close = func(ctx context.Context) error {
		if lifetime.joined.Load() {
			return nil
		}
		if peer == nil || !peer.ShutdownComplete() {
			t.Error("original peer must join before daemon ownership retires")
		}
		close(entered)
		select {
		case <-release:
			lifetime.joined.Store(true)
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	boot := ownedTestBoot()
	boot.DaemonLifetime = lifetime
	observed := make(chan error, 1)
	shell := &ownedNativeShell{driver: func(processidentity.Basic) (installedPeerDriver, error) { return installedPeerDriver{}, nil }, run: func(ctx context.Context, _ Boot, c nativeRunCapabilities) error {
		peer = c.owned
		if c.ownedDaemon != lifetime {
			t.Error("common runner lost exact original child capability")
		}
		return c.closeBeforeNative(context.Background(), func() error { close(native); return nil })
	}}
	go func() { observed <- shell.RunOwned(context.Background(), boot) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("original daemon drain was never called")
	}
	select {
	case <-native:
		t.Fatal("native retirement preceded original daemon Wait acknowledgment")
	default:
	}
	close(release)
	select {
	case err := <-observed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("retained original daemon did not settle")
	}
	if !lifetime.ShutdownComplete() {
		t.Fatal("returned without original Wait acknowledgment")
	}
	select {
	case <-native:
	default:
		t.Fatal("native retirement missing after join")
	}
}

func TestOwnedDaemonIncompleteOrCanceledJoinRetainsNativeCleanup(t *testing.T) {
	peer := newInstalledPeerState(context.Background(), &oneOwnedPeerSource{}, installedPeerDriver{})
	lifetime := &appDaemonLifetimeProbe{close: func(ctx context.Context) error { return ctx.Err() }}
	caps := nativeRunCapabilities{owned: peer, ownedDaemon: lifetime}
	calls := 0
	cleanup := func() error { calls++; return nil }
	if err := caps.closeBeforeNative(context.Background(), cleanup); err == nil || calls != 0 {
		t.Fatal("nil-error but incomplete child join admitted native retirement", err, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := caps.closeBeforeNative(ctx, cleanup); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatal("cancellation admitted native retirement", err, calls)
	}
	lifetime.close = func(context.Context) error { lifetime.joined.Store(true); return nil }
	if err := caps.closeBeforeNative(context.Background(), cleanup); err != nil || calls != 1 {
		t.Fatal("same retained daemon capability could not settle", err, calls)
	}
}

func TestOwnedDaemonMissingCapabilityRejectedBeforeDriverOrRunner(t *testing.T) {
	boot := ownedTestBoot()
	boot.DaemonLifetime = nil
	shell := &ownedNativeShell{driver: func(processidentity.Basic) (installedPeerDriver, error) {
		t.Fatal("driver invoked before original child capability validation")
		return installedPeerDriver{}, nil
	}, run: func(context.Context, Boot, nativeRunCapabilities) error {
		t.Fatal("runner invoked without daemon Wait owner")
		return nil
	}}
	if err := shell.RunOwned(context.Background(), boot); err == nil {
		t.Fatal("owned desktop accepted no original child lifetime")
	}
}
