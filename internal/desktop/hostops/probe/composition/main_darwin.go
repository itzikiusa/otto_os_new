//go:build darwin && cgo && otto_hostops_composition_probe

// Isolated regression fixture for composition of the actual native providers.
package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_composition_start(const char *client);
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
	"otto/internal/desktop/panes"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

//go:embed assets/*
var assets embed.FS

type observer struct {
	bridge.PaneService
	mu      sync.Mutex
	callers map[string]bridge.Caller
}

func (o *observer) PaneState(_ context.Context, c bridge.Caller) (*bridge.PaneState, error) {
	o.mu.Lock()
	o.callers[c.Label()] = c
	o.mu.Unlock()
	return nil, bridge.ErrUnavailable
}
func (o *observer) caller(stage int) bridge.Caller {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.callers[label(stage)]
}
func label(stage int) string { return fmt.Sprintf("w%d", stage+3) }

type boundary struct{ host *nativebridge.Host }

func (b *boundary) WithNativeCaller(ctx context.Context, c bridge.Caller, fn func(nativebridge.NativeView) error) error {
	return b.host.WithNativeCaller(ctx, c, fn)
}
func (b *boundary) Deliver(ctx context.Context, t bridge.EventTarget, n string, p json.RawMessage) error {
	return b.host.Deliver(ctx, t, n, p)
}

type providers struct {
	backend *panes.Backend
	service *panes.Service
}

var capture = observer{callers: map[string]bridge.Caller{}}
var native = boundary{}
var builtins *hostops.Service
var states sync.Map
var results sync.Map
var failures atomic.Int32
var done = make(chan struct{})
var once sync.Once

func report(n string, ok bool) {
	if ok {
		fmt.Println("PASS", n)
	} else {
		failures.Add(1)
		fmt.Println("FAIL", n)
	}
}

//export ottoCompositionReport
func ottoCompositionReport(n *C.char, ok C.int) {
	name := C.GoString(n)
	if name == "complete" {
		once.Do(func() { close(done) })
		return
	}
	report(name, ok != 0)
}

//export ottoCompositionAttach
func ottoCompositionAttach(stage C.int, window, view unsafe.Pointer) C.int {
	_, err := native.host.Attach(label(int(stage)), "otto://app", nativebridge.NativeView{Window: window, WebView: view})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 0
	}
	return 1
}

//export ottoCompositionBindPanes
func ottoCompositionBindPanes(stage C.int, window, view unsafe.Pointer) C.int {
	backend, err := panes.NewNative(panes.NativeOptions{Origin: "otto://app"})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 0
	}
	service := panes.New(backend, native.host.Events())
	backend.BindBridge(native.host)
	backend.BindService(service)
	if err = backend.BindHost(label(int(stage)), nativebridge.NativeView{Window: window, WebView: view}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 0
	}
	states.Store(int(stage), &providers{backend, service})
	return 1
}

//export ottoCompositionQueue
func ottoCompositionQueue(stage, operation C.int) {
	key := int(stage)*100 + int(operation)
	results.Store(key, 0)
	// Service action gates must never be awaited on AppKit's event thread.
	go func() {
		c := capture.caller(int(stage))
		ctx := context.Background()
		var err error
		value, _ := states.Load(int(stage))
		var p *providers
		if value != nil {
			p = value.(*providers)
		}
		switch operation {
		case 1:
			err = builtins.WindowCloseGuard(ctx, c, true)
		case 2:
			if p == nil {
				err = bridge.ErrUnavailable
			} else {
				err = p.backend.Close(ctx)
			}
		case 3:
			err = builtins.WindowCloseGuard(ctx, c, false)
		case 4:
			if p == nil {
				err = bridge.ErrUnavailable
			} else {
				_, err = p.service.PaneOpen(ctx, c, bridge.PaneOpenArgs{Route: "agents", Bounds: bridge.Bounds{X: 10, Y: 30, Width: 300, Height: 220}})
			}
		case 5:
			if p == nil {
				err = bridge.ErrUnavailable
			} else {
				_, err = p.service.PaneDetach(ctx, c, bridge.Side)
			}
		case 6:
			if p == nil {
				err = bridge.ErrUnavailable
			} else {
				p.backend.MarkQuitting()
			}
		case 7:
			if p == nil {
				err = bridge.ErrUnavailable
			} else {
				var state *bridge.PaneState
				state, err = p.service.PaneState(ctx, c)
				_, saved := p.service.OriginalFrame(label(int(stage)))
				if err == nil && (state == nil || state.Mode != bridge.Side || !saved) {
					err = fmt.Errorf("quitting close returned pane or discarded source original frame")
				}
			}
		default:
			err = fmt.Errorf("unknown fixture operation")
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "composition stage=%d operation=%d: %v\n", stage, operation, err)
			results.Store(key, -1)
		} else {
			results.Store(key, 1)
		}
	}()
}

//export ottoCompositionResult
func ottoCompositionResult(stage, operation C.int) C.int {
	value, ok := results.Load(int(stage)*100 + int(operation))
	if !ok {
		return 0
	}
	return C.int(value.(int))
}
func main() {
	registry := bridge.NewWindowRegistry()
	if err := registry.Replace([]string{"w3", "w4", "w5"}); err != nil {
		panic(err)
	}
	backend, err := hostops.NewNativeBackend(&native)
	if err != nil {
		panic(err)
	}
	builtins = hostops.New(backend, &native, func(err error) { fmt.Fprintln(os.Stderr, "native diagnostic:", err) })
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
				report("composition-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=native-provider-composition; app-parity=UNPROVEN\n", failures.Load())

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
					case <-time.After(55 * time.Second):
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
		Name: "main", Title: "Otto isolated native provider composition", URL: "wails://wails/", Width: 480, Height: 320,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			releasePrimary = view.ReleaseClosedPrimary
			defer settleNativeReady()

			host, err := nativebridge.New(bridge.Services{Windows: registry, Panes: &capture, Builtins: builtins}, nil)
			if err != nil {
				report("native-host-create", false)
				once.Do(func() { close(done) })
				return nil
			}
			native.host = host
			script := C.CString(string(client))
			defer C.free(unsafe.Pointer(script))
			C.otto_composition_start(script)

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
			case <-time.After(55 * time.Second):
				report("composition-watchdog", false)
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
