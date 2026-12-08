//go:build darwin && cgo && otto_native_adapter_probe

// Isolated executable assertion fixture for the real nativebridge package.
package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdint.h>
#include <stdlib.h>
void otto_adapter_probe_prepare(void *window, void *view);
void otto_adapter_probe_start(const char *remoteURL, const char *clientJS);
int otto_adapter_probe_handles(void *window,void *view,void *expectedWindow,void *expectedView);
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
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

//go:embed assets/*
var assets embed.FS

// Fixture-only observation decorator. It always rejects pane_state; there is
// no successful substitute pane provider and this does not count as parity.
type capturePane struct {
	bridge.PaneService
	mu      sync.Mutex
	callers map[string]bridge.Caller
	initial bridge.Caller
}

func (c *capturePane) PaneState(_ context.Context, caller bridge.Caller) (*bridge.PaneState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.callers[caller.Label()] = caller
	if caller.Label() == "w2" && c.initial.Label() == "" {
		c.initial = caller
	}
	return nil, bridge.ErrUnavailable
}

var capturedCaller = &capturePane{callers: map[string]bridge.Caller{}}
var fixture struct {
	mu        sync.Mutex
	host      *nativebridge.Host
	secondary uint64
	previous  bridge.EventTarget
	rejects   map[string]int
}
var failures atomic.Int32
var finished = make(chan struct{})
var finishOnce sync.Once

func report(name string, passed bool) {
	if passed {
		fmt.Println("PASS", name)
	} else {
		failures.Add(1)
		fmt.Println("FAIL", name)
	}
}

//export ottoAdapterProbeReport
func ottoAdapterProbeReport(name *C.char, passed C.int) {
	n := C.GoString(name)
	if n == "complete" {
		finishOnce.Do(func() { close(finished) })
		return
	}
	report(n, passed != 0)
}

//export ottoAdapterProbeAttach
func ottoAdapterProbeAttach(window, view unsafe.Pointer) C.uint64_t {
	fixture.mu.Lock()
	host := fixture.host
	fixture.mu.Unlock()
	target, err := host.Attach("w2", "otto://app", nativebridge.NativeView{Window: window, WebView: view})
	report("host-private-secondary-attach", err == nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "secondary attach:", err)
		return 0
	}
	fixture.mu.Lock()
	fixture.secondary = target.ViewID
	fixture.mu.Unlock()
	return C.uint64_t(target.ViewID)
}

//export ottoAdapterProbeEmit
func ottoAdapterProbeEmit() C.int {
	fixture.mu.Lock()
	host, id := fixture.host, fixture.secondary
	fixture.mu.Unlock()
	current, err := host.CurrentTarget(id)
	if err != nil {
		return 0
	}
	fixture.mu.Lock()
	fixture.previous = current
	fixture.mu.Unlock()
	if host.Events().Menu(context.Background(), "w2", "select-all") != nil {
		return 0
	}
	return 1
}

//export ottoAdapterProbeRemoteRevoked
func ottoAdapterProbeRemoteRevoked() C.int {
	fixture.mu.Lock()
	host, id, rejected := fixture.host, fixture.secondary, fixture.rejects["nonlocal-origin"]
	fixture.mu.Unlock()
	_, err := host.CurrentTarget(id)
	if errors.Is(err, bridge.ErrUnauthorized) && rejected > 0 {
		return 1
	}
	return 0
}

//export ottoAdapterProbeGeneration
func ottoAdapterProbeGeneration() C.int {
	fixture.mu.Lock()
	host, id, old := fixture.host, fixture.secondary, fixture.previous
	fixture.mu.Unlock()
	current, err := host.CurrentTarget(id)
	newDocument := err == nil && current.Generation != old.Generation
	stale := host.Deliver(context.Background(), old, "otto://menu", json.RawMessage(`"stale"`))
	report("stale-generation-event-rejected", errors.Is(stale, bridge.ErrUnauthorized))
	if newDocument {
		return 1
	}
	return 0
}

//export ottoAdapterProbeDenials
func ottoAdapterProbeDenials() C.int {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.rejects["subframe"] >= 2 {
		return 1
	}
	return 0
}

