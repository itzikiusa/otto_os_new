package app

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/processidentity"
	"testing"
)

func ownedTestBoot() OwnedBoot {
	uid := uint32(501)
	exe := "/private/tmp/ottod"
	lifetime := &appDaemonLifetimeProbe{}
	lifetime.close = func(context.Context) error { lifetime.joined.Store(true); return nil }
	return OwnedBoot{DaemonLifetime: lifetime, APIOrigin: "http://127.0.0.1:42001", AssetHandler: http.NotFoundHandler(), StateDir: "captured-state", Peer: supervisor.PeerDeployment{Desktop: supervisor.PeerArtifact{Path: "/private/tmp/desktop", SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, Daemon: supervisor.PeerArtifact{Path: exe, SHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}, SocketPath: "/private/tmp/peer/host.sock", AllowWailsNativeOrigin: true}, ExpectedDaemon: processidentity.Basic{PID: 41, RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 44}}}
}
func TestOwnedNativeAdapterReusesRunnerAndNeverGrantsSupervisor(t *testing.T) {
	calls := 0
	var peer *installedPeerLifetime
	s := &ownedNativeShell{driver: func(processidentity.Basic) (installedPeerDriver, error) { return installedPeerDriver{}, nil }, run: func(ctx context.Context, b Boot, c nativeRunCapabilities) error {
		calls++
		peer = c.owned
		if c.installed != nil || peer == nil || b.Telemetry != nil || b.StateDir != "captured-state" {
			t.Fatal("not actual shared runner")
		}
		if c.services(bridge.Services{}).Daemon != nil {
			t.Fatal("development gained installed commands")
		}
		if !errors.Is(c.restart(ctx), bridge.ErrUnavailable) {
			t.Fatal("development restart falsely available")
		}
		return nil
	}}
	if e := s.RunOwned(context.Background(), ownedTestBoot()); e != nil || calls != 1 || !peer.ShutdownComplete() {
		t.Fatalf("%v calls%d peer%v", e, calls, peer)
	}
}
func TestOwnedNativeAdapterRejectsMissingOriginalChildBeforeRunner(t *testing.T) {
	s := &ownedNativeShell{driver: func(processidentity.Basic) (installedPeerDriver, error) {
		t.Fatal("driver before validation")
		return installedPeerDriver{}, nil
	}, run: func(context.Context, Boot, nativeRunCapabilities) error {
		t.Fatal("runner before validation")
		return nil
	}}
	b := ownedTestBoot()
	b.ExpectedDaemon.PID = 0
	if s.RunOwned(context.Background(), b) == nil {
		t.Fatal("missing originalchild accepted")
	}
	b = ownedTestBoot()
	b.Peer.AllowWailsNativeOrigin = false
	if s.RunOwned(context.Background(), b) == nil {
		t.Fatal("missing native endpoint optin")
	}
}
