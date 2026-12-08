//go:build darwin && cgo && otto_native_snip_probe

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_snip_probe_start(void *window,void *view);
void otto_snip_probe_created(const char *label,void *window,void *view);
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
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/snip"
	"otto/internal/desktop/windows"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

//go:embed assets/*
var assets embed.FS
var factory *windows.Factory
var controller *windows.Controller
var host *nativebridge.Host
var service *snip.Service
var statePath string
var targets sync.Map
var failures atomic.Int32
var done = make(chan struct{})
var finishOnce sync.Once

func report(name string, passed bool) {
	if passed {
		fmt.Println("PASS", name)
	} else {
		fmt.Println("FAIL", name)
		failures.Add(1)
	}
}

//export ottoSnipProbeReport
func ottoSnipProbeReport(name *C.char, passed C.int) {
	if C.GoString(name) == "complete" {
		finishOnce.Do(func() { close(done) })
		return
	}
	report(C.GoString(name), passed != 0)
}

//export ottoSnipProbeSnapshot
func ottoSnipProbeSnapshot() *C.char {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	live, err := factory.Windows(ctx)
	labels := []string{}
	targets.Range(func(k, v any) bool { labels = append(labels, k.(string)); return true })
	sort.Strings(labels)
	value := struct {
		Registry windows.Registry
		Live     []windows.Window
		Targets  []string
		Error    string
	}{Registry: windows.Load(statePath), Live: live, Targets: labels}
	if err != nil {
		value.Error = err.Error()
	}
	raw, _ := json.Marshal(value)
	return C.CString(string(raw))
}

//export ottoSnipProbeAction
func ottoSnipProbeAction(action C.int) C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var err error
	switch action {
	case 0:
		_, err = controller.NewWindow(ctx)
	case 1:
		err = factory.RequestClose(ctx, "w2")
	case 2:
		err = factory.RequestClose(ctx, "w4")
	default:
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "actual snip operation:", err)
		return 0
	}
	return 1
}
func main() {
	dir, err := os.MkdirTemp("", "otto-native-snip-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	statePath = filepath.Join(dir, "windows.json")
	factory, err = windows.NewNative(windows.NativeOptions{Attach: func(label string, view nativebridge.NativeView) error {
		target, err := host.Attach(label, "wails://wails", view)
		if err != nil {
			return err
		}
		targets.Store(label, target)
		name := C.CString(label)
		defer C.free(unsafe.Pointer(name))
		C.otto_snip_probe_created(name, view.Window, view.WebView)
		return nil
	}, Destroyed: func(label string) {
		if value, ok := targets.LoadAndDelete(label); ok {
			target := value.(bridge.EventTarget)
			if current, err := host.CurrentTarget(target.ViewID); err == nil {
				target = current
			} else {
				target.Generation = 0
			}
			_ = host.Detach(target)
		}
	}, Event: func(label string, kind windows.EventKind) {
		if kind == windows.EventCloseRequested {
			go func() {
				if err := controller.CloseRequested(context.Background(), label); err != nil {
					fmt.Fprintln(os.Stderr, "native snip close:", err)
					report("native-snip-close", false)
				}
			}()
		}
	}, Quit: func(context.Context) error { finishOnce.Do(func() { close(done) }); return nil }})
	if err != nil {
		panic(err)
	}
	controller = windows.New(statePath, factory, nil, nil)
	service = snip.New(nil, controller)
	host, err = nativebridge.New(bridge.Services{Snip: service, Windows: controller}, nil)
	if err != nil {
		panic(err)
	}
	embedded, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err)
	}

	var finalizeOnce sync.Once
	finalize := func() {
		finalizeOnce.Do(func() {

			select {
			case <-done:
			default:
				report("native-snip-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=actual-native-snip-window-provider; app-SPA-editor-content=UNPROVEN; global-key-recognition=UNPROVEN\n", failures.Load())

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
				controller.Stop()
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				cleanupReport("native-snip-source-quit-frame-prepared", controller.PrepareQuit(ctx) == nil)
				cleanupReport("native-snip-factory-owned-cleanup", factory.CloseBackend(ctx) == nil)
				cleanupReport("native-snip-host-owned-cleanup", host.Close(ctx) == nil)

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
		Name: "Otto", Assets: application.AssetOptions{Handler: http.FileServer(http.FS(embedded))},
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
		Name: "main", Title: "Otto owned native snip window", URL: "wails://wails/", Width: 1280, Height: 800,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			defer settleNativeReady()
			releasePrimary = view.ReleaseClosedPrimary

			native := nativebridge.NativeView{Window: view.Window, WebView: view.WebView}
			target, attachErr := host.Attach("main", "wails://wails", native)
			if attachErr == nil {
				targets.Store("main", target)
			}
			report("snip-primary-real-native-bridge-and-factory", attachErr == nil && factory.BindPrimary(native) == nil)
			report("snip-primary-source-registry-restored", controller.Restore(context.Background()) == nil)
			C.otto_snip_probe_start(view.Window, view.WebView)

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
			report("native-snip-owned-watchdog", false)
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
