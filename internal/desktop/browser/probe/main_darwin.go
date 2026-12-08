//go:build darwin && cgo && otto_native_browser_probe

// This executable owns its Wails windows, loopback pages and bridge fixture.
// It never substitutes an iframe for a remote WK child or opens installed state.
package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_browser_probe_start(void *window,void *view,const char *base);
void otto_browser_probe_created(const char *label,void *window,void *view);
void otto_browser_probe_observe(const char *name,void *window,void *view);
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
	"net/http/httptest"
	"os"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/browser"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

//go:embed assets/*
var assets embed.FS

type boundary struct{ host *nativebridge.Host }

func (b *boundary) WithNativeCaller(ctx context.Context, c bridge.Caller, fn func(nativebridge.NativeView) error) error {
	return b.host.WithNativeCaller(ctx, c, fn)
}
func (b *boundary) BrowserURL(ctx context.Context, owner, id, url string) error {
	return b.host.Events().BrowserURL(ctx, owner, id, url)
}
func (b *boundary) BrowserNewTab(ctx context.Context, owner, url string) error {
	return b.host.Events().BrowserNewTab(ctx, owner, url)
}

type capture struct {
	bridge.PaneService
	mu               sync.Mutex
	current, initial map[string]bridge.Caller
}

func (c *capture) PaneState(_ context.Context, caller bridge.Caller) (*bridge.PaneState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current[caller.Label()] = caller
	if _, ok := c.initial[caller.Label()]; !ok {
		c.initial[caller.Label()] = caller
	}
	return nil, bridge.ErrUnavailable
}
func (c *capture) caller(label string, initial bool) bridge.Caller {
	c.mu.Lock()
	defer c.mu.Unlock()
	if initial {
		return c.initial[label]
	}
	return c.current[label]
}

var captured = capture{current: map[string]bridge.Caller{}, initial: map[string]bridge.Caller{}}
var native = boundary{}
var backend *browser.Backend
var factory *windows.Factory
var targets sync.Map
var failures atomic.Int32
var done = make(chan struct{})
var once sync.Once

func report(name string, ok bool) {
	if ok {
		fmt.Println("PASS", name)
	} else {
		fmt.Println("FAIL", name)
		failures.Add(1)
	}
}

//export ottoBrowserProbeReport
func ottoBrowserProbeReport(name *C.char, ok C.int) {
	n := C.GoString(name)
	if n == "complete" {
		once.Do(func() { close(done) })
		return
	}
	report(n, ok != 0)
}

//export ottoBrowserProbeObserve
func ottoBrowserProbeObserve(label, id, name *C.char) C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := backend.WithNativeTab(ctx, captured.caller(C.GoString(label), false), C.GoString(id), func(view nativebridge.NativeView) error {
		C.otto_browser_probe_observe(name, view.Window, view.WebView)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "browser observation:", err)
		return 0
	}
	return 1
}

//export ottoBrowserProbeAction
func ottoBrowserProbeAction(op C.int) C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var err error
	switch op {
	case 0:
		err = factory.Create(ctx, windows.Frame{Label: "w2", X: 120, Y: 160, W: 900, H: 650})
	case 1:
		err = factory.Close(ctx, "w2")
	case 2:
		_, err = backend.Has(ctx, captured.caller("main", true), "a")
		if errors.Is(err, bridge.ErrUnauthorized) {
			return 1
		}
		return 0
	case 3:
		canceled, cancelNow := context.WithCancel(ctx)
		cancelNow()
		called := false
		err = backend.WithNativeTab(canceled, captured.caller("main", false), "a", func(nativebridge.NativeView) error { called = true; return nil })
		if err == context.Canceled && !called {
			return 1
		}
		return 0
	case 4:
		err = backend.Close(ctx)
	case 5:
		called := false
		err = backend.WithNativeTab(ctx, captured.caller("main", false), "a", func(nativebridge.NativeView) error { called = true; return nil })
		if err != nil && !called {
			return 1
		}
		return 0
	default:
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "native browser action:", op, err)
		return 0
	}
	return 1
}
func main() {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		http.SetCookie(w, &http.Cookie{Name: "otto_browser_private_fixture", Value: "persistent", Path: "/"})
		fmt.Fprintf(w, "<!doctype html><title>Owned remote %s</title><body>Real remote child page<script>window.remoteDocument=crypto.randomUUID();window.remoteLoaded=true;window.remotePath=location.pathname;</script>", r.URL.EscapedPath())
	}))
	defer remote.Close()
	var err error
	backend, err = browser.NewNative(browser.NativeOptions{Resolver: &native, Events: &native})
	if err != nil {
		panic(err)
	}
	native.host, err = nativebridge.New(bridge.Services{Browser: browser.New(backend), Panes: &captured}, nil)
	if err != nil {
		panic(err)
	}
	factory, err = windows.NewNative(windows.NativeOptions{Attach: func(label string, view nativebridge.NativeView) error {
		target, err := native.host.Attach(label, "wails://wails", view)
		if err == nil {
			targets.Store(label, target)
			// Ordinary Create calls Attach before navigation. Created is the
			// role-view notification and is not emitted by ordinary windows.
			name := C.CString(label)
			defer C.free(unsafe.Pointer(name))
			C.otto_browser_probe_created(name, view.Window, view.WebView)
		}
		return err
	}, Destroyed: func(label string) {
		if value, ok := targets.LoadAndDelete(label); ok {
			target := value.(bridge.EventTarget)
			if current, err := native.host.CurrentTarget(target.ViewID); err == nil {
				target = current
			}
			_ = native.host.Detach(target)
		}
	}})
	if err != nil {
		panic(err)
	}
	embedded, err := fs.Sub(assets, "assets")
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
			case <-done:
			default:
				report("browser-probe-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=actual-native-browser-provider; built-SPA/app-integration=UNPROVEN\n", failures.Load())
		})
	}
	requestQuit := func() { go app.Quit() }
	app = application.New(application.Options{
		Name:   "Otto owned real browser provider assertions",
		Assets: application.AssetOptions{Handler: application.AssetFileServerFS(embedded)},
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
						case <-time.After(65 * time.Second):
							return
						}
					}
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					backendErr := backend.Close(ctx)
					report("browser-backend-owned-cleanup", backendErr == nil)
					factoryErr := factory.CloseBackend(ctx)
					report("browser-native-factory-owned-cleanup", factoryErr == nil)
					hostErr := native.host.Close(ctx)
					report("browser-native-host-owned-cleanup", hostErr == nil)
					drainErr := errors.Join(backendErr, factoryErr, hostErr)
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
					remote.Close()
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
		Name: "main", Title: "Otto owned real browser provider assertions", URL: "wails://wails/", Width: 1100, Height: 760,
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

			handles := nativebridge.NativeView{Window: view.Window, WebView: view.WebView}
			target, attachErr := native.host.Attach("main", "wails://wails", handles)
			if attachErr == nil {
				targets.Store("main", target)
			}
			var bindErr error
			if attachErr == nil {
				bindErr = factory.BindPrimary(handles)
			}
			report("browser-primary-real-native-host-and-factory", attachErr == nil && bindErr == nil)
			if attachErr != nil || bindErr != nil {
				return errors.Join(attachErr, bindErr)
			}
			base := C.CString(remote.URL)
			defer C.free(unsafe.Pointer(base))
			C.otto_browser_probe_start(view.Window, view.WebView, base)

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
		case <-time.After(65 * time.Second):
			report("browser-owned-watchdog", false)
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
