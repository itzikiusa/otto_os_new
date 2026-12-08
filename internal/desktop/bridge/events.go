package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// EventTarget contains only native host identity. Deliver must revalidate this
// target on AppKit's main queue with Transport.TargetLive before evaluating JS;
// a delayed task must not reach a destroyed/reused view or a new document.
type EventTarget struct {
	ViewID     uint64
	Generation uint64
}
type EventSink interface {
	Deliver(context.Context, EventTarget, string, json.RawMessage) error
}

// WindowBackgroundState is native presentation state, never page-provided
// authority. Revision is monotonic for one native observer/document lifetime.
type WindowBackgroundState struct {
	Visible         bool   `json:"visible"`
	Occluded        bool   `json:"occluded"`
	BatteryConserve bool   `json:"batteryConserve"`
	Revision        uint64 `json:"revision"`
}

func (t *Transport) backgroundPrimary(target EventTarget) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	view, ok := t.views[target.ViewID]
	return ok && view.generation == target.Generation && view.Label == "main" && view.WindowLabel == "main" && assetOrigin(view.Origin)
}

// Capture and pass the target unchanged: resolving a label at delivery time
// could give an old callback authority over a replacement document.
func (r *EventRouter) WindowBackgroundState(ctx context.Context, target EventTarget, state WindowBackgroundState) error {
	if !r.transport.backgroundPrimary(target) {
		return ErrUnauthorized
	}
	if r.sink == nil {
		return ErrUnavailable
	}
	return r.deliver(ctx, target, "otto://window-background-state", state)
}

type EventRouter struct {
	transport   *Transport
	sink        EventSink
	mu          sync.RWMutex
	childToHost map[string]string
	hostToChild map[string]string
}

