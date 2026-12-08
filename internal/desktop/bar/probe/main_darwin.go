//go:build darwin && cgo && otto_native_bar_probe

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_bar_probe_start(void *window,void *view);
void otto_bar_probe_created(void *window,void *view);
int otto_bar_probe_observe(int stage,void *window,void *view);
int otto_bar_probe_tray_menu(void *menu);
*/
import "C"

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"io/fs"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/desktop/bar"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/tray"
	"otto/internal/desktop/windows"
)

//go:embed assets/*
var assets embed.FS
var factory *windows.Factory
var host *nativebridge.Host
var backend *bar.Backend
var service *bar.Service
var trayBackend *tray.Backend
var trayService *tray.Service
var targets sync.Map
var failures atomic.Int32
var done = make(chan struct{})
var finishOnce sync.Once

type shownEvents struct{}

func (shownEvents) TrayShown(ctx context.Context) error { return host.Events().TrayShown(ctx) }

type barEvents struct{}

func (barEvents) BarShown(ctx context.Context, w, h float64) error {
	return host.Events().BarShown(ctx, w, h)
}
func (barEvents) BarHidden(ctx context.Context) error { return host.Events().BarHidden(ctx) }
func (barEvents) AssistantVoice(ctx context.Context, p bool) error {
	return host.Events().AssistantVoice(ctx, p)
}
func report(name string, passed bool) {
	if passed {
		fmt.Println("PASS", name)
	} else {
		fmt.Println("FAIL", name)
		failures.Add(1)
	}
}

//export ottoBarProbeReport
func ottoBarProbeReport(name *C.char, passed C.int) {
	if C.GoString(name) == "complete" {
		finishOnce.Do(func() { close(done) })
		return
	}
	report(C.GoString(name), passed != 0)
}

//export ottoBarProbeObserve
func ottoBarProbeObserve(stage C.int) C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := backend.WithNativeState(ctx, func(state nativebridge.NativeView) error {
		if C.otto_bar_probe_observe(stage, state.Window, state.WebView) == 0 {
			return errors.New("native bar observation failed")
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "bar observation:", err)
		return 0
	}
	return 1
}

//export ottoBarProbeAction
func ottoBarProbeAction(operation C.int) C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var err error
	switch operation {
	case 0:
		err = service.Voice(ctx, true)
	case 1:
		err = service.Voice(ctx, false)
	case 2:
		service.Close()
		err = backend.Close(ctx)
	case 3:
		err = trayService.Show(ctx, nil)
	case 4:
		err = trayBackend.WithNativeState(ctx, func(state tray.NativeState) error {
			if C.otto_bar_probe_tray_menu(state.Menu) == 0 {
				return errors.New("real native Ask menu dispatch failed")
			}
			return nil
		})
	case 6:
		visible, visibleErr := trayBackend.PanelVisible(ctx)
		if visibleErr == nil && !visible {
			return 1
		}
		return 0
	case 5:
		canceled, cancelNow := context.WithCancel(ctx)
		cancelNow()
		called := false
		err = backend.WithNativeState(canceled, func(nativebridge.NativeView) error { called = true; return nil })
		if errors.Is(err, context.Canceled) && !called {
			return 1
		}
		return 0
	default:
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bar action:", err)
		return 0
	}
	return 1
}

//export ottoBarProbeClosed
func ottoBarProbeClosed() C.int {
	called := false
	err := backend.WithNativeState(context.Background(), func(nativebridge.NativeView) error { called = true; return nil })
	_, targetPresent := targets.Load(bar.Label)
	if errors.Is(err, bridge.ErrUnavailable) && !called && !targetPresent {
		return 1
	}
	return 0
}

