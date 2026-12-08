package hostops

import (
	"context"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

// NativeCallerResolver is host-private. Nativebridge proves originating host,
// live generation/local document, main-queue execution and actual view.window.
// The page never provides NativeView, pointers, a resolver or window IDs.
type NativeCallerResolver interface {
	WithNativeCaller(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
}
