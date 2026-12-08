// Package nativebridge keeps Otto's privileged transport behind native
// WKScriptMessage identity. Host/Transport must never enter Wails' Bind list.
package nativebridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync"
	"unsafe"

	"otto/internal/desktop/bridge"
)

var ErrPlatform = errors.New("native bridge requires a live macOS AppKit main thread")

// ErrNativeCallbackPending means capabilities are revoked but the original
// callback owner is still retained. Retry Close off-main after its actual ACK;
// waiting on AppKit from its own callback would prevent that ACK.
var ErrNativeCallbackPending = errors.New("native callback pending; close must join off the AppKit main thread")

type NativeView struct {
	Window  unsafe.Pointer
	WebView unsafe.Pointer
}

// NativeMessage is populated only by the native callback, never by decoding a
// page's JSON. Generation is held in native state and is never sent to a page.
type NativeMessage struct {
	ViewID     uint64
	Generation uint64
	MainFrame  bool
	URL        string
	Origin     string
}
type SecurityEvent struct {
	ViewID uint64
	Reason string
}
type Response struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *string         `json:"error,omitempty"`
}
type envelope struct {
	ID      string          `json:"id"`
	Command string          `json:"command"`
	Args    json.RawMessage `json:"args"`
}
type record struct {
	label  string
	origin string
	target bridge.EventTarget
}
type nativeDriver interface {
	attach(bridge.EventTarget, string, string, NativeView) error
	respond(bridge.EventTarget, Response)
	deliver(context.Context, bridge.EventTarget, string, json.RawMessage) error
	detach(bridge.EventTarget)
	close(context.Context) error
}
type Host struct {
	backgroundMu     sync.Mutex
	background       PrimaryBackgroundOwner
	backgroundView   uint64
	backgroundJoined bool
	continuity       *ContinuityCoordinator
	apiOrigin        string
	mu               sync.RWMutex
	transport        *bridge.Transport
	router           *bridge.EventRouter
	views            map[uint64]record
	windowOwners     map[uint64]string
	next             uint64
	closed           bool
	nativeCallbacks  int
	nativeDrained    chan struct{}
	driver           nativeDriver
	observer         func(SecurityEvent)
	ctx              context.Context
	cancel           context.CancelFunc
}

func newHost(services bridge.Services, driver nativeDriver) *Host {
	ctx, cancel := context.WithCancel(context.Background())
	h := &Host{views: map[uint64]record{}, windowOwners: map[uint64]string{}, driver: driver, ctx: ctx, cancel: cancel}
	services.BackgroundState = h
	h.transport = bridge.NewTransport(services)
	if coordinator, ok := services.Continuity.(*ContinuityCoordinator); ok {
		h.continuity = coordinator
		coordinator.bind(h, services.Windows)
	}
	h.router = bridge.NewEventRouter(h.transport, h)
	return h
}

// New creates host-private native state. Attach must run from Wails'
// OnNativeReady callback (or an equivalent actual AppKit creation callback).
func New(services bridge.Services, observer func(SecurityEvent)) (*Host, error) {
	return NewWithOptions(services, observer, HostOptions{})
}
func (h *Host) Events() *bridge.EventRouter { return h.router }

