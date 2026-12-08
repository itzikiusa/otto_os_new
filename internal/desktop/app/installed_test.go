package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/spa"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type installedShellFunc func(context.Context, InstalledBoot) error

func (f installedShellFunc) RunInstalled(c context.Context, b InstalledBoot) error { return f(c, b) }

type installedEventSink struct {
	deliveries       atomic.Int32
	entered, release chan struct{}
}

func (s *installedEventSink) Deliver(context.Context, bridge.EventTarget, string, json.RawMessage) error {
	s.deliveries.Add(1)
	if s.entered != nil {
		close(s.entered)
		<-s.release
	}
	return nil
}
func installedFixture(t *testing.T, handler http.Handler) (*supervisor.Host, spa.AssetLoader, *atomic.Int32, string) {
	t.Helper()
	root := t.TempDir()
	peer := httptest.NewServer(handler)
	t.Cleanup(peer.Close)
	var files []supervisor.Artifact
	for _, name := range []string{"ottod", "otto-sql-ast", "ui/index.html"} {
		p := filepath.Join(root, "bundle", name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		raw := []byte("private inert " + name)
		mode := os.FileMode(0755)
		if strings.HasPrefix(name, "ui/") {
			mode = 0644
			raw = []byte("<!doctype html><title>Owned UI</title>")
		}
		if err := os.WriteFile(p, raw, mode); err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(raw)
		files = append(files, supervisor.Artifact{Source: p, Path: name, SHA256: hex.EncodeToString(hash[:]), Mode: mode})
	}
	desktop := filepath.Join(root, "bundle", "Otto")
	if err := os.WriteFile(desktop, []byte("inert never executed"), 0755); err != nil {
		t.Fatal(err)
	}
	bundle, err := supervisor.AssociateBundle(desktop, files)
	if err != nil {
		t.Fatal(err)
	}
	calls := &atomic.Int32{}
	host, err := supervisor.NewHost(context.Background(), supervisor.HostOptions{Bundle: bundle, Home: root, DataDir: filepath.Join(root, "profile"), LogDir: filepath.Join(root, "logs"), Label: "private.installed.test", APIOrigin: peer.URL, AppVersion: "fixture", UID: uint32(os.Getuid()), Commands: supervisor.CommandRunnerFunc(func(context.Context, ...string) (supervisor.CommandResult, error) {
		calls.Add(1)
		return supervisor.CommandResult{}, errors.New("private command failure; no process invoked")
	})})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := host.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	assets := spa.AssetLoader(func(name string) ([]byte, bool) {
		if name == "index.html" {
			return []byte("<!doctype html><title>Owned UI</title>"), true
		}
		return nil, false
	})
	return host, assets, calls, peer.URL
}
func installedRouter() (*bridge.EventRouter, *installedEventSink) {
	sink := &installedEventSink{}
	tr := bridge.NewTransport(bridge.Services{})
	if _, err := tr.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"}); err != nil {
		panic(err)
	}
	return bridge.NewEventRouter(tr, sink), sink
}
func TestInstalledUIStartsWithoutReadinessAndDrainJoinsEnsure(t *testing.T) {
	entered := make(chan struct{})
	var once atomic.Bool
	host, assets, calls, origin := installedFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if once.CompareAndSwap(false, true) {
			close(entered)
		}
		<-r.Context().Done()
	}))
	shellFailure := errors.New("private shell exit")
	err := RunInstalled(context.Background(), InstalledOptions{Supervisor: host, Assets: assets, StateDir: "captured-state", Shell: installedShellFunc(func(ctx context.Context, b InstalledBoot) error {
		if b.APIOrigin != origin || b.Supervisor != host || b.StateDir != "captured-state" {
			t.Fatal("not actual captured host")
		}
		if calls.Load() != 0 {
			t.Fatal("constructor acted before native binding")
		}
		select {
		case <-entered:
			t.Fatal("health request before native binding")
		default:
		}
		response := httptest.NewRecorder()
		b.AssetHandler.ServeHTTP(response, httptest.NewRequest("GET", "http://assets/index.html", nil))
		if !strings.Contains(response.Body.String(), "Owned UI") || !strings.Contains(response.Header().Get("Content-Security-Policy"), origin) {
			t.Fatal("actual UI/CSP missing")
		}
		router, _ := installedRouter()
		if err := b.Lifecycle.bindEvents(router); err != nil {
			t.Fatal(err)
		}
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("background ensure not admitted")
		}
		if err := b.Lifecycle.bindEvents(router); err == nil {
			t.Fatal("second startup accepted")
		}
		short, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := b.Lifecycle.Drain(short); err != nil {
			t.Fatal(err)
		}
		if !b.Lifecycle.ShutdownComplete() {
			t.Fatal("native teardown before work joined")
		}
		if _, err := host.DaemonStatus(context.Background()); !errors.Is(err, supervisor.ErrClosed) {
			t.Fatal("supervisor admission survives teardown", err)
		}
		return shellFailure
	})})
	if !errors.Is(err, shellFailure) {
		t.Fatal(err)
	}
}
func TestInstalledEnsureFailureIsNonfatalAndObservable(t *testing.T) {
	host, assets, calls, _ := installedFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	err := RunInstalled(context.Background(), InstalledOptions{Supervisor: host, Assets: assets, Shell: installedShellFunc(func(ctx context.Context, b InstalledBoot) error {
		router, sink := installedRouter()
		if err := b.Lifecycle.bindEvents(router); err != nil {
			t.Fatal(err)
		}
		select {
		case <-b.Lifecycle.StartupDone():
		case <-time.After(3 * time.Second):
			t.Fatal("ensure never completed")
		}
		report, _, complete := b.Lifecycle.StartupResult()
		if !complete || report.Healthy || report.Detail == "" {
			t.Fatal("source unhealthy report lost", report)
		}
		if ctx.Err() != nil {
			t.Fatal("daemon health failure canceled native shell")
		}
		if sink.deliveries.Load() != 1 {
			t.Fatal("same actual event router lost source daemon-state report")
		}
		before := calls.Load()
		if err := b.Lifecycle.Drain(context.Background()); err != nil {
			t.Fatal(err)
		}
		if calls.Load() != before {
			t.Fatal("shell shutdown issued daemon lifecycle command")
		}
		return nil
	})})
	if err != nil {
		t.Fatal("nonfatal startup became shell error", err)
	}
}
func TestInstalledLifecycleConstructorAndNativeBindingAreInert(t *testing.T) {
	host, _, calls, origin := installedFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("inert owner performed HTTP") }))
	l, err := NewInstalledLifecycle(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	if host.APIOrigin() != origin || calls.Load() != 0 {
		t.Fatal("captured origin or inert constructor")
	}
	if err = l.BindNativeHost(nil); err == nil {
		t.Fatal("nil native host accepted")
	}
	if err = l.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	router, _ := installedRouter()
	if err = l.bindEvents(router); err == nil {
		t.Fatal("closed owner rebound")
	}
	if !l.ShutdownComplete() {
		t.Fatal("unstarted owner did not join")
	}
}
func TestRunInstalledRejectsUnavailableTelemetryBeforeShellOrWork(t *testing.T) {
	host, assets, calls, _ := installedFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unavailable construction did HTTP") }))
	var shellCalled bool
	shell := installedShellFunc(func(context.Context, InstalledBoot) error { shellCalled = true; return nil })
	if err := RunInstalled(context.Background(), InstalledOptions{Supervisor: host, Assets: assets, Shell: shell, NativeTelemetry: true}); err == nil {
		t.Fatal("unimplemented telemetry reported available")
	}
	if shellCalled || calls.Load() != 0 {
		t.Fatal("unavailable capability caused effects")
	}
	if err := RunInstalled(context.Background(), InstalledOptions{Supervisor: host, Shell: shell}); err == nil {
		t.Fatal("missing selected assets accepted")
	}
	if shellCalled {
		t.Fatal("invalid assets started shell")
	}
}

func TestInstalledDrainRetainsOwnerUntilEventPublicationJoins(t *testing.T) {
	host, _, _, _ := installedFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	l, err := NewInstalledLifecycle(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	router, sink := installedRouter()
	sink.entered = make(chan struct{})
	sink.release = make(chan struct{})
	defer close(sink.release)
	if err = l.bindEvents(router); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sink.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("source event not delivered")
	}
	deadline, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err = l.Drain(deadline); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("held publication not retained", err)
	}
	if l.ShutdownComplete() {
		t.Fatal("unjoined owner reported complete")
	}
	if _, err = host.DaemonStatus(context.Background()); !errors.Is(err, supervisor.ErrClosed) {
		t.Fatal("drain did not fence new commands", err)
	}
	// Release the actual delivery, then repeat close against the retained owner.
	sink.release <- struct{}{}
	if err = l.Drain(context.Background()); err != nil || !l.ShutdownComplete() {
		t.Fatal("retained owner failed to join", err)
	}
}
