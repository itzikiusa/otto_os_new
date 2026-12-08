package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

// Begin must allocate only a native-owned presentation record. The real
// constructor is used; joined resolution validates the real owning transport
// and lends no real native objects. Begin must not execute a platform command.
type beginOrdinaryResolver struct {
	calls atomic.Int32
	owner *bridge.Transport
}

func (r *beginOrdinaryResolver) WithNativeCaller(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error {
	r.calls.Add(1)
	return errors.New("begin unexpectedly requested ordinary native work")
}

type beginJoinedResolver struct {
	*beginOrdinaryResolver
	joined atomic.Int32
	before func()
}

func (r *beginJoinedResolver) WithNativeCallerJoined(ctx context.Context, caller bridge.Caller, fn func(nativebridge.NativeView) error) error {
	r.joined.Add(1)
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.owner == nil || !r.owner.OwnsCaller(caller) {
		return bridge.ErrUnauthorized
	}
	if r.before != nil {
		r.before()
	}
	return fn(nativebridge.NativeView{})
}

type beginEvents struct{}

func (beginEvents) BrowserURL(context.Context, string, string, string) error { return nil }
func (beginEvents) BrowserNewTab(context.Context, string, string) error      { return nil }

type beginPlatformGuard struct {
	original nativePlatform
	effects  atomic.Int32
}

func (p *beginPlatformGuard) execute(context.Context, nativebridge.NativeView, string, Command) (json.RawMessage, error) {
	p.effects.Add(1)
	return nil, errors.New("begin attempted a platform mutation")
}
func (p *beginPlatformGuard) evaluate(context.Context, nativebridge.NativeView, string, string, string) (PendingEval, error) {
	p.effects.Add(1)
	return PendingEval{}, errors.New("begin attempted a platform eval")
}
func (p *beginPlatformGuard) observe(context.Context, nativebridge.NativeView, string, string, func(nativebridge.NativeView) error) error {
	p.effects.Add(1)
	return errors.New("begin attempted a platform observation")
}
func (p *beginPlatformGuard) close(ctx context.Context) error { return p.original.close(ctx) }

func beginBackend(t *testing.T, resolver CallerResolver) *Backend {
	t.Helper()
	backend, err := NewNative(NativeOptions{Resolver: resolver, Events: beginEvents{}})
	if err != nil {
		t.Fatalf("actual NewNative constructor unavailable: %v", err)
	}
	guard := &beginPlatformGuard{original: backend.platform}
	backend.platform = guard
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := backend.Close(ctx); err != nil {
			t.Error("original backend close", err)
		}
		if guard.effects.Load() != 0 {
			t.Error("begin reached platform effects", guard.effects.Load())
		}
	})
	return backend
}
func beginTransport(t *testing.T, backend *Backend, id uint64, label string) (*bridge.Transport, bridge.NativeFrame) {
	t.Helper()
	transport := bridge.NewTransport(bridge.Services{Browser: New(backend)})
	// An actual native Host owns one transport. A second caller transport must
	// not be silently substituted into this backend's original resolver.
	switch resolver := backend.options.Resolver.(type) {
	case *beginJoinedResolver:
		if resolver.owner == nil {
			resolver.owner = transport
		}
	case *beginOrdinaryResolver:
		if resolver.owner == nil {
			resolver.owner = transport
		}
	}
	generation, err := transport.AttachView(id, bridge.View{Label: label, Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	return transport, bridge.NativeFrame{ViewID: id, Generation: generation, MainFrame: true, URL: "wails://wails/index.html#/browser", Origin: "wails://wails"}
}
func dispatchBegin(transport *bridge.Transport, frame bridge.NativeFrame, args string) (json.RawMessage, error) {
	return transport.Dispatch(context.Background(), frame, bridge.Request{Command: "browser_surface_begin", Args: json.RawMessage(args)})
}

type beginReceipt struct {
	RequestID string  `json:"requestId"`
	Lifetime  string  `json:"lifetime"`
	State     string  `json:"state"`
	Epoch     *string `json:"epoch"`
}

func requireBeginReceipt(t *testing.T, transport *bridge.Transport, frame bridge.NativeFrame, request string) beginReceipt {
	t.Helper()
	raw, err := dispatchBegin(transport, frame, `{"requestId":"`+request+`"}`)
	if err != nil {
		t.Fatalf("actual browser_surface_begin dispatch failed: %v", err)
	}
	var receipt beginReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 4 || !bytes.Equal(bytes.TrimSpace(fields["epoch"]), []byte("null")) || receipt.RequestID != request || receipt.Lifetime == "" || len(receipt.Lifetime) > 256 || receipt.State != "parked" || receipt.Epoch != nil {
		t.Fatalf("begin must return only request identity, bounded lifetime, parked state and null epoch; it is not a park proof: %s", raw)
	}
	return receipt
}

func TestBrowserSurfaceBeginActualDispatchIsIdempotentAndCreatesNoNativeSurface(t *testing.T) {
	resolver := &beginJoinedResolver{beginOrdinaryResolver: &beginOrdinaryResolver{}}
	backend := beginBackend(t, resolver)
	transport, frame := beginTransport(t, backend, 1, "main")
	first := requireBeginReceipt(t, transport, frame, "begin-original")
	second := requireBeginReceipt(t, transport, frame, "begin-original")
	if first != second {
		t.Fatalf("identical begin retry changed original receipt: first=%+v second=%+v", first, second)
	}
	frame.URL = "wails://wails/index.html#/agents"
	if again := requireBeginReceipt(t, transport, frame, "begin-original"); again != first {
		t.Fatal("route metadata replaced the same sealed native document owner")
	}
	other := requireBeginReceipt(t, transport, frame, "begin-second-presentation")
	if other.Lifetime == first.Lifetime {
		t.Fatal("sibling presentation reused original lifetime")
	}
	requireBeginReceipt(t, transport, frame, strings.Repeat("a", 128))
	if resolver.calls.Load() != 0 || resolver.joined.Load() == 0 {
		t.Fatal("begin must validate original caller through joined resolver without ordinary fallback", resolver.calls.Load(), resolver.joined.Load())
	}
}

func TestBrowserSurfaceBeginSameRequestCannotAdoptAnotherDocumentOrTransportLifetime(t *testing.T) {
	resolver := &beginJoinedResolver{beginOrdinaryResolver: &beginOrdinaryResolver{}}
	backend := beginBackend(t, resolver)
	transport, frame := beginTransport(t, backend, 1, "main")
	first := requireBeginReceipt(t, transport, frame, "same-request")
	generation, err := transport.AttachView(2, bridge.View{Label: "w2", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	secondFrame := frame
	secondFrame.ViewID = 2
	secondFrame.Generation = generation
	second := requireBeginReceipt(t, transport, secondFrame, "same-request")
	if first.Lifetime == second.Lifetime {
		t.Fatal("second document adopted original presentation lifetime")
	}
	foreign, foreignFrame := beginTransport(t, backend, 1, "main")
	if foreignFrame.ViewID != frame.ViewID || foreignFrame.Generation != frame.Generation {
		t.Fatal("fixture must preserve colliding numeric identities across transports")
	}
	if _, err := dispatchBegin(foreign, foreignFrame, `{"requestId":"same-request"}`); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("foreign transport with colliding numeric document identity reached original backend: %v", err)
	}
	legitimateResolver := &beginJoinedResolver{beginOrdinaryResolver: &beginOrdinaryResolver{}}
	legitimateBackend := beginBackend(t, legitimateResolver)
	legitimate, legitimateFrame := beginTransport(t, legitimateBackend, 1, "main")
	third := requireBeginReceipt(t, legitimate, legitimateFrame, "same-request")
	if third.Lifetime == first.Lifetime || third.Lifetime == second.Lifetime {
		t.Fatal("independent legitimate backend reused another native lifetime")
	}
}

func TestBrowserSurfaceBeginRevokedDocumentCannotRetryAndSameViewReplacementGetsNewLifetime(t *testing.T) {
	resolver := &beginJoinedResolver{beginOrdinaryResolver: &beginOrdinaryResolver{}}
	backend := beginBackend(t, resolver)
	transport, frame := beginTransport(t, backend, 1, "main")
	first := requireBeginReceipt(t, transport, frame, "same-request")
	transport.DetachView(frame.ViewID, frame.Generation)
	if _, err := dispatchBegin(transport, frame, `{"requestId":"same-request"}`); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("revoked native document retried begin: %v", err)
	}
	generation, err := transport.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	frame.Generation = generation
	if second := requireBeginReceipt(t, transport, frame, "same-request"); second.Lifetime == first.Lifetime {
		t.Fatal("same-view replacement adopted revoked document lifetime")
	}
}

func TestBrowserSurfaceBeginRefusesOrdinaryOnlyResolverWithoutFallback(t *testing.T) {
	resolver := &beginOrdinaryResolver{}
	backend := beginBackend(t, resolver)
	transport, frame := beginTransport(t, backend, 1, "main")
	if _, err := dispatchBegin(transport, frame, `{"requestId":"unsupported"}`); !errors.Is(err, nativebridge.ErrPlatform) {
		t.Fatalf("missing joined capability must explicitly refuse begin: %v", err)
	}
	if resolver.calls.Load() != 0 {
		t.Fatal("managed begin used ordinary resolver fallback")
	}
}

func TestBrowserSurfaceBeginStrictRequestCannotChooseNativeIdentityOrEpoch(t *testing.T) {
	resolver := &beginJoinedResolver{beginOrdinaryResolver: &beginOrdinaryResolver{}}
	backend := beginBackend(t, resolver)
	transport, frame := beginTransport(t, backend, 1, "main")
	for _, args := range []string{`{}`, `null`, `[]`, `{"requestId":null}`, `{"requestId":1}`, `{"requestId":""}`, `{"RequestId":"wrong-case"}`, `{"requestId":"a","requestId":"b"}`, `{"requestId":"original","lifetime":"foreign"}`, `{"requestId":"original","viewId":2}`, `{"requestId":"original","epoch":"foreign"}`, `{"requestId":"` + strings.Repeat("a", 129) + `"}`, `{"requestId":"` + strings.Repeat("é", 65) + `"}`, `{"requestId":"` + strings.Repeat("a", 1025) + `"}`} {
		if _, err := dispatchBegin(transport, frame, args); !errors.Is(err, bridge.ErrArguments) {
			t.Errorf("malformed begin was not rejected by strict additive decoder: args=%s error=%v", args, err)
		}
	}
	if resolver.calls.Load() != 0 || resolver.joined.Load() != 0 {
		t.Fatal("invalid request reached native work")
	}
}

func TestBrowserSurfaceBeginKeepsActualTransportCallerAndCancellationRefusals(t *testing.T) {
	resolver := &beginJoinedResolver{beginOrdinaryResolver: &beginOrdinaryResolver{}}
	backend := beginBackend(t, resolver)
	transport, frame := beginTransport(t, backend, 1, "main")
	for _, mutate := range []func(*bridge.NativeFrame){func(f *bridge.NativeFrame) { f.MainFrame = false }, func(f *bridge.NativeFrame) { f.Generation++ }, func(f *bridge.NativeFrame) { f.Origin = "https://foreign.invalid"; f.URL = "https://foreign.invalid/" }} {
		wrong := frame
		mutate(&wrong)
		if _, err := dispatchBegin(transport, wrong, `{"requestId":"original"}`); !errors.Is(err, bridge.ErrUnauthorized) {
			t.Fatalf("wrong native document admitted: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := transport.Dispatch(ctx, frame, bridge.Request{Command: "browser_surface_begin", Args: json.RawMessage(`{"requestId":"canceled"}`)}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled begin changed transport admission: %v", err)
	}
	if resolver.calls.Load() != 0 || resolver.joined.Load() != 0 {
		t.Fatal("refused caller reached native work")
	}
}

func TestBrowserSurfaceBeginGlobalBackendCapacityNeverEvictsOriginalRetry(t *testing.T) {
	resolver := &beginJoinedResolver{beginOrdinaryResolver: &beginOrdinaryResolver{}}
	backend := beginBackend(t, resolver)
	transport, frame := beginTransport(t, backend, 1, "main")
	generation, err := transport.AttachView(2, bridge.View{Label: "w2", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	other := frame
	other.ViewID = 2
	other.Generation = generation
	first := requireBeginReceipt(t, transport, frame, "capacity-0")
	for index := 1; index < 4096; index++ {
		target := frame
		if index%2 == 1 {
			target = other
		}
		requireBeginReceipt(t, transport, target, fmt.Sprintf("capacity-%d", index))
	}
	if _, err := dispatchBegin(transport, other, `{"requestId":"over-capacity"}`); err == nil || !strings.Contains(err.Error(), "capacity") {
		t.Fatalf("global backend capacity was not explicitly refused: %v", err)
	}
	if retry := requireBeginReceipt(t, transport, frame, "capacity-0"); retry != first {
		t.Fatal("capacity evicted or reassigned original begin receipt")
	}
}

func TestBrowserSurfaceBeginBackendCloseFencesAcceptedCallbackAndLaterRetries(t *testing.T) {
	resolver := &beginJoinedResolver{beginOrdinaryResolver: &beginOrdinaryResolver{}}
	backend := beginBackend(t, resolver)
	transport, frame := beginTransport(t, backend, 1, "main")
	requireBeginReceipt(t, transport, frame, "before-close")
	resolver.before = func() {
		if err := backend.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}
	if _, err := dispatchBegin(transport, frame, `{"requestId":"accepted-before-close"}`); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatalf("accepted callback allocated after original backend close: %v", err)
	}
	resolver.before = nil
	for _, id := range []string{"before-close", "after-close"} {
		if _, err := dispatchBegin(transport, frame, `{"requestId":"`+id+`"}`); !errors.Is(err, bridge.ErrUnavailable) {
			t.Fatalf("closed backend returned or created begin receipt: %v", err)
		}
	}
}

func TestBrowserSurfaceBeginRechecksOriginalCallerInsideJoinedCallback(t *testing.T) {
	resolver := &beginJoinedResolver{beginOrdinaryResolver: &beginOrdinaryResolver{}}
	backend := beginBackend(t, resolver)
	transport, frame := beginTransport(t, backend, 1, "main")
	resolver.before = func() { transport.DetachView(frame.ViewID, frame.Generation) }
	if _, err := dispatchBegin(transport, frame, `{"requestId":"retired-after-admission"}`); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("joined callback minted lifetime after original caller retired: %v", err)
	}
}