func NewEventRouter(transport *Transport, sink EventSink) *EventRouter {
	return &EventRouter{transport: transport, sink: sink, childToHost: map[string]string{}, hostToChild: map[string]string{}}
}
func (t *Transport) target(label string) (EventTarget, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for id, v := range t.views {
		if v.Label == label {
			return EventTarget{id, v.generation}, nil
		}
	}
	return EventTarget{}, ErrUnavailable
}
func (t *Transport) TargetLive(target EventTarget) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	v, ok := t.views[target.ViewID]
	return ok && v.generation == target.Generation
}
func (t *Transport) targets() []EventTarget {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]EventTarget, 0, len(t.views))
	for id, v := range t.views {
		out = append(out, EventTarget{id, v.generation})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ViewID < out[j].ViewID })
	return out
}
func (r *EventRouter) emit(ctx context.Context, label, name string, payload any) error {
	if r.sink == nil {
		return ErrUnavailable
	}
	target, err := r.transport.target(label)
	if err != nil {
		return err
	}
	return r.deliver(ctx, target, name, payload)
}
func (r *EventRouter) deliver(ctx context.Context, target EventTarget, name string, payload any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !r.transport.TargetLive(target) {
		return ErrUnauthorized
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return r.sink.Deliver(ctx, target, name, raw)
}
func (r *EventRouter) SetPaneOwner(host, child string) error {
	if !registryLabel(host) || child != "otto-pane-"+host {
		return ErrUnauthorized
	}
	if _, err := r.transport.target(host); err != nil {
		return err
	}
	if _, err := r.transport.target(child); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.hostToChild[host]; ok && existing != child {
		return ErrUnauthorized
	}
	if existing, ok := r.childToHost[child]; ok && existing != host {
		return ErrUnauthorized
	}
	r.hostToChild[host] = child
	r.childToHost[child] = host
	return nil
}
func (r *EventRouter) RemovePaneOwner(host string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	child := r.hostToChild[host]
	delete(r.hostToChild, host)
	delete(r.childToHost, child)
}
func (r *EventRouter) Menu(ctx context.Context, focused, menuID string) error {
	r.mu.RLock()
	host := r.childToHost[focused]
	r.mu.RUnlock()
	if host != "" {
		focused = host
	}
	if strings.HasPrefix(focused, "otto-pane-window-") {
		companionHost := strings.TrimPrefix(focused, "otto-pane-window-")
		r.mu.RLock()
		_, owned := r.hostToChild[companionHost]
		r.mu.RUnlock()
		if owned {
			// panes::menu_host notifies the host which document owns its menu before
			// emitting the actual menu ID. This matters for model-aware Select All.
			_ = r.emit(ctx, companionHost, "otto://pane-to-host", struct {
				NS   string `json:"ns"`
				Type string `json:"type"`
			}{"otto-side", "focus"})
			focused = companionHost
		}
	}
	if registryLabel(focused) || numbered(focused, "popout-") {
		if _, err := r.transport.target(focused); err == nil {
			return r.emit(ctx, focused, "otto://menu", menuID)
		}
	}
	if _, err := r.transport.target("main"); err == nil {
		return r.emit(ctx, "main", "otto://menu", menuID)
	}
	r.transport.mu.RLock()
	var candidates []string
	for _, view := range r.transport.views {
		if registryLabel(view.Label) || numbered(view.Label, "popout-") {
			candidates = append(candidates, view.Label)
		}
	}
	r.transport.mu.RUnlock()
	sort.Strings(candidates)
	if len(candidates) == 0 {
		return ErrUnavailable
	}
	return r.emit(ctx, candidates[0], "otto://menu", menuID)
}
func (r *EventRouter) BarShown(ctx context.Context, width, height float64) error {
	return r.emit(ctx, "otto-bar", "otto://bar-shown", struct {
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	}{width, height})
}
func (r *EventRouter) BarHidden(ctx context.Context) error {
	return r.emit(ctx, "otto-bar", "otto://bar-hidden", nil)
}
func (r *EventRouter) AssistantVoice(ctx context.Context, pressed bool) error {
	return r.emit(ctx, "otto-bar", "otto://assistant-voice", struct {
		Pressed bool `json:"pressed"`
	}{pressed})
}
func (r *EventRouter) TrayShown(ctx context.Context) error {
	return r.emit(ctx, "otto-tray", "otto://tray-shown", nil)
}

// Browser ownership is supplied by native browser lifecycle code, never the
// page's requested target. Preserve the source two-element tuple payload.
func (r *EventRouter) BrowserURL(ctx context.Context, owner, id, url string) error {
	return r.emit(ctx, owner, "otto://browser-url", [2]string{id, url})
}
func (r *EventRouter) BrowserNewTab(ctx context.Context, owner, url string) error {
	return r.emit(ctx, owner, "otto://browser-new-tab", url)
}
func (r *EventRouter) PaneState(ctx context.Context, host string, state *PaneState) error {
	r.mu.RLock()
	child, ok := r.hostToChild[host]
	r.mu.RUnlock()
	if !ok {
		return ErrUnauthorized
	}
	if state != nil && (state.Host != host || state.Child != child) {
		return ErrUnauthorized
	}
	hostErr := r.emit(ctx, host, "otto://pane-state", state)
	if state == nil {
		return hostErr
	}
	return errors.Join(hostErr, r.emit(ctx, child, "otto://pane-state", state))
}
func (r *EventRouter) PaneToHost(ctx context.Context, caller Caller, message json.RawMessage) error {
	if !caller.Valid() || !localPaneDocument(caller) {
		return ErrUnauthorized
	}
	r.mu.RLock()
	host, ok := r.childToHost[caller.Label()]
	r.mu.RUnlock()
	if !ok {
		return ErrUnauthorized
	}
	if !relayOK(message, true) {
		return fmt.Errorf("Invalid pane guest message")
	}
	return r.emit(ctx, host, "otto://pane-to-host", message)
}
func (r *EventRouter) PaneToGuest(ctx context.Context, caller Caller, message json.RawMessage) error {
	if !caller.Valid() || !localPaneDocument(caller) {
		return ErrUnauthorized
	}
	r.mu.RLock()
	child, ok := r.hostToChild[caller.Label()]
	r.mu.RUnlock()
	if !ok {
		return ErrUnauthorized
	}
	if !relayOK(message, false) {
		return fmt.Errorf("Invalid pane host message")
	}
	return r.emit(ctx, child, "otto://pane-to-guest", message)
}
func (r *EventRouter) DaemonState(ctx context.Context, report DaemonReport) error {
	if r.sink == nil {
		return ErrUnavailable
	}
	var failures []error
	for _, target := range r.transport.targets() {
		if err := r.deliver(ctx, target, "otto://daemon-state", report); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
