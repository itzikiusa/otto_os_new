//go:build darwin && cgo

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
int otto_continuity_actual_store(void *window,void *view,const char *identifier);
*/
import "C"
import (
	"context"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/profilestore"
	"sync/atomic"
	"unsafe"
)

type nativeContinuityStoreOwner struct {
	profile *profilestore.Profile
	host    *nativebridge.Host
	primary func(string) bool
	closed  atomic.Bool
}

func (o *nativeContinuityStoreOwner) revokeContinuity() { o.closed.Store(true) }
func (o *nativeContinuityStoreOwner) SelectedProfileIdentity() (uint64, uint64, uint32) {
	if o.closed.Load() {
		return 0, 0, 0
	}
	identity, err := o.profile.Identity()
	if err != nil {
		return 0, 0, 0
	}
	return identity.Device, identity.Inode, identity.UID
}
func (o *nativeContinuityStoreOwner) TargetStoreIdentifier() string {
	if o.closed.Load() {
		return ""
	}
	return o.profile.Identifier()
}
func (o *nativeContinuityStoreOwner) validateView(ctx context.Context, view nativebridge.NativeView) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.closed.Load() || o.primary == nil || o.profile.Validate() != nil {
		return bridge.ErrUnavailable
	}
	identifier := o.profile.Identifier()
	if identifier == "" || !o.primary(identifier) {
		return bridge.ErrUnauthorized
	}
	raw := C.CString(identifier)
	defer C.free(unsafe.Pointer(raw))
	if C.otto_continuity_actual_store(view.Window, view.WebView, raw) == 0 {
		return bridge.ErrUnauthorized
	}
	return nil
}
func (o *nativeContinuityStoreOwner) ValidateSelectedStore(ctx context.Context, caller bridge.Caller) error {
	if o.closed.Load() || o.profile.Validate() != nil {
		return bridge.ErrUnavailable
	}
	return o.host.WithNativeCaller(ctx, caller, func(view nativebridge.NativeView) error { return o.validateView(ctx, view) })
}

// Native construction/Attach already executes on AppKit's main queue. This
// helper refuses off-main instead of performing an unowned dispatch or retaining
// native objects. Per-RPC checks above use the original Caller queue primitive.
func (o *nativeContinuityStoreOwner) ValidateSelectedView(ctx context.Context, view nativebridge.NativeView) error {
	return o.validateView(ctx, view)
}

var _ nativebridge.ContinuityStoreOwner = (*nativeContinuityStoreOwner)(nil)
