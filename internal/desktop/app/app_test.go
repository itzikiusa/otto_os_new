package app

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type testDaemon struct {
	ready, started, stopped chan struct{}
	address                 string
	run                     func(context.Context) error
	once                    sync.Once
}

func newTestDaemon() *testDaemon {
	return &testDaemon{ready: make(chan struct{}), started: make(chan struct{}), stopped: make(chan struct{}), address: "127.0.0.1:49153"}
}
func (d *testDaemon) Run(ctx context.Context) error {
	close(d.started)
	defer close(d.stopped)
	if d.run != nil {
		return d.run(ctx)
	}
	<-ctx.Done()
	return nil
}
func (d *testDaemon) Ready() <-chan struct{} { return d.ready }
func (d *testDaemon) Address() string        { return d.address }
func (d *testDaemon) announce()              { d.once.Do(func() { close(d.ready) }) }

type testShell struct {
	run func(context.Context, Boot) error
}

func (s testShell) Run(ctx context.Context, boot Boot) error { return s.run(ctx, boot) }
func testAssets(name string) ([]byte, bool) {
	if name == "index.html" {
		return []byte("<!doctype html><title>owned built asset fixture</title>"), true
	}
	return nil, false
}
func wait(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("owned lifecycle did not finish")
	}
}

func TestRunWaitsForDaemonReadyAndPassesOwnedOriginToNativeAssets(t *testing.T) {
	daemon := newTestDaemon()
	entered := make(chan struct{})
	result := make(chan error, 1)
	shell := testShell{run: func(_ context.Context, boot Boot) error {
		select {
		case <-daemon.ready:
		default:
			return errors.New("shell entered before daemon readiness")
		}
		close(entered)
		if boot.APIOrigin != "http://127.0.0.1:49153" || boot.StateDir != "/isolated/desktop" {
			return errors.New("shell received guessed origin or state directory")
		}
		recorder := httptest.NewRecorder()
		boot.AssetHandler.ServeHTTP(recorder, httptest.NewRequest("GET", "wails://wails/", nil))
		if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "owned built asset fixture") {
			return errors.New("native shell did not receive actual assets")
		}
		if !strings.Contains(recorder.Header().Get("Content-Security-Policy"), boot.APIOrigin) {
			return errors.New("native CSP did not receive same owned endpoint")
		}
		return nil
	}}
	go func() {
		result <- Run(context.Background(), Options{Daemon: daemon, Shell: shell, Assets: testAssets, StateDir: "/isolated/desktop"})
	}()
	wait(t, daemon.started)
	select {
	case <-entered:
		t.Fatal("shell started before readiness")
	default:
	}
	daemon.announce()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	wait(t, daemon.stopped)
}
func TestDaemonBootFailureDoesNotEnterNativeLoop(t *testing.T) {
	daemon := newTestDaemon()
	failure := errors.New("profile is already owned")
	daemon.run = func(context.Context) error { return failure }
	shell := testShell{run: func(context.Context, Boot) error { t.Error("native shell started after boot failure"); return nil }}
	if err := Run(context.Background(), Options{Daemon: daemon, Shell: shell, Assets: testAssets}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	wait(t, daemon.stopped)
}
func TestStartupCancellationJoinsOwnedDaemonWithoutEnteringShell(t *testing.T) {
	daemon := newTestDaemon()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	shell := testShell{run: func(context.Context, Boot) error { t.Error("native shell started after cancellation"); return nil }}
	go func() { result <- Run(ctx, Options{Daemon: daemon, Shell: shell, Assets: testAssets}) }()
	wait(t, daemon.started)
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	wait(t, daemon.stopped)
}
func TestUnexpectedOwnedDaemonExitCancelsNativeShellAndPreservesFailure(t *testing.T) {
	daemon := newTestDaemon()
	daemon.announce()
	crash := make(chan struct{})
	failure := errors.New("owned daemon crashed")
	daemon.run = func(context.Context) error { <-crash; return failure }
	shell := testShell{run: func(ctx context.Context, _ Boot) error { close(crash); <-ctx.Done(); return ctx.Err() }}
	if err := Run(context.Background(), Options{Daemon: daemon, Shell: shell, Assets: testAssets}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	wait(t, daemon.stopped)
}
func TestShellFailureStillCancelsAndJoinsOnlyOwnedDaemon(t *testing.T) {
	daemon := newTestDaemon()
	daemon.announce()
	failure := errors.New("native shell failed")
	shell := testShell{run: func(context.Context, Boot) error { return failure }}
	if err := Run(context.Background(), Options{Daemon: daemon, Shell: shell, Assets: testAssets}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	wait(t, daemon.stopped)
}
func TestMissingBuiltAssetsFailBeforeDaemonMutation(t *testing.T) {
	daemon := newTestDaemon()
	shell := testShell{run: func(context.Context, Boot) error { t.Error("native shell entered without built UI"); return nil }}
	err := Run(context.Background(), Options{Daemon: daemon, Shell: shell, Assets: func(string) ([]byte, bool) { return nil, false }})
	if err == nil {
		t.Fatal("missing UI accepted as placeholder")
	}
	select {
	case <-daemon.started:
		t.Fatal("daemon started before asset validation")
	default:
	}
}
