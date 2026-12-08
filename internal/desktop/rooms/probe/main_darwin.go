//go:build darwin && cgo && otto_native_rooms_probe

// Isolated real-room-provider fixture. It does not load the product SPA or
// substitute a daemon, supervisor, or successful unrelated command provider.
package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_rooms_probe_start(void *window,void *view,const char *origin);
void otto_rooms_probe_created(const char *label,void *window,void *view);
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
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/rooms"
	"otto/internal/desktop/windows"
)

//go:embed assets/*
var assets embed.FS

type resolver struct{ host *nativebridge.Host }

func (r *resolver) WithNativeCaller(ctx context.Context, caller bridge.Caller, fn func(nativebridge.NativeView) error) error {
	if r.host == nil {
		return bridge.ErrUnavailable
	}
	return r.host.WithNativeCaller(ctx, caller, fn)
}

var host *nativebridge.Host
var factory *windows.Factory
var service *rooms.Service
var targets sync.Map
var failures atomic.Int32
var finished = make(chan struct{})
var finishOnce sync.Once

func report(name string, passed bool) {
	if passed {
		fmt.Println("PASS", name)
	} else {
		fmt.Println("FAIL", name)
		failures.Add(1)
	}
}

//export ottoRoomsProbeReport
func ottoRoomsProbeReport(name *C.char, passed C.int) {
	if C.GoString(name) == "complete" {
		finishOnce.Do(func() { close(finished) })
		return
	}
	report(C.GoString(name), passed != 0)
}

//export ottoRoomsProbeClose
func ottoRoomsProbeClose(label *C.char) C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if factory.Close(ctx, C.GoString(label)) != nil {
		return 0
	}
	return 1
}

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	origin := "http://" + listener.Addr().String()
	server := &http.Server{ReadHeaderTimeout: 2 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<!doctype html><title>Remote invitation</title><body>Unprivileged room fixture</body>")
	})}
	serverDone := make(chan struct{})
	go func() { defer close(serverDone); _ = server.Serve(listener) }()
	defer server.Close()
	boundary := &resolver{}
	factory, err = windows.NewNative(windows.NativeOptions{
		Attach: func(label string, view nativebridge.NativeView) error {
			target, err := host.Attach(label, "wails://wails", view)
			if err == nil {
				targets.Store(label, target)
			}
			return err
		},
		Created: func(label string, _ windows.ViewRole, view nativebridge.NativeView) {
			name := C.CString(label)
			defer C.free(unsafe.Pointer(name))
			C.otto_rooms_probe_created(name, view.Window, view.WebView)
		},
		Destroyed: func(label string) {
			service.Destroyed(label)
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
	backend, err := rooms.NewNative(factory, boundary)
	if err != nil {
		panic(err)
	}
	service = rooms.New(backend)
	host, err = nativebridge.New(bridge.Services{Rooms: service}, nil)
	if err != nil {
		panic(err)
	}
	boundary.host = host
	assetFS, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err)
	}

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
			case <-finished:
			default:
				report("room-provider-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=actual-room-command-provider; full-feature-parity=UNPROVEN\n", failures.Load())
		})
	}
	requestQuit := func() { go app.Quit() }
	app = application.New(application.Options{
		Name:   "Otto isolated room providers",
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
					case <-finished:
					default:
						report("native-quit-before-fixture-completed", false)
						select {
						case <-finished:
						case <-time.After(65 * time.Second):
							return
						}
					}
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					service.Close()
					factoryErr := factory.CloseBackend(ctx)
					report("room-provider-native-shutdown", factoryErr == nil)
					hostErr := host.Close(ctx)
					report("room-provider-bridge-shutdown", hostErr == nil)
					drainErr := errors.Join(factoryErr, hostErr)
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
					_ = server.Close()
					select {
					case <-serverDone:
					case <-ctx.Done():
						report("room-http-owned-cleanup", false)
						return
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
		Name: "main", Title: "Otto isolated room providers", URL: "wails://wails/", Width: 900, Height: 650,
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
			target, attachErr := host.Attach("main", "wails://wails", native)
			if attachErr == nil {
				targets.Store("main", target)
			}
			bindErr := factory.BindPrimary(native)
			report("real-room-provider-primary-bound", attachErr == nil && bindErr == nil)
			if attachErr != nil || bindErr != nil {
				finishOnce.Do(func() { close(finished) })
				return errors.Join(attachErr, bindErr)
			}
			value := C.CString(origin)
			defer C.free(unsafe.Pointer(value))
			C.otto_rooms_probe_start(view.Window, view.WebView, value)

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
		case <-finished:
		case <-time.After(65 * time.Second):
			report("room-provider-watchdog", false)
		}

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
