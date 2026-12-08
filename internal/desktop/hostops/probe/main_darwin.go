//go:build darwin && cgo && otto_hostops_probe

// This isolated executable tests actual hostops against fixture-owned native
// windows. It never opens URLs, sends notifications, or accesses app profiles.
package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_hostops_probe_start(const char *client);
*/
import "C"

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"io/fs"
	"net/http"
	"os"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/hostops"
	"otto/internal/desktop/nativebridge"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

//go:embed assets/*
var assets embed.FS

// Only the actual message handler can supply this caller; pane_state remains
// unavailable. This observer does not pretend to implement a pane operation.
type callerCapture struct {
	bridge.PaneService
	mu               sync.Mutex
	current, initial bridge.Caller
}

func (c *callerCapture) PaneState(_ context.Context, caller bridge.Caller) (*bridge.PaneState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = caller
	if c.initial.Label() == "" {
		c.initial = caller
	}
	return nil, bridge.ErrUnavailable
}

type boundary struct{ host *nativebridge.Host }

func (b *boundary) WithNativeCaller(ctx context.Context, c bridge.Caller, fn func(nativebridge.NativeView) error) error {
	return b.host.WithNativeCaller(ctx, c, fn)
}
func (b *boundary) Deliver(ctx context.Context, t bridge.EventTarget, n string, p json.RawMessage) error {
	return b.host.Deliver(ctx, t, n, p)
}

var captured callerCapture
var native = &boundary{}
var service *hostops.Service
var failures atomic.Int32
var done = make(chan struct{})
var once sync.Once

func report(name string, ok bool) {
	if ok {
		fmt.Println("PASS", name)
	} else {
		failures.Add(1)
		fmt.Println("FAIL", name)
	}
}

//export ottoHostopsProbeReport
func ottoHostopsProbeReport(name *C.char, ok C.int) {
	n := C.GoString(name)
	if n == "complete" {
		once.Do(func() { close(done) })
		return
	}
	report(n, ok != 0)
}

//export ottoHostopsProbeAttach
func ottoHostopsProbeAttach(window, view unsafe.Pointer) C.int {
	_, err := native.host.Attach("w2", "otto://app", nativebridge.NativeView{Window: window, WebView: view})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 0
	}
	return 1
}

//export ottoHostopsProbeOperation
func ottoHostopsProbeOperation(op C.int) C.int {
	captured.mu.Lock()
	caller, old := captured.current, captured.initial
	captured.mu.Unlock()
	var err error
	switch op {
	case 0:
		err = service.WebviewSetZoom(context.Background(), caller, 1.5)
	case 1:
		err = service.WindowToggleMaximize(context.Background(), caller)
	case 2:
		err = service.WindowCloseGuard(context.Background(), caller, true)
	case 3:
		err = service.WindowClose(context.Background(), caller)
	case 4:
		if caller.NativeTarget() == old.NativeTarget() {
			return 0
		}
		err = service.WebviewSetZoom(context.Background(), old, 2.5)
		if errors.Is(err, bridge.ErrUnauthorized) {
			return 1
		}
		return 0
	case 5:
		err = service.WindowCloseGuard(context.Background(), caller, false)
	default:
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "native fixture operation:", op, err)
		return 0
	}
	return 1
}