// CurrentTarget is for native lifecycle code; document loads rotate its
// generation, while the host-assigned view ID remains stable until destruction.
func (h *Host) CurrentTarget(id uint64) (bridge.EventTarget, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	view, ok := h.views[id]
	if !ok || h.closed {
		return bridge.EventTarget{}, bridge.ErrUnauthorized
	}
	return view.target, nil
}
func (h *Host) register(id uint64, label, origin string) (bridge.EventTarget, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return bridge.EventTarget{}, bridge.ErrUnauthorized
	}
	owner, ok := h.windowOwners[id]
	if !ok {
		owner = label
	}
	generation, err := h.transport.AttachView(id, bridge.View{Label: label, Origin: origin, WindowLabel: owner})
	if err != nil {
		h.mu.Unlock()
		return bridge.EventTarget{}, err
	}
	target := bridge.EventTarget{ViewID: id, Generation: generation}
	h.windowOwners[id] = owner
	h.views[id] = record{label: label, origin: origin, target: target}
	h.mu.Unlock()
	if err := h.bindPrimaryBackground(h.ctx, target); err != nil {
		_ = h.revoke(target.ViewID, target.Generation)
		return bridge.EventTarget{}, err
	}
	return target, nil
}
func (h *Host) Attach(label, origin string, view NativeView) (bridge.EventTarget, error) {
	if h.continuity != nil {
		if err := h.continuity.validateView(h.ctx, view); err != nil {
			return bridge.EventTarget{}, err
		}
	}
	if h.driver == nil {
		return bridge.EventTarget{}, ErrPlatform
	}
	h.mu.Lock()
	h.next++
	id := h.next
	h.mu.Unlock()
	target, err := h.register(id, label, origin)
	if err != nil {
		return target, err
	}
	if err = h.driver.attach(target, label, origin, view); err != nil {
		_ = h.revoke(id, target.Generation)
		h.mu.Lock()
		delete(h.windowOwners, id)
		h.mu.Unlock()
		return bridge.EventTarget{}, err
	}
	h.mu.RLock()
	closed := h.closed
	h.mu.RUnlock()
	if closed {
		h.driver.detach(target)
		return bridge.EventTarget{}, bridge.ErrUnauthorized
	}
	return target, nil
}
func (h *Host) authorized(frame NativeMessage) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.authorizedLocked(frame)
}
func (h *Host) authorizedLocked(frame NativeMessage) bool {
	view, ok := h.views[frame.ViewID]
	if h.closed || !ok || !frame.MainFrame || view.target.Generation != frame.Generation || view.origin != frame.Origin {
		return false
	}
	parsed, err := url.Parse(frame.URL)
	return err == nil && parsed.User == nil && parsed.Opaque == "" && parsed.Scheme+"://"+parsed.Host == view.origin && h.transport.TargetLive(view.target)
}
func (h *Host) documentReady(frame NativeMessage) (bridge.EventTarget, error) {
	h.mu.Lock()
	if !h.authorizedLocked(frame) {
		h.mu.Unlock()
		return bridge.EventTarget{}, bridge.ErrUnauthorized
	}
	old := h.views[frame.ViewID]
	if h.continuity != nil {
		h.continuity.revoked(old.target)
	}
	h.transport.DetachView(frame.ViewID, old.target.Generation)
	generation, err := h.transport.AttachView(frame.ViewID, bridge.View{Label: old.label, Origin: old.origin, WindowLabel: h.windowOwners[frame.ViewID]})
	if err != nil {
		delete(h.views, frame.ViewID)
		h.mu.Unlock()
		return bridge.EventTarget{}, err
	}
	old.target.Generation = generation
	h.views[frame.ViewID] = old
	h.mu.Unlock()
	h.revokePrimaryBackground(bridge.EventTarget{ViewID: frame.ViewID, Generation: frame.Generation})
	if err := h.bindPrimaryBackground(h.ctx, old.target); err != nil {
		_ = h.revoke(old.target.ViewID, old.target.Generation)
		return bridge.EventTarget{}, err
	}
	return old.target, nil
}
func (h *Host) revoke(id, generation uint64) error {
	h.mu.Lock()
	view, ok := h.views[id]
	if !ok {
		h.mu.Unlock()
		return nil
	}
	if view.target.Generation != generation {
		h.mu.Unlock()
		return bridge.ErrUnauthorized
	}
	if h.continuity != nil {
		h.continuity.revoked(view.target)
	}
	h.transport.DetachView(id, generation)
	delete(h.views, id)
	h.mu.Unlock()
	h.revokePrimaryBackground(view.target)
	return nil
}
func (h *Host) Detach(target bridge.EventTarget) error {
	if err := h.revoke(target.ViewID, target.Generation); err != nil {
		return err
	}
	h.mu.Lock()
	delete(h.windowOwners, target.ViewID)
	h.mu.Unlock()
	if handled, err := h.detachPrimaryBackground(target); handled {
		return err
	}
	if h.driver != nil {
		h.driver.detach(target)
	}
	return nil
}