func main() {
	var err error
	factory, err = windows.NewNative(windows.NativeOptions{
		Attach: func(label string, view nativebridge.NativeView) error {
			target, err := host.Attach(label, "wails://wails", view)
			if err == nil {
				targets.Store(label, target)
			}
			return err
		},
		Created: func(label string, _ windows.ViewRole, view nativebridge.NativeView) {
			if label == bar.Label {
				report("real-bar-panel-owner-bound", backend.BindPanel(label, view) == nil)
				C.otto_bar_probe_created(view.Window, view.WebView)
			}
			if label == tray.PopoverLabel {
				report("real-tray-panel-owner-bound", trayBackend.BindPanel(label, view) == nil)
			}
		},
		Destroyed: func(label string) {
			if value, ok := targets.LoadAndDelete(label); ok {
				target := value.(bridge.EventTarget)
				if current, err := host.CurrentTarget(target.ViewID); err == nil {
					target = current
				} else {
					target.Generation = 0
				}
				_ = host.Detach(target)
			}
		},
	})
	if err != nil {
		panic(err)
	}
	backend, err = bar.NewNative(bar.NativeOptions{Factory: factory, CheckPanelLease: func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, ok := targets.Load(bar.Label)
		if !ok {
			return bridge.ErrUnauthorized
		}
		_, err := host.CurrentTarget(value.(bridge.EventTarget).ViewID)
		return err
	}})
	if err != nil {
		panic(err)
	}
	trayBackend, err = tray.NewNative(tray.NativeOptions{Factory: factory, Events: shownEvents{}, Event: func(event tray.NativeEvent) {
		if event.Kind == "menu" {
			if err := trayService.Menu(context.Background(), event.MenuID); err != nil {
				report("actual-Ask-menu-error", false)
			}
		}
	}, CheckPanelLease: func(ctx context.Context) error {
		value, ok := targets.Load(tray.PopoverLabel)
		if !ok {
			return bridge.ErrUnauthorized
		}
		_, err := host.CurrentTarget(value.(bridge.EventTarget).ViewID)
		return err
	}})
	if err != nil {
		panic(err)
	}
	trayService = tray.New(trayBackend, tray.Actions{HideBar: func(ctx context.Context) error { return service.BarHide(ctx) }, Ask: func(ctx context.Context) error { return service.BarShow(ctx) }}, nil)
	service = bar.New(backend, barEvents{}, trayService.TrayPopoverHide)
	host, err = nativebridge.New(bridge.Services{Bar: service, Tray: trayService}, nil)
	if err != nil {
		panic(err)
	}

	assetFS, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err)
	}

	var finalizeOnce sync.Once
	finalize := func() {
		finalizeOnce.Do(func() {

			select {
			case <-done:
			default:
				report("native-bar-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=actual-bar-command-provider; full-feature-parity=UNPROVEN\n", failures.Load())

		})
	}
	// v3 quit hooks run on AppKit main. Keep the original provider/native drain
	// off-main while the loop is live, then acknowledge the actual primary close.
	var nativeApp *application.App
	var primaryWindow *application.WebviewWindow
	var releasePrimary func() bool
	nativeReady := make(chan struct{})
	var nativeReadyOnce sync.Once
	settleNativeReady := func() { nativeReadyOnce.Do(func() { close(nativeReady) }) }
	var quitOnce sync.Once
	var allowPhysicalClose, retired atomic.Bool
	var requestQuit func()
	requestQuit = func() {
		quitOnce.Do(func() {
			go func() {
				<-nativeReady
				if releasePrimary == nil {
					return
				} // No positive original native custody.
				// Native fixtures retain their original view pointers until their actual
				// completion callback. Early OS Quit fails, but must not retire those views.
				select {
				case <-done:
				default:
					report("wails-run", false)
					select {
					case <-done:
					case <-time.After(65 * time.Second):
						return
					}
				}
				cleanupFailed := false
				cleanupReport := func(label string, passed bool) {
					report(label, passed)
					if !passed {
						cleanupFailed = true
					}
				}

				service.Close()
				trayService.Close()
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				cleanupReport("native-bar-backend-shutdown", backend.Close(ctx) == nil)
				cleanupReport("native-tray-backend-shutdown", trayBackend.Close(ctx) == nil)
				cleanupReport("native-bar-factory-shutdown", factory.CloseBackend(ctx) == nil)
				cleanupReport("native-bar-host-shutdown", host.Close(ctx) == nil)

				// A failed drain retains the actual native owner; it cannot become a pass
				// by terminating AppKit with outstanding callbacks or provider owners.
				if cleanupFailed {
					return
				}
				// No callback means no positive original-view release capability. A typed
				// initialization error can still follow partial native construction: retain
				// that custody rather than treating a missing pointer as retirement proof.
				if releasePrimary == nil {
					return
				}
				allowPhysicalClose.Store(true)
				if releasePrimary != nil {
					primaryWindow.Close()
					until := time.Now().Add(3 * time.Second)
					released := false
					for !released && time.Now().Before(until) {
						application.InvokeSync(func() { released = releasePrimary() })
						if !released {
							time.Sleep(10 * time.Millisecond)
						}
					}
					if !released {
						report("wails-run", false)
						return
					}
				}
				retired.Store(true)
				// AppKit may terminate without returning Run: preserve the original result
				// and failure exit only AFTER every provider/view owner retired positively.
				finalize()
				nativeApp.Quit()
			}()
		})
	}
	nativeApp = application.New(application.Options{
		PostShutdown: func() {
			finalize()
			if failures.Load() != 0 {
				os.Exit(1)
			}
		},
		Name: "Otto", Assets: application.AssetOptions{Handler: http.FileServer(http.FS(assetFS))},
		Mac: application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		ShouldQuit: func() bool {
			if retired.Load() {
				return true
			}
			requestQuit()
			return false
		},
		ErrorHandler: func(frameworkErr error) {
			report("wails-run", false)
			var initialization *application.NativeInitializationError
			// A generic service/runtime error is not evidence that native-ready ended.
			// Only a typed pre-hook/post-callback failure can settle its setup barrier.
			if errors.As(frameworkErr, &initialization) {
				settleNativeReady()
			}
			requestQuit()
		},
	})
	primaryWindow = nativeApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: "Otto isolated native bar", URL: "wails://wails/", Width: 800, Height: 600,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			defer settleNativeReady()
			releasePrimary = view.ReleaseClosedPrimary

			native := nativebridge.NativeView{Window: view.Window, WebView: view.WebView}
			target, attachErr := host.Attach("main", "wails://wails", native)
			if attachErr == nil {
				targets.Store("main", target)
			}
			report("real-bar-primary-bridge-and-factory-bound", attachErr == nil && factory.BindPrimary(native) == nil)
			C.otto_bar_probe_start(view.Window, view.WebView)
			report("real-native-status-item-start", trayBackend.Start(context.Background()) == nil)
			report("real-hidden-tray-panel-created", trayBackend.EnsurePanel(context.Background()) == nil)
			report("real-hidden-bar-panel-created", backend.EnsurePanel(context.Background()) == nil)

			return nil
		}},
	})
	primaryWindow.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !allowPhysicalClose.Load() {
			event.Cancel()
			requestQuit()
		}
	})
	go func() {
		select {
		case <-done:
		case <-time.After(65 * time.Second):
			report("native-bar-watchdog", false)
		}
		requestQuit()
	}()
	err = nativeApp.Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		report("wails-run", false)
	}
	// A returned event loop is not proof of native/provider retirement. Preserve
	// actual custody if it disappeared before the positive shutdown barrier.
	if !retired.Load() {
		report("wails-run", false)
		for {
			time.Sleep(time.Second)
		}
	}
	finalize()
	if failures.Load() != 0 {
		os.Exit(1)
	}

}
