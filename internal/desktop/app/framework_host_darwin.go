//go:build darwin && cgo

package app

import (
	"context"
	"errors"
	"net/http"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/wailsruntime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// configureNativeFramework installs one concrete owner on both authenticated
// native commands and the framework. Its HTTP denial is outside all other
// asset middleware, including framework stream and parked-event routes.
func configureNativeFramework(options application.Options, services bridge.Services, transport *wailsruntime.Transport) (application.Options, bridge.Services, error) {
	if transport == nil || options.Assets.Handler == nil {
		return application.Options{}, bridge.Services{}, errors.New("native framework requires its concrete transport and actual assets")
	}
	if options.Transport != nil || services.FrameworkRuntime != nil {
		return application.Options{}, bridge.Services{}, errors.New("native framework already has a transport owner")
	}
	inner := options.Assets.Middleware
	options.Assets.Middleware = func(next http.Handler) http.Handler {
		if inner != nil {
			next = inner(next)
		}
		return transport.Middleware(next)
	}
	options.Transport = transport
	services.FrameworkRuntime = transport
	return options, services, nil
}

// Both callbacks run synchronously on the original pre-navigation AppKit path.
// The existing Host.Attach must succeed before the runtime borrows that view.
func attachNativeFrameworkPrimary(attach, bind func() error) error {
	if attach == nil || bind == nil {
		return errors.New("native framework requires actual primary attachment and binding")
	}
	if err := attach(); err != nil {
		return err
	}
	return bind()
}

// drainNativeFramework runs off-main while the application's dispatcher and
// original view still exist. A canceled/failed/unjoined runtime never permits
// provider retirement, original native Close/release or final application quit.
func drainNativeFramework(ctx context.Context, closeRuntime func(context.Context) error, closeNative func() error) error {
	if ctx == nil || closeRuntime == nil || closeNative == nil {
		return errors.New("native framework retirement requires an owned runtime drain and native cleanup")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := closeRuntime(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return closeNative()
}
