//go:build darwin

package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"otto/internal/desktopipc"
	"otto/internal/processidentity"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/telemetrycollector"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"path/filepath"
	"testing"
	"time"
)

type desktopRuntimeFixture struct {
	root      string
	store     *state.Store
	telemetry *telemetryRuntime
	options   desktopPeerOptions
}

func newDesktopRuntimeFixture(t *testing.T, mode telemetrycollector.HostMode) *desktopRuntimeFixture {
	t.Helper()
	parent, err := os.MkdirTemp("/tmp", "otto-dpr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(parent) })
	pool, err := daemonFeaturePool(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	store, path, err := pool.Clone(context.Background(), parent)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(path)
	t.Cleanup(func() { store.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	engine := usage.StartEngine(ctx, usage.Config{Enabled: false}, root, usage.EngineOptions{})
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	budgets, err := budget.New(store, engine)
	if err != nil {
		t.Fatal(err)
	}
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	service, err := telemetrycollector.StartWithHost(ctx, engine, root, telemetry.DefaultConfig(), telemetrycollector.HostResources{Mode: mode, Inspector: inspector})
	if err != nil {
		if service != nil {
			service.Close(context.Background())
		}
		t.Fatal(err)
	}
	runtime := &telemetryRuntime{service: service, inspector: inspector, ctx: ctx, cancel: cancel, usage: &usageRuntime{engine: engine, budgets: budgets}}
	t.Cleanup(func() {
		if err := runtime.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, readErr := io.Copy(h, file)
	if err = errors.Join(readErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	return &desktopRuntimeFixture{root, store, runtime, desktopPeerOptions{Store: store, SocketPath: filepath.Join(root, "endpoint", "host.sock"), TrustedExecutable: desktopipc.Artifact{Path: exe, SHA256: hex.EncodeToString(h.Sum(nil))}}}
}
func (f *desktopRuntimeFixture) connect(ctx context.Context) (*desktopipc.Client, error) {
	return desktopipc.ConnectRegistered(ctx, desktopipc.ClientOptions{SocketPath: f.options.SocketPath, OwnerUID: uint32(os.Getuid()), TrustedExecutable: f.options.TrustedExecutable, Inspector: f.telemetry.inspector})
}
func waitDesktopActive(t *testing.T, r *desktopPeerRuntime, want bool) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		r.mu.Lock()
		active := r.registration != nil
		r.mu.Unlock()
		if active == want {
			return
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("owned desktop state did not reach expected value", want)
		}
	}
}
func TestDesktopPeerRuntimeConstructorInertAndActualAdmissionJoin(t *testing.T) {
	t.Parallel()
	f := newDesktopRuntimeFixture(t, telemetrycollector.HostModeNativePending)
	owner, err := newDesktopPeerRuntime(context.Background(), f.telemetry, f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { owner.Close(context.Background()) })
	if _, err = os.Lstat(filepath.Dir(f.options.SocketPath)); !os.IsNotExist(err) {
		t.Fatal("constructor created endpoint")
	}
	startContext, cancelStart := context.WithCancel(context.Background())
	if err = owner.Start(startContext); err != nil {
		cancelStart()
		t.Fatal(err)
	}
	// Successful Start transfers lifetime to the owner; its requesting context
	// can finish without taking down the installed host channel.
	cancelStart()
	if err = owner.Start(context.Background()); err == nil {
		t.Fatal("runtime started twice")
	}
	client, err := f.connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(context.Background())
	waitDesktopActive(t, owner, true)
	if f.telemetry.service.Config().Enabled || f.telemetry.service.Status().CollectorReady {
		t.Fatal("peer granted telemetry consent/readiness")
	}
	if err = owner.Close(context.Background()); err != nil || !owner.ShutdownComplete() {
		t.Fatal(err)
	}
	select {
	case <-client.Done():
	case <-time.After(time.Second):
		t.Fatal("runtime did not close accepted native channel")
	}
	if _, err = os.Lstat(f.options.SocketPath); !os.IsNotExist(err) {
		t.Fatal("joined endpoint still exists", err)
	}
	if _, ok := f.telemetry.service.DesktopPeerBinding(f.telemetry.inspector); !ok {
		t.Fatal("listener close stopped borrowed telemetry service")
	}
	if err = owner.Start(context.Background()); err == nil {
		t.Fatal("closed runtime restarted")
	}
}
func TestDesktopPeerRuntimeOnePeerAndReconnect(t *testing.T) {
	t.Parallel()
	f := newDesktopRuntimeFixture(t, telemetrycollector.HostModeNativePending)
	owner, err := newDesktopPeerRuntime(context.Background(), f.telemetry, f.options)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(context.Background())
	if err = owner.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	first, err := f.connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close(context.Background())
	waitDesktopActive(t, owner, true)
	owner.mu.Lock()
	registration := owner.registration
	owner.mu.Unlock()
	short, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	second, err := f.connect(short)
	if err == nil || second != nil {
		if second != nil {
			second.Close(context.Background())
		}
		t.Fatal("second peer was admitted concurrently")
	}
	owner.mu.Lock()
	same := owner.registration == registration
	owner.mu.Unlock()
	if !same {
		t.Fatal("second peer replaced active registration")
	}
	if err = first.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitDesktopActive(t, owner, false)
	thirdCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	third, err := f.connect(thirdCtx)
	if err != nil {
		t.Fatal("new live peer could not reconnect", err)
	}
	defer third.Close(context.Background())
	waitDesktopActive(t, owner, true)
}
func TestDesktopPeerRuntimeRejectsHeadlessForeignStoreInspectorAndMarker(t *testing.T) {
	t.Parallel()
	headless := newDesktopRuntimeFixture(t, telemetrycollector.HostModeHeadless)
	if r, err := newDesktopPeerRuntime(context.Background(), headless.telemetry, headless.options); err == nil || r != nil {
		t.Fatal("headless upgraded")
	}
	f := newDesktopRuntimeFixture(t, telemetrycollector.HostModeNativePending)
	original := f.telemetry.inspector
	other, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	f.telemetry.inspector = other
	if r, err := newDesktopPeerRuntime(context.Background(), f.telemetry, f.options); err == nil || r != nil {
		t.Fatal("foreign inspector accepted")
	}
	f.telemetry.inspector = original
	foreign, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Close()
	wrong := f.options
	wrong.Store = foreign
	if r, err := newDesktopPeerRuntime(context.Background(), f.telemetry, wrong); err == nil || r != nil {
		t.Fatal("foreign store accepted")
	}
	owner, err := newDesktopPeerRuntime(context.Background(), f.telemetry, f.options)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(context.Background())
	// Marker appeared after constructor: source adoption is checked again at Start.
	if err = os.WriteFile(filepath.Join(f.root, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = owner.Start(context.Background()); err == nil {
		t.Fatal("validation-only root started listener")
	}
	if _, err = os.Lstat(filepath.Dir(f.options.SocketPath)); !os.IsNotExist(err) {
		t.Fatal("marker rejection created endpoint")
	}
}
func TestDesktopPeerRuntimeParentAndBorrowedServiceCancellationJoin(t *testing.T) {
	t.Parallel()
	for _, serviceClose := range []bool{false, true} {
		t.Run(map[bool]string{false: "parent", true: "service"}[serviceClose], func(t *testing.T) {
			f := newDesktopRuntimeFixture(t, telemetrycollector.HostModeNativePending)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			owner, err := newDesktopPeerRuntime(ctx, f.telemetry, f.options)
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close(context.Background())
			if err = owner.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			client, err := f.connect(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close(context.Background())
			waitDesktopActive(t, owner, true)
			if serviceClose {
				if err = f.telemetry.Close(context.Background()); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel()
			}
			select {
			case <-client.Done():
			case <-time.After(2 * time.Second):
				t.Fatal("actual cancellation did not retire connection")
			}
			canceled, stop := context.WithCancel(context.Background())
			stop()
			_ = owner.Close(canceled)
			if err = owner.Close(context.Background()); err != nil || !owner.ShutdownComplete() {
				t.Fatal("caller cancellation skipped owned drain", err)
			}
		})
	}
}
func TestDesktopPeerRuntimeCloseBeforeStartAndArtifactFailureRemainInert(t *testing.T) {
	t.Parallel()
	f := newDesktopRuntimeFixture(t, telemetrycollector.HostModeNativePending)
	owner, err := newDesktopPeerRuntime(context.Background(), f.telemetry, f.options)
	if err != nil {
		t.Fatal(err)
	}
	if err = owner.Close(context.Background()); err != nil || !owner.ShutdownComplete() {
		t.Fatal(err)
	}
	if _, err = os.Lstat(filepath.Dir(f.options.SocketPath)); !os.IsNotExist(err) {
		t.Fatal("unstarted close created path")
	}
	wrong := f.options
	wrong.TrustedExecutable.SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	invalid, err := newDesktopPeerRuntime(context.Background(), f.telemetry, wrong)
	if err != nil {
		t.Fatal("constructor performed artifact hash I/O", err)
	}
	defer invalid.Close(context.Background())
	if err = invalid.Start(context.Background()); err == nil {
		t.Fatal("unverified bytes started listener")
	}
	if _, err = os.Lstat(filepath.Dir(f.options.SocketPath)); !os.IsNotExist(err) {
		t.Fatal("hash failure created endpoint")
	}
}

func TestDesktopPeerRuntimeCloseJoinsSilentHandshake(t *testing.T) {
	t.Parallel()
	f := newDesktopRuntimeFixture(t, telemetrycollector.HostModeNativePending)
	owner, err := newDesktopPeerRuntime(context.Background(), f.telemetry, f.options)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(context.Background())
	if err = owner.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: f.options.SocketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(2 * time.Second))
	var challenge [42]byte
	if _, err = io.ReadFull(raw, challenge[:]); err != nil {
		t.Fatal("actual pending handshake not entered", err)
	}
	if err = owner.Close(context.Background()); err != nil || !owner.ShutdownComplete() {
		t.Fatal("silent handshake was detached", err)
	}
	var b [1]byte
	if _, err = raw.Read(b[:]); err == nil {
		t.Fatal("silent channel survived close")
	}
	if _, ok := f.telemetry.service.DesktopPeerBinding(f.telemetry.inspector); !ok {
		t.Fatal("handshake close killed borrowed collector")
	}
}
func TestDesktopPeerRuntimeCloseCancelsAndJoinsStartBeforeListen(t *testing.T) {
	t.Parallel()
	f := newDesktopRuntimeFixture(t, telemetrycollector.HostModeNativePending)
	owner, err := newDesktopPeerRuntime(context.Background(), f.telemetry, f.options)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(context.Background())
	// Hold the actual private SQL reader slot: Start must wait for its owned
	// profile observation, and Close must cancel that wait before any endpoint IO.
	f.store.Reader.SetMaxOpenConns(1)
	held, err := f.store.Reader.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	started := make(chan error, 1)
	go func() { started <- owner.Start(context.Background()) }()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		owner.mu.Lock()
		admitted := owner.started
		owner.mu.Unlock()
		if admitted {
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("Start admission not entered")
		}
	}
	if err = owner.Close(context.Background()); err != nil || !owner.ShutdownComplete() {
		t.Fatal("startup owner not joined", err)
	}
	if err = <-started; !errors.Is(err, context.Canceled) {
		t.Fatal("actual blocked startup did not observe owner cancellation", err)
	}
	if _, err = os.Lstat(filepath.Dir(f.options.SocketPath)); !os.IsNotExist(err) {
		t.Fatal("canceled startup created endpoint")
	}
}
