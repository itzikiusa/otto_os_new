package app

import (
	"context"
	"net/http"
	"otto/internal/processidentity"
	"testing"
)

func TestDevelopmentVersionReachesActualCapturedBoot(t *testing.T) {
	d := newTestDaemon()
	d.announce()
	calls := 0
	e := Run(context.Background(), Options{Version: "development-executable", Daemon: d, Assets: testAssets, Shell: testShell{run: func(_ context.Context, b Boot) error {
		calls++
		if b.Version != "development-executable" {
			t.Fatal("development version dropped")
		}
		return nil
	}}})
	if e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
}
func TestInstalledVersionReachesCapturedShellBoot(t *testing.T) {
	host, _, _, _ := installedFixture(t, http.NotFoundHandler())
	calls := 0
	e := RunInstalled(context.Background(), InstalledOptions{Version: "captured-manifest-version", Supervisor: host, Assets: testAssets, Shell: installedShellFunc(func(_ context.Context, b InstalledBoot) error {
		calls++
		if b.Version != "captured-manifest-version" {
			t.Fatal("manifest version dropped")
		}
		return nil
	})})
	if e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
}
func TestOwnedVersionReachesCommonNativeRunner(t *testing.T) {
	calls := 0
	b := ownedTestBoot()
	b.Version = "owned-executable-version"
	s := &ownedNativeShell{driver: func(processidentity.Basic) (installedPeerDriver, error) { return installedPeerDriver{}, nil }, run: func(_ context.Context, b Boot, _ nativeRunCapabilities) error {
		calls++
		if b.Version != "owned-executable-version" {
			t.Fatal("owned version dropped")
		}
		return nil
	}}
	if e := s.RunOwned(context.Background(), b); e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
}
func TestInstalledVersionReachesCommonNativeRunner(t *testing.T) {
	host, _, _, origin := installedFixture(t, http.NotFoundHandler())
	l, e := NewInstalledLifecycle(context.Background(), host)
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	s := &installedNativeShell{run: func(_ context.Context, b Boot, _ nativeRunCapabilities) error {
		calls++
		if b.Version != "captured-manifest-version" {
			t.Fatal("installed adapter version dropped")
		}
		return nil
	}}
	if e := s.RunInstalled(context.Background(), InstalledBoot{Version: "captured-manifest-version", APIOrigin: origin, AssetHandler: http.NotFoundHandler(), Supervisor: host, Lifecycle: l}); e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
}
