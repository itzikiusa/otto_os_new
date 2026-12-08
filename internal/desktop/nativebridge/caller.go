package nativebridge

import (
	"context"
	"otto/internal/desktop/bridge"
	"sync"
)

// OwnsCaller reads the actual registered document without lending native
// objects or queueing a callback. It is not acknowledgment of native work.
func (h *Host) OwnsCaller(caller bridge.Caller) bool {
	if h == nil {
		return false
	}
	target := caller.NativeTarget()
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed || h.transport == nil {
		return false
	}
	view, ok := h.views[target.ViewID]
	return ok && view.target == target && h.transport.OwnsCaller(caller)
}

// WithNativeCaller lends current native objects only while fn runs on AppKit's
// main queue. Neither pointer may be retained. Authorization comes from the
// native-frame lease, never the display metadata returned to JavaScript.
func (h *Host) WithNativeCaller(ctx context.Context, caller bridge.Caller, fn func(NativeView) error) error {
	return h.withNativeCaller(ctx, caller, fn, false)
}

// WithNativeCallerJoined owns an admitted callback until its actual return or
// the dispatcher's explicit pre-entry rejection. Cancellation never substitutes
// for that acknowledgment. Call off-main while AppKit is alive, and retain the
// native owner until this call returns, including nested native tracking loops.
func (h *Host) WithNativeCallerJoined(ctx context.Context, caller bridge.Caller, fn func(NativeView) error) error {
	return h.withNativeCaller(ctx, caller, fn, true)
}

func (h *Host) withNativeCaller(ctx context.Context, caller bridge.Caller, fn func(NativeView) error, joined bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !h.transport.OwnsCaller(caller) {
		return bridge.ErrUnauthorized
	}
	h.mu.Lock()
	driver := h.driver
	if h.closed {
		h.mu.Unlock()
		return bridge.ErrUnauthorized
	}
	if joined {
		_, ok := driver.(interface {
			withCallerJoined(context.Context, bridge.Caller, func(NativeView) error) error
		})
		if !ok || fn == nil {
			h.mu.Unlock()
			return ErrPlatform
		}
	}
	platform, ok := driver.(interface {
		withCallerAccepted(context.Context, bridge.Caller, func(NativeView) error, bool, func()) error
	})
	if !ok || fn == nil {
		h.mu.Unlock()
		return ErrPlatform
	}
	// Admission and Close's permanent fence use one lock. The dispatcher, not
	// the ordinary caller's ctx select, owns this count through actual ACK.
	if h.nativeCallbacks == 0 {
		h.nativeDrained = make(chan struct{})
	}
	h.nativeCallbacks++
	h.mu.Unlock()
	var once sync.Once
	acknowledge := func() {
		once.Do(func() {
			h.mu.Lock()
			h.nativeCallbacks--
			if h.nativeCallbacks == 0 {
				close(h.nativeDrained)
			}
			h.mu.Unlock()
		})
	}
	return platform.withCallerAccepted(ctx, caller, fn, joined, acknowledge)
}
