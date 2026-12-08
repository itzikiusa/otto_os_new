package nativebridge

import (
	"context"
	"errors"

	"otto/internal/desktop/bridge"
)

// PrimaryBackgroundOwner is a single primary presentation publisher, not a
// native target registry. Revoke is nonblocking and safe on AppKit; Close joins
// accepted work off-main before the driver releases the original view.
type PrimaryBackgroundOwner interface {
	Bind(context.Context, bridge.EventTarget) error
	Revoke(bridge.EventTarget)
	Snapshot(bridge.EventTarget) (bridge.WindowBackgroundState, error)
	Close(context.Context) error
}

func (h *Host) primaryBackgroundTarget(target bridge.EventTarget) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	view, ok := h.views[target.ViewID]
	return !h.closed && ok && view.target == target && view.label == "main" && h.windowOwners[target.ViewID] == "main" && h.transport.TargetLive(target)
}

// InstallPrimaryBackground is native composition only. The actual primary
// factory supplies the owner and captured target after its single Host.Attach.
func (h *Host) InstallPrimaryBackground(ctx context.Context, target bridge.EventTarget, owner PrimaryBackgroundOwner) error {
	_, err := h.AdoptPrimaryBackground(ctx, target, owner)
	return err
}

// AdoptPrimaryBackground makes ownership explicit. False guarantees Bind was
// never entered; the caller can join its unbound worker without native work.
// True transfers lifetime to Host even when Bind or parent cancellation fails.
func (h *Host) AdoptPrimaryBackground(ctx context.Context, target bridge.EventTarget, owner PrimaryBackgroundOwner) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	h.backgroundMu.Lock()
	defer h.backgroundMu.Unlock()
	if !h.primaryBackgroundTarget(target) {
		return false, bridge.ErrUnauthorized
	}
	if owner == nil || h.background != nil {
		return false, bridge.ErrUnavailable
	}
	h.background, h.backgroundView = owner, target.ViewID
	// Retain the owner on a failed bind too: Host.Close owns its eventual join.
	err := owner.Bind(h.ctx, target)
	if !h.primaryBackgroundTarget(target) {
		return true, errors.Join(err, ctx.Err(), bridge.ErrUnauthorized)
	}
	return true, errors.Join(err, ctx.Err())
}

func (h *Host) bindPrimaryBackground(ctx context.Context, target bridge.EventTarget) error {
	h.backgroundMu.Lock()
	defer h.backgroundMu.Unlock()
	if h.background == nil || h.backgroundView != target.ViewID {
		return nil
	}
	if h.backgroundJoined || !h.primaryBackgroundTarget(target) {
		return bridge.ErrUnauthorized
	}
	err := h.background.Bind(ctx, target)
	if !h.primaryBackgroundTarget(target) {
		return errors.Join(err, ctx.Err(), bridge.ErrUnauthorized)
	}
	if ctx.Err() != nil {
		return errors.Join(err, ctx.Err())
	}
	if errors.Is(err, bridge.ErrUnauthorized) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if err != nil {
		// Presentation failure cannot revoke a legitimate document. Keep the
		// retained owner retryable and the snapshot unavailable/art static.
		if diagnostic, ok := h.background.(interface{ ReportBackgroundError(error) }); ok {
			diagnostic.ReportBackgroundError(err)
		}
	}
	return nil
}

func (h *Host) revokePrimaryBackground(target bridge.EventTarget) {
	h.backgroundMu.Lock()
	defer h.backgroundMu.Unlock()
	if h.background != nil && h.backgroundView == target.ViewID && !h.backgroundJoined {
		h.background.Revoke(target)
	}
}

// The bridge checks strict empty args and real primary route before entering
// here. Recheck transport ownership: equal numeric IDs from another Host confer
// no access to this owner's snapshot.
func (h *Host) ReadWindowBackgroundState(ctx context.Context, caller bridge.Caller) (bridge.WindowBackgroundState, error) {
	if err := ctx.Err(); err != nil {
		return bridge.WindowBackgroundState{}, err
	}
	if !h.transport.OwnsCaller(caller) {
		return bridge.WindowBackgroundState{}, bridge.ErrUnauthorized
	}
	target := caller.NativeTarget()
	h.backgroundMu.Lock()
	defer h.backgroundMu.Unlock()
	if !h.primaryBackgroundTarget(target) {
		return bridge.WindowBackgroundState{}, bridge.ErrUnauthorized
	}
	if h.background == nil || h.backgroundJoined || h.backgroundView != target.ViewID {
		return bridge.WindowBackgroundState{}, bridge.ErrUnavailable
	}
	return h.background.Snapshot(target)
}

func (h *Host) closePrimaryBackgroundLocked(ctx context.Context) error {
	if h.background == nil || h.backgroundJoined {
		return nil
	}
	if platform, ok := h.driver.(interface{ nativeMainThread() bool }); ok && platform.nativeMainThread() {
		return ErrNativeCallbackPending
	}
	if err := h.background.Close(ctx); err != nil {
		return err
	}
	h.backgroundJoined = true
	return nil
}

// ClosePrimaryBackground is also the shell's early native retirement barrier.
// Returning a pending/canceled error never permits subsequent view retirement.
func (h *Host) ClosePrimaryBackground(ctx context.Context) error {
	h.backgroundMu.Lock()
	defer h.backgroundMu.Unlock()
	return h.closePrimaryBackgroundLocked(ctx)
}

func (h *Host) detachPrimaryBackground(target bridge.EventTarget) (bool, error) {
	h.backgroundMu.Lock()
	defer h.backgroundMu.Unlock()
	if h.background == nil || h.backgroundView != target.ViewID {
		return false, nil
	}
	if err := h.closePrimaryBackgroundLocked(context.Background()); err != nil {
		return true, err
	}
	if h.driver != nil {
		h.driver.detach(target)
	}
	return true, nil
}
