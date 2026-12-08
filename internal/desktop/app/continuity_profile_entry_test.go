package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/desktop/profilestore"
	"otto/internal/processidentity"
	"otto/internal/spa"
)

func continuityTransferredProfile(t *testing.T) (*ContinuityBoot, string) {
	t.Helper()
	root := t.TempDir()
	profile, err := profilestore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = profile.Close() })
	return &ContinuityBoot{Profile: profile}, root
}
func continuityRequireTransferredProfileReleased(t *testing.T, selected *ContinuityBoot, root string) {
	t.Helper()
	if err := selected.Profile.Validate(); err == nil {
		t.Error("transferred profile remained live after no-borrower entry failure")
	}
	next, err := profilestore.Open(root)
	if err != nil {
		t.Fatal("original profile FD/flock was not released after no-borrower failure", err)
	}
	defer next.Close()
	if next.Identifier() != selected.Profile.Identifier() {
		t.Fatal("entry cleanup replaced stable profile identity")
	}
}
func TestContinuityProfileTransferRunEarlyFailuresReleaseRealLock(t *testing.T) {
	for _, kind := range []string{"missing-dependencies", "missing-assets", "empty-assets", "canceled", "daemon-before-ready", "invalid-origin"} {
		t.Run(kind, func(t *testing.T) {
			selected, root := continuityTransferredProfile(t)
			d := newTestDaemon()
			shell := testShell{run: func(context.Context, Boot) error {
				t.Fatal("early-failure fixture reached native borrower")
				return nil
			}}
			ctx := context.Background()
			options := Options{Continuity: selected, Daemon: d, Shell: shell, Assets: testAssets}
			switch kind {
			case "missing-dependencies":
				options.Daemon = nil
			case "missing-assets":
				options.Assets = nil
			case "empty-assets":
				options.Assets = spa.AssetLoader(func(string) ([]byte, bool) { return nil, false })
			case "canceled":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			case "daemon-before-ready":
				d.run = func(context.Context) error { return errors.New("fixture daemon failed before ready") }
			case "invalid-origin":
				d.address = "0.0.0.0:0"
				d.announce()
			}
			if err := Run(ctx, options); err == nil {
				t.Fatal("invalid entry accepted")
			}
			if kind == "daemon-before-ready" || kind == "invalid-origin" {
				wait(t, d.stopped)
			}
			continuityRequireTransferredProfileReleased(t, selected, root)
		})
	}
}
func TestContinuityProfileTransferOwnedEntryEarlyFailuresReleaseRealLock(t *testing.T) {
	for _, kind := range []string{"nil-context", "canceled", "missing-original-child", "driver-failure", "missing-runner"} {
		t.Run(kind, func(t *testing.T) {
			selected, root := continuityTransferredProfile(t)
			b := ownedTestBoot()
			b.Continuity = selected
			ctx := context.Background()
			s := &ownedNativeShell{driver: func(processidentity.Basic) (installedPeerDriver, error) {
				return installedPeerDriver{}, errors.New("fixture driver refused before borrow")
			}, run: func(context.Context, Boot, nativeRunCapabilities) error {
				t.Fatal("early entry reached common borrower")
				return nil
			}}
			switch kind {
			case "nil-context":
				ctx = nil
			case "canceled":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			case "missing-original-child":
				b.ExpectedDaemon.PID = 0
			case "missing-runner":
				s.run = nil
			}
			if err := s.RunOwned(ctx, b); err == nil {
				t.Fatal("invalid owned entry accepted")
			}
			continuityRequireTransferredProfileReleased(t, selected, root)
		})
	}
}
func TestContinuityProfileTransferInstalledEntryEarlyFailuresReleaseRealLock(t *testing.T) {
	for _, kind := range []string{"missing-supervisor", "nil-context", "canceled", "missing-assets", "empty-assets", "peer-mismatch"} {
		t.Run(kind, func(t *testing.T) {
			selected, root := continuityTransferredProfile(t)
			host, assets, _, _ := installedFixture(t, http.NotFoundHandler())
			ctx := context.Background()
			options := InstalledOptions{Continuity: selected, Supervisor: host, Assets: assets, Shell: installedShellFunc(func(context.Context, InstalledBoot) error {
				t.Fatal("early entry reached installed borrower")
				return nil
			})}
			switch kind {
			case "missing-supervisor":
				options.Supervisor = nil
			case "nil-context":
				ctx = nil
			case "canceled":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			case "missing-assets":
				options.Assets = nil
			case "empty-assets":
				options.Assets = spa.AssetLoader(func(string) ([]byte, bool) { return nil, false })
			case "peer-mismatch":
				options.NativeTelemetry = true
			}
			if err := RunInstalled(ctx, options); err == nil {
				t.Fatal("invalid installed entry accepted")
			}
			continuityRequireTransferredProfileReleased(t, selected, root)
		})
	}
}
func TestContinuityProfileTransferInstalledAdapterEarlyFailureReleasesRealLock(t *testing.T) {
	for _, kind := range []string{"missing-authority", "nil-context", "canceled", "origin-mismatch"} {
		t.Run(kind, func(t *testing.T) {
			selected, root := continuityTransferredProfile(t)
			host, _, _, origin := installedFixture(t, http.NotFoundHandler())
			lifecycle, err := NewInstalledLifecycle(context.Background(), host)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := lifecycle.Drain(context.Background()); err != nil {
					t.Error(err)
				}
			})
			ctx := context.Background()
			b := InstalledBoot{Continuity: selected, Supervisor: host, Lifecycle: lifecycle, AssetHandler: http.NotFoundHandler(), APIOrigin: origin}
			s := &installedNativeShell{run: func(context.Context, Boot, nativeRunCapabilities) error {
				t.Fatal("invalid authority reached common borrower")
				return nil
			}}
			switch kind {
			case "missing-authority":
				b.Supervisor = nil
			case "nil-context":
				ctx = nil
			case "canceled":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			case "origin-mismatch":
				b.APIOrigin = "http://127.0.0.1:1"
			}
			if err := s.RunInstalled(ctx, b); err == nil {
				t.Fatal("invalid installed adapter entry accepted")
			}
			continuityRequireTransferredProfileReleased(t, selected, root)
		})
	}
}