//export ottoAdapterProbeClose
func ottoAdapterProbeClose() C.int {
	fixture.mu.Lock()
	host := fixture.host
	fixture.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if host.Close(ctx) != nil {
		return 0
	}
	return 1
}

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	server := &http.Server{ReadHeaderTimeout: 2 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/remote" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, "<!doctype html><title>native adapter unprivileged fixture</title><script>window.remoteStatus='loaded'</script>")
	})}
	serverDone := make(chan struct{})
	go func() { defer close(serverDone); _ = server.Serve(listener) }()
	defer server.Close()
	remoteURL := "http://" + listener.Addr().String() + "/remote"
	registry := bridge.NewWindowRegistry()
	if err := registry.Replace([]string{"main", "w2"}); err != nil {
		panic(err)
	}
	fixture.rejects = map[string]int{}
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
			case <-finished:
			default:
				report("fixture-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=real-nativebridge-adapter; feature-parity=UNPROVEN\n", failures.Load())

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
				case <-finished:
				default:
					// A user quit before fixture completion still fails its original contract.
					failures.Add(1)
					select {
					case <-finished:
					case <-time.After(40 * time.Second):
						return
					}
				}
				cleanupFailed := false

				fixture.mu.Lock()
				host := fixture.host
				fixture.mu.Unlock()
				if host != nil {
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					if closeErr := host.Close(ctx); closeErr != nil {
						report("wails-run", false)
						cleanupFailed = true
					}
				}

				if closeErr := server.Close(); closeErr != nil {
					failures.Add(1)
					fmt.Fprintln(os.Stderr, closeErr)
					cleanupFailed = true
				}
				<-serverDone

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
		Name: "main", Title: "Otto native adapter isolated assertions", URL: "wails://wails/", Width: 680, Height: 480,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			releasePrimary = view.ReleaseClosedPrimary
			defer settleNativeReady()

			C.otto_adapter_probe_prepare(view.Window, view.WebView)
			host, createErr := nativebridge.New(bridge.Services{Windows: registry, Panes: capturedCaller}, func(event nativebridge.SecurityEvent) {
				fixture.mu.Lock()
				fixture.rejects[event.Reason]++
				fixture.mu.Unlock()
			})
			if createErr != nil {
				report("native-host-create", false)
				finishOnce.Do(func() { close(finished) })
				return nil
			}
			fixture.mu.Lock()
			fixture.host = host
			fixture.mu.Unlock()
			_, attachErr := host.Attach("main", "wails://wails", nativebridge.NativeView{Window: view.Window, WebView: view.WebView})
			report("wails-primary-native-channel-attach", attachErr == nil)
			if attachErr != nil {
				finishOnce.Do(func() { close(finished) })
				return nil
			}
			cURL, cClient := C.CString(remoteURL), C.CString(string(client))
			defer C.free(unsafe.Pointer(cURL))
			defer C.free(unsafe.Pointer(cClient))
			C.otto_adapter_probe_start(cURL, cClient)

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
			case <-finished:
			case <-time.After(40 * time.Second):
				report("adapter-fixture-watchdog", false)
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

//export ottoAdapterProbeMoved
func ottoAdapterProbeMoved(label *C.char) C.int {
	fixture.mu.Lock()
	host, id := fixture.host, fixture.secondary
	fixture.mu.Unlock()
	target, err := host.CurrentTarget(id)
	if err != nil {
		return 0
	}
	if host.Reparented(target, C.GoString(label)) != nil {
		return 0
	}
	return 1
}

//export ottoAdapterProbeCaller
func ottoAdapterProbeCaller(window, view unsafe.Pointer, mode C.int) C.int {
	fixture.mu.Lock()
	host := fixture.host
	fixture.mu.Unlock()
	capturedCaller.mu.Lock()
	caller := capturedCaller.callers["w2"]
	old := capturedCaller.initial
	capturedCaller.mu.Unlock()
	if mode == 3 {
		caller = old
	}
	ctx := context.Background()
	if mode == 1 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		cancel()
	}
	called := false
	err := host.WithNativeCaller(ctx, caller, func(actual nativebridge.NativeView) error {
		called = true
		if C.otto_adapter_probe_handles(actual.Window, actual.WebView, window, view) == 0 {
			return errors.New("native borrowed handles differ or callback is off main thread")
		}
		// Reentrant read proves no registry lock is retained across the callback.
		_, err := host.CurrentTarget(caller.NativeTarget().ViewID)
		return err
	})
	if mode == 1 {
		if !called && errors.Is(err, context.Canceled) {
			return 1
		}
		return 0
	}
	if mode == 2 || mode == 3 {
		if !called && errors.Is(err, bridge.ErrUnauthorized) {
			return 1
		}
		return 0
	}
	if called && err == nil {
		return 1
	}
	return 0
}