// Reparented records a successful native move without replacing the document.
func (h *Host) Reparented(target bridge.EventTarget, windowLabel string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	view, ok := h.views[target.ViewID]
	if h.closed || !ok || view.target != target {
		return bridge.ErrUnauthorized
	}
	if err := h.transport.ReparentView(target.ViewID, target.Generation, windowLabel); err != nil {
		return err
	}
	h.windowOwners[target.ViewID] = windowLabel
	return nil
}

// ReparentNativeView records an actual factory-owned WKWebView move while its
// document lease may be absent during navigation/bootstrap. It never creates a
// lease or authorizes a caller. Only native lifecycle code with a retained,
// host-assigned view ID may call this; it must follow the actual AppKit move.
func (h *Host) ReparentNativeView(id uint64, windowLabel string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || windowLabel == "" {
		return bridge.ErrUnauthorized
	}
	if _, ok := h.windowOwners[id]; !ok {
		return bridge.ErrUnauthorized
	}
	if view, ok := h.views[id]; ok {
		if err := h.transport.ReparentView(id, view.target.Generation, windowLabel); err != nil {
			return err
		}
	}
	h.windowOwners[id] = windowLabel
	return nil
}
func (h *Host) request(ctx context.Context, frame NativeMessage, raw json.RawMessage) Response {
	var request envelope
	if err := json.Unmarshal(raw, &request); err != nil {
		return failure("", bridge.ErrArguments)
	}
	if request.ID == "" || len(request.ID) > 128 {
		return failure("", bridge.ErrArguments)
	}
	if !h.authorized(frame) {
		return failure(request.ID, bridge.ErrUnauthorized)
	}
	value, err := h.transport.Dispatch(ctx, bridge.NativeFrame{ViewID: frame.ViewID, Generation: frame.Generation, MainFrame: frame.MainFrame, URL: frame.URL, Origin: frame.Origin}, bridge.Request{Command: request.Command, Args: request.Args})
	if err != nil {
		return failure(request.ID, err)
	}
	return Response{ID: request.ID, Result: value}
}
func failure(id string, err error) Response {
	message := err.Error()
	return Response{ID: id, Error: &message}
}
func (h *Host) Deliver(ctx context.Context, target bridge.EventTarget, name string, payload json.RawMessage) error {
	if h.driver == nil {
		return bridge.ErrUnavailable
	}
	if !h.transport.TargetLive(target) {
		return bridge.ErrUnauthorized
	}
	return h.driver.deliver(ctx, target, name, payload)
}
func (h *Host) rejected(id uint64, reason string) {
	if h.observer != nil {
		h.observer(SecurityEvent{ViewID: id, Reason: reason})
	}
}

// Close revokes capabilities immediately, then joins accepted native callbacks
// before scheduling native cleanup. Cancellation or a main-thread pending error
// retains the original owner for an off-main retry; neither is a positive join.
// Native cleanup removes this adapter's handler/script and its cgo.Handle only
// after that drain. In particular a native window-close callback must not wait
// on its own acknowledgment while it is still executing on AppKit's main queue.
func (h *Host) Close(ctx context.Context) error {
	if h.continuity != nil {
		h.continuity.closed()
	}
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		h.cancel()
		for id, view := range h.views {
			h.transport.DetachView(id, view.target.Generation)
		}
		h.views = map[uint64]record{}
		h.windowOwners = map[uint64]string{}
	}
	driver := h.driver
	drained := h.nativeDrained
	h.mu.Unlock()
	if err := h.ClosePrimaryBackground(ctx); err != nil {
		return err
	}
	if drained != nil {
		select {
		case <-drained:
		default:
			if err := ctx.Err(); err != nil {
				return err
			}
			if platform, ok := driver.(interface{ nativeMainThread() bool }); ok && platform.nativeMainThread() {
				return ErrNativeCallbackPending
			}
			select {
			case <-drained:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	if driver == nil {
		return nil
	}
	return driver.close(ctx)
}