func TestContinuitySharedProfileLeaseRealFDClosesExactlyOnce(t *testing.T) {
	selected, root := continuityTransferredProfile(t)
	calls := 0
	lease := &continuityProfileLease{closeProfile: func() error { calls++; return selected.Profile.Close() }}
	if err := lease.release(); err != nil {
		t.Fatal(err)
	}
	continuityRequireTransferredProfileReleased(t, selected, root)
	// A late release from a nested owner must reuse the same completion, not call
	// a second independent closer after the original descriptor has retired.
	if err := lease.release(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("shared transferred profile closer called more than once", calls)
	}
}
func TestContinuitySharedProfileLeaseRetainsRealLockUntilPositiveBorrowerJoin(t *testing.T) {
	selected, root := continuityTransferredProfile(t)
	calls := 0
	lease := &continuityProfileLease{closeProfile: func() error { calls++; return selected.Profile.Close() }}
	lease.started.Store(true)
	// Fixture owns no native object. Always release its real lock after the test,
	// even when an assertion fails; this does not fabricate production retirement.
	t.Cleanup(func() { retainedContinuityLeases.Delete(lease) })
	for i := 0; i < 2; i++ {
		if err := lease.release(); err == nil {
			t.Error("unproved borrower cleanup reported release")
		}
		if calls != 0 {
			t.Fatal("unproved borrower released original profile FD", calls)
		}
		if _, held := retainedContinuityLeases.Load(lease); !held {
			t.Fatal("original profile fence lost strong retention")
		}
		if next, err := profilestore.Open(root); err == nil {
			next.Close()
			t.Fatal("real flock released while borrower retirement unproved")
		}
	}
	lease.retired.Store(true)
	if err := lease.release(); err != nil {
		t.Fatal(err)
	}
	if _, held := retainedContinuityLeases.Load(lease); held {
		t.Error("positively retired lease remained strongly retained")
	}
	continuityRequireTransferredProfileReleased(t, selected, root)
	if err := lease.release(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("joined shared original profile closer called more than once", calls)
	}
}

// Used by the Darwin early-validation test; original bytes are restored only in
// this private synthetic profile so lock reopen measures closure, not JSON errors.
func continuityInvalidatePrivateRecord(t *testing.T, root string) func() {
	t.Helper()
	path := filepath.Join(root, "desktop-webkit-profile.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("invalid fixture record"), 0600); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
