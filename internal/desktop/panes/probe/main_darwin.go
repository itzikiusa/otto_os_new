//go:build darwin && cgo && otto_native_panes_probe

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_panes_probe_start(void *window,void *view);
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
	"os"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/panes"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed assets/*
var assets embed.FS
var failures atomic.Int32
var done = make(chan struct{})
var once sync.Once
var backend *panes.Backend
var adapter *nativebridge.Host

func report(name string, passed bool) {
	if passed {
		fmt.Println("PASS", name)
	} else {
		failures.Add(1)
		fmt.Println("FAIL", name)
	}
}

//export ottoPanesProbeReport
func ottoPanesProbeReport(name *C.char, passed C.int) {
	label := C.GoString(name)
	if label == "complete" {
		once.Do(func() { close(done) })
		return
	}
	report(label, passed != 0)
}
func main() {
	assetFS, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err)
	}
	backend, err = panes.NewNative(panes.NativeOptions{})
	if err != nil {
		panic(err)
	}
	service := panes.New(backend, nil)
	backend.BindService(service)
	adapter, err = nativebridge.New(bridge.Services{Panes: service}, nil)
	if err != nil {
		panic(err)
	}
	backend.BindBridge(adapter)
	service.SetEvents(adapter.Events())

	// v3 termination callbacks run on AppKit main. A single original owner
	// drains borrowers off-main before requesting the final process quit.
	var app *application.App
	var primary *application.WebviewWindow
	var quitting, quitReady, allowPrimaryClose atomic.Bool
	var shutdownOnce, setupOnce, resultOnce sync.Once
	setupDone := make(chan struct{})
	var releasePrimary func() bool // published before setupDone; never reconstructed
	settleSetup := func() { setupOnce.Do(func() { close(setupDone) }) }
	emitResult := func() {
		resultOnce.Do(func() {
			select {
			case <-done:
			default:
				report("fixture-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=actual-native-pane-provider; full-feature-parity=UNPROVEN\n", failures.Load())
		})
	}
	requestQuit := func() { go app.Quit() }
	app = application.New(application.Options{
		Name:   "Otto isolated real pane assertions",
		Assets: application.AssetOptions{Handler: application.AssetFileServerFS(assetFS)},
		Mac:    application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		ShouldQuit: func() bool {
			if quitReady.Load() {
				return true
			}
			quitting.Store(true)
			shutdownOnce.Do(func() {
				go func() {
					<-setupDone
					if releasePrimary == nil {
						report("native-primary-close-capability-missing", false)
						return
					}
					// The C fixture retains original view pointers until its real completion.
					// An early OS quit fails, but cannot release those still-live borrowers.
					select {
					case <-done:
					default:
						report("native-quit-before-fixture-completed", false)
						select {
						case <-done:
						case <-time.After(75 * time.Second):
							return
						}
					}
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					backendErr := backend.Close(ctx)
					hostErr := adapter.Close(ctx)
					drainErr := errors.Join(backendErr, hostErr)
					report("pane-native-owned-cleanup", drainErr == nil)
					if drainErr != nil {
						fmt.Fprintln(os.Stderr, drainErr)
						return
					} // retain unproved owners
					if releasePrimary != nil {
						allowPrimaryClose.Store(true)
						primary.Close()
						released := false
						until := time.Now().Add(3 * time.Second)
						for !released && time.Now().Before(until) && ctx.Err() == nil {
							application.InvokeSync(func() { released = releasePrimary() })
							if !released {
								time.Sleep(10 * time.Millisecond)
							}
						}
						report("native-primary-original-owner-retired", released)
						if !released {
							return
						}
					}

					emitResult() // NSTerminateNow need not return from app.Run.
					quitReady.Store(true)
					app.Quit()
				}()
			})
			return false
		},
		OnShutdown: func() {
			if !quitReady.Load() {
				report("native-shutdown-without-owned-drain", false)
			}
		},
		PostShutdown: func() {
			if failures.Load() != 0 {
				os.Exit(1)
			}
		},
		ErrorHandler: func(nativeErr error) {
			var initialization *application.NativeInitializationError
			report("wails-run", false)
			fmt.Fprintln(os.Stderr, nativeErr)
			if errors.As(nativeErr, &initialization) {
				settleSetup()
			}
			requestQuit()
		},
	})
	primary = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: "Otto isolated real pane assertions", URL: "wails://wails/", Width: 1000, Height: 760,
		InitialPosition: application.WindowCentered,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			defer settleSetup()
			releasePrimary = view.ReleaseClosedPrimary
			if releasePrimary == nil {
				return errors.New("native probe requires original close capability")
			}
			if quitting.Load() {
				return errors.New("native probe cancelled before attachment")
			}

			native := nativebridge.NativeView{Window: view.Window, WebView: view.WebView}
			_, attachErr := adapter.Attach("main", "wails://wails", native)
			report("real-wails-pane-host-bridge", attachErr == nil)
			bindErr := backend.BindHost("main", native)
			report("real-wails-pane-explicit-native-host", bindErr == nil)
			if attachErr != nil || bindErr != nil {
				once.Do(func() { close(done) })
				return errors.Join(attachErr, bindErr)
			}
			C.otto_panes_probe_start(view.Window, view.WebView)

			return nil
		}},
	})
	primary.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !allowPrimaryClose.Load() {
			event.Cancel()
			requestQuit()
		}
	})
	go func() {
		select {
		case <-done:
		case <-time.After(75 * time.Second):
			report("pane-fixture-watchdog", false)
		}
		backend.MarkQuitting()
		requestQuit()
	}()
	err = app.Run()
	if err != nil {
		report("wails-run", false)
		fmt.Fprintln(os.Stderr, err)
	}
	settleSetup()
	// A surprising return must never discard retained native borrowers or claim
	// success without the positive original-object retirement above.
	if !quitReady.Load() {
		report("native-run-returned-before-owned-drain", false)
		emitResult()
		select {}
	}
	emitResult()
	if failures.Load() != 0 {
		os.Exit(1)
	}
}

//export ottoPanesProbeMarkQuitting
func ottoPanesProbeMarkQuitting() { backend.MarkQuitting() }

//export ottoPanesProbeUnboundClose
func ottoPanesProbeUnboundClose() C.int {
	// Called synchronously on AppKit's main thread from native-ready, before
	// Wails Run/MainLoop. Closing a never-bound Go owner must not need that loop.
	fresh, err := panes.NewNative(panes.NativeOptions{})
	if err != nil {
		return 0
	}
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		done <- fresh.Close(ctx)
	}()
	select {
	case err := <-done:
		if err == nil {
			return 1
		}
		return 0
	case <-time.After(250 * time.Millisecond):
		return 0
	}
}

//export ottoPanesProbeFocused
func ottoPanesProbeFocused(expected *C.char) C.int {
	label, err := backend.FocusedWindow(context.Background())
	if err == nil && label == C.GoString(expected) {
		return 1
	}
	return 0
}