func main() {
	registry := bridge.NewWindowRegistry()
	if err := registry.Replace([]string{"w2"}); err != nil {
		panic(err)
	}
	backend, err := hostops.NewNativeBackend(native)
	if err != nil {
		panic(err)
	}
	service = hostops.New(backend, native, func(err error) { fmt.Fprintln(os.Stderr, "hostops diagnostic:", err) })
	assetFS, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err)
	}
	client, err := assets.ReadFile("assets/client.js")
	if err != nil {
		panic(err)
	}

	// Keep cleanup off AppKit main while the native loop is live. The actual
	// primary close capability is captured before any fallible fixture attach.
	var nativeApp *application.App
	var primaryWindow *application.WebviewWindow
	var releasePrimary func() bool
	nativeReady := make(chan struct{})
	var nativeReadyOnce, quitOnce, resultOnce sync.Once
	settleNativeReady := func() { nativeReadyOnce.Do(func() { close(nativeReady) }) }
	var allowPhysicalClose, retired, initializationFailed atomic.Bool
	finalize := func() {
		resultOnce.Do(func() {

			select {
			case <-done:
			default:
				report("fixture-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=actual-hostops-fixture-only; app-parity=UNPROVEN\n", failures.Load())

		})
	}
	var requestQuit func()
	requestQuit = func() {
		quitOnce.Do(func() {
			go func() {
				<-nativeReady
				if initializationFailed.Load() || releasePrimary == nil {
					return
				} // No inferred retirement of a partially created native view.
				select {
				case <-done:
				default:
					// A user quit before fixture completion still fails its original contract.
					failures.Add(1)
					select {
					case <-done:
					case <-time.After(35 * time.Second):
						return
					}
				}
				cleanupFailed := false

				if native.host != nil {
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					if closeErr := native.host.Close(ctx); closeErr != nil {
						report("wails-run", false)
						cleanupFailed = true
					}
				}

				if cleanupFailed {
					return
				} // Retain native ownership after an unproved drain.
				allowPhysicalClose.Store(true)
				if releasePrimary != nil {
					primaryWindow.Close()
					deadline := time.Now().Add(3 * time.Second)
					released := false
					for !released && time.Now().Before(deadline) {
						application.InvokeSync(func() { released = releasePrimary() })
						if !released {
							time.Sleep(10 * time.Millisecond)
						}
					}
					if !released {
						failures.Add(1)
						fmt.Fprintln(os.Stderr, "native primary retirement unproved")
						return
					}
				}
				retired.Store(true)
				finalize()
				nativeApp.Quit()
			}()
		})
	}
	nativeApp = application.New(application.Options{
		Name: "Otto", Assets: application.AssetOptions{Handler: http.FileServer(http.FS(assetFS))},
		Mac: application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		ShouldQuit: func() bool {
			if retired.Load() {
				return true
			}
			requestQuit()
			return false
		},
		PostShutdown: func() {
			if failures.Load() != 0 {
				os.Exit(1)
			}
		},
		ErrorHandler: func(runErr error) {
			failures.Add(1)
			fmt.Fprintln(os.Stderr, runErr)
			var nativeErr *application.NativeInitializationError
			if errors.As(runErr, &nativeErr) {
				initializationFailed.Store(true)
				settleNativeReady()
			}
			requestQuit()
		},
	})
	primaryWindow = nativeApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: "Otto isolated host operations assertions", URL: "wails://wails/", Width: 480, Height: 320,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			releasePrimary = view.ReleaseClosedPrimary
			defer settleNativeReady()

			host, createErr := nativebridge.New(bridge.Services{Windows: registry, Panes: &captured, Builtins: service}, nil)
			if createErr != nil {
				report("native-host-create", false)
				once.Do(func() { close(done) })
				return nil
			}
			native.host = host
			script := C.CString(string(client))
			defer C.free(unsafe.Pointer(script))
			C.otto_hostops_probe_start(script)

			return nil
		}},
	})
	primaryWindow.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !allowPhysicalClose.Load() {
			event.Cancel()
			requestQuit()
		}
	})
	func() {

		go func() {
			select {
			case <-done:
			case <-time.After(35 * time.Second):
				report("hostops-watchdog", false)
			}
			requestQuit()
		}()

	}()
	err = nativeApp.Run()
	if err != nil {
		report("wails-run", false)
		fmt.Fprintln(os.Stderr, err)
	}
	if !retired.Load() {
		// Run returned without a positive native retirement. Keep the original
		// capability alive rather than dropping it through process exit.
		select {}
	}
	finalize()
	if failures.Load() != 0 {
		os.Exit(1)
	}
}
