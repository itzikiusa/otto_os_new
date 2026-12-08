package app

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

// Runtime capability detection lets the exact original adapter compile for RED;
// the test executes its methods, never a second forwarding implementation.
type boundaryJoinedResolver interface {
	WithNativeCallerJoined(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
}

func requireBoundaryJoined(t *testing.T, boundary *nativeBoundary) boundaryJoinedResolver {
	t.Helper()
	joined, ok := any(boundary).(boundaryJoinedResolver)
	if !ok {
		t.Fatal("actual nativeBoundary lacks joined original-callback completion capability")
	}
	return joined
}

type boundaryOrdinaryHost struct {
	calls atomic.Int32
	run   func(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
}

func (h *boundaryOrdinaryHost) WithNativeCaller(ctx context.Context, caller bridge.Caller, fn func(nativebridge.NativeView) error) error {
	h.calls.Add(1)
	if h.run != nil {
		return h.run(ctx, caller, fn)
	}
	return fn(nativebridge.NativeView{})
}
func (*boundaryOrdinaryHost) Deliver(context.Context, bridge.EventTarget, string, json.RawMessage) error {
	return nil
}
func (*boundaryOrdinaryHost) Events() *bridge.EventRouter { return nil }
func (*boundaryOrdinaryHost) Attach(string, string, nativebridge.NativeView) (bridge.EventTarget, error) {
	return bridge.EventTarget{}, bridge.ErrUnavailable
}
func (*boundaryOrdinaryHost) CurrentTarget(uint64) (bridge.EventTarget, error) {
	return bridge.EventTarget{}, bridge.ErrUnavailable
}
func (*boundaryOrdinaryHost) Detach(bridge.EventTarget) error { return bridge.ErrUnavailable }

type boundaryJoinedHost struct {
	*boundaryOrdinaryHost
	joined    atomic.Int32
	runJoined func(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
}

func (h *boundaryJoinedHost) WithNativeCallerJoined(ctx context.Context, caller bridge.Caller, fn func(nativebridge.NativeView) error) error {
	h.joined.Add(1)
	return h.runJoined(ctx, caller, fn)
}

type boundaryCallerCapture struct {
	bridge.PaneService
	caller bridge.Caller
}

func (c *boundaryCallerCapture) PaneState(_ context.Context, caller bridge.Caller) (*bridge.PaneState, error) {
	c.caller = caller
	return nil, nil
}

func originalBoundaryCaller(t *testing.T) bridge.Caller {
	t.Helper()
	capture := &boundaryCallerCapture{}
	transport := bridge.NewTransport(bridge.Services{Panes: capture})
	generation, err := transport.AttachView(17, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = transport.Dispatch(context.Background(), bridge.NativeFrame{ViewID: 17, Generation: generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}, bridge.Request{Command: "pane_state", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if !capture.caller.Valid() {
		t.Fatal("fixture did not capture an actual sealed caller")
	}
	return capture.caller
}

func TestNativeBoundaryJoinedForwardsOriginalCallerAndWaitsForHeldCallbackAfterCancellation(t *testing.T) {
	caller := originalBoundaryCaller(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, cancellationSeen, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	sentinel := errors.New("original callback result")
	host := &boundaryJoinedHost{boundaryOrdinaryHost: &boundaryOrdinaryHost{}}
	host.runJoined = func(actual context.Context, original bridge.Caller, fn func(nativebridge.NativeView) error) error {
		if actual != ctx || original.NativeTarget() != caller.NativeTarget() || !original.Valid() {
			t.Error("adapter replaced original context or sealed caller")
		}
		return fn(nativebridge.NativeView{})
	}
	boundary := &nativeBoundary{host: host}
	joined := requireBoundaryJoined(t, boundary)
	done := make(chan error, 1)
	callbackReturned := make(chan struct{})
	completed := false
	go func() {
		done <- joined.WithNativeCallerJoined(ctx, caller, func(nativebridge.NativeView) error {
			defer close(callbackReturned)
			close(entered)
			<-ctx.Done()
			close(cancellationSeen)
			<-release
			return sentinel
		})
	}()
	defer func() {
		cancel()
		releaseOnce.Do(func() { close(release) })
		if !completed {
			select {
			case <-done:
				completed = true
			case <-time.After(time.Second):
				t.Error("failed to join original adapter call during test cleanup")
			}
		}
		select {
		case <-callbackReturned:
		case <-time.After(time.Second):
			t.Error("original native callback did not return during test cleanup")
		}
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("actual adapter did not enter joined callback")
	}
	cancel()
	select {
	case <-cancellationSeen:
	case <-time.After(time.Second):
		t.Fatal("callback did not observe cancellation")
	}
	select {
	case err := <-done:
		completed = true
		t.Fatalf("adapter inferred joined completion before original callback returned: %v", err)
	default:
	}
	if host.calls.Load() != 0 || host.joined.Load() != 1 {
		t.Fatalf("joined request used ordinary path: ordinary=%d joined=%d", host.calls.Load(), host.joined.Load())
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-done:
		completed = true
		if !errors.Is(err, sentinel) {
			t.Fatalf("original callback result replaced: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("adapter failed to return after actual callback acknowledgment")
	}
}

func TestNativeBoundaryJoinedRequiresExplicitCapabilityAndNeverUsesOrdinaryFallback(t *testing.T) {
	ordinary := &boundaryOrdinaryHost{}
	boundary := &nativeBoundary{host: ordinary}
	called := false
	err := requireBoundaryJoined(t, boundary).WithNativeCallerJoined(context.Background(), originalBoundaryCaller(t), func(nativebridge.NativeView) error { called = true; return nil })
	if !errors.Is(err, nativebridge.ErrPlatform) || called || ordinary.calls.Load() != 0 {
		t.Fatalf("ordinary resolver claimed joined completion: error=%v effect=%v ordinary=%d", err, called, ordinary.calls.Load())
	}
}

func TestNativeBoundaryOrdinaryCallerRetainsOriginalCancellationAndResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	host := &boundaryOrdinaryHost{run: func(actual context.Context, _ bridge.Caller, _ func(nativebridge.NativeView) error) error {
		return actual.Err()
	}}
	boundary := &nativeBoundary{host: host}
	if err := boundary.WithNativeCaller(ctx, originalBoundaryCaller(t), func(nativebridge.NativeView) error { t.Error("canceled ordinary callback entered"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("ordinary cancellation changed: %v", err)
	}
	sentinel := errors.New("ordinary native result")
	host.run = func(_ context.Context, _ bridge.Caller, fn func(nativebridge.NativeView) error) error {
		return fn(nativebridge.NativeView{})
	}
	if err := boundary.WithNativeCaller(context.Background(), originalBoundaryCaller(t), func(nativebridge.NativeView) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("ordinary callback result changed: %v", err)
	}
	if host.calls.Load() != 2 {
		t.Fatal("ordinary dispatch count", host.calls.Load())
	}
}

func TestNativeBoundaryJoinedMissingHostRetainsUnavailableError(t *testing.T) {
	boundary := &nativeBoundary{}
	if err := requireBoundaryJoined(t, boundary).WithNativeCallerJoined(context.Background(), originalBoundaryCaller(t), func(nativebridge.NativeView) error { t.Error("missing host executed callback"); return nil }); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatalf("missing host error changed: %v", err)
	}
}

func TestNativeBoundaryTypedNilActualHostRetainsOriginalUnavailableMeaning(t *testing.T) {
	var original *nativebridge.Host
	boundary := &nativeBoundary{host: original}
	if host, err := boundary.get(); host != nil || !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatalf("typed nil actual Host changed availability: host=%v error=%v", host, err)
	}
	if err := boundary.WithNativeCaller(context.Background(), originalBoundaryCaller(t), func(nativebridge.NativeView) error { t.Error("typed nil host entered callback"); return nil }); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatalf("typed nil ordinary error changed: %v", err)
	}
}
