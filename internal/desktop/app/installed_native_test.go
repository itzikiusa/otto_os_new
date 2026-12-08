package app

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/supervisor"
	"testing"
	"time"
)

func TestInstalledNativeAdapterUsesSameRunnerAndCapturedSupervisor(t *testing.T) {
	host, _, calls, origin := installedFixture(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("inert adapter did health IO") }))
	lifecycle, e := NewInstalledLifecycle(context.Background(), host)
	if e != nil {
		t.Fatal(e)
	}
	assets := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	count := 0
	shell := &installedNativeShell{run: func(ctx context.Context, b Boot, c nativeRunCapabilities) error {
		count++
		if b.APIOrigin != origin || b.AssetHandler == nil || b.StateDir != "captured-state" || b.Telemetry != nil || c.installed != lifecycle {
			t.Fatal("lost captured installed boot")
		}
		if c.services(bridge.Services{}).Daemon != host {
			t.Fatal("bridge daemon provider is not actual captured supervisor")
		}
		if e := c.bindNative(nil); e == nil {
			t.Fatal("nil native host accepted")
		}
		return nil
	}}
	if e = shell.RunInstalled(context.Background(), InstalledBoot{APIOrigin: origin, AssetHandler: assets, StateDir: "captured-state", Supervisor: host, Lifecycle: lifecycle}); e != nil {
		t.Fatal(e)
	}
	if count != 1 || calls.Load() != 0 || !lifecycle.ShutdownComplete() {
		t.Fatal("runner duplicated, effects before bind, or owner leaked")
	}
}
func TestInstalledNativeAdapterRejectsMismatchedAuthorityBeforeRunner(t *testing.T) {
	host, _, _, origin := installedFixture(t, http.NotFoundHandler())
	other, _, _, _ := installedFixture(t, http.NotFoundHandler())
	l, e := NewInstalledLifecycle(context.Background(), other)
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	s := &installedNativeShell{run: func(context.Context, Boot, nativeRunCapabilities) error { calls++; return nil }}
	b := InstalledBoot{APIOrigin: origin, AssetHandler: http.NotFoundHandler(), Supervisor: host, Lifecycle: l}
	if e = s.RunInstalled(context.Background(), b); e == nil || calls != 0 {
		t.Fatal("mismatched supervisor/lifetime accepted", e)
	}
	l, e = NewInstalledLifecycle(context.Background(), host)
	if e != nil {
		t.Fatal(e)
	}
	b.Lifecycle = l
	b.APIOrigin = "http://127.0.0.1:1"
	if e = s.RunInstalled(context.Background(), b); e == nil || calls != 0 {
		t.Fatal("different origin accepted", e)
	}
	if e = l.Drain(context.Background()); e != nil {
		t.Fatal(e)
	}
}
func TestInstalledNativeCapabilitiesDrainBeforeNativeAndOnRunnerError(t *testing.T) {
	host, _, _, origin := installedFixture(t, http.NotFoundHandler())
	l, e := NewInstalledLifecycle(context.Background(), host)
	if e != nil {
		t.Fatal(e)
	}
	failure := errors.New("private runner failed before native host")
	shell := &installedNativeShell{run: func(context.Context, Boot, nativeRunCapabilities) error { return failure }}
	if e = shell.RunInstalled(context.Background(), InstalledBoot{APIOrigin: origin, AssetHandler: http.NotFoundHandler(), Supervisor: host, Lifecycle: l}); !errors.Is(e, failure) || !l.ShutdownComplete() {
		t.Fatal("early runner failure lost cleanup", e)
	}
	called := false
	if e = (nativeRunCapabilities{installed: l}).closeBeforeNative(context.Background(), func() error {
		called = true
		if !l.ShutdownComplete() {
			t.Fatal("native cleanup before installed join")
		}
		if _, e := host.DaemonStatus(context.Background()); !errors.Is(e, supervisor.ErrClosed) {
			t.Fatal("native cleanup before admission fence", e)
		}
		return nil
	}); e != nil || !called {
		t.Fatal(e)
	}
	if e = (nativeRunCapabilities{}).restart(context.Background()); !errors.Is(e, bridge.ErrUnavailable) {
		t.Fatal("development restart falsely available", e)
	}
}

func TestInstalledNativeDrainRetainsNativeCleanupUntilPublicationJoins(t *testing.T) {
	host, _, _, _ := installedFixture(t, http.NotFoundHandler())
	l, e := NewInstalledLifecycle(context.Background(), host)
	if e != nil {
		t.Fatal(e)
	}
	router, sink := installedRouter()
	sink.entered = make(chan struct{})
	sink.release = make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(sink.release)
		}
	}()
	if e = l.bindEvents(router); e != nil {
		t.Fatal(e)
	}
	select {
	case <-sink.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("owned publication not entered")
	}
	calls := 0
	cleanup := func() error {
		calls++
		if !l.ShutdownComplete() {
			t.Fatal("native teardown before installed publication join")
		}
		return nil
	}
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	c := nativeRunCapabilities{installed: l}
	if e = c.closeBeforeNative(short, cleanup); !errors.Is(e, context.DeadlineExceeded) || calls != 0 {
		t.Fatal("deadline released native teardown", e, calls)
	}
	close(sink.release)
	released = true
	if e = c.closeBeforeNative(context.Background(), cleanup); e != nil || calls != 1 {
		t.Fatal("retained owner did not join before native cleanup", e, calls)
	}
}
