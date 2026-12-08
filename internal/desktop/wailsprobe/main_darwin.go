//go:build darwin && cgo && otto_native_probe

// wailsprobe requires the reviewed pinned Wails native-ready patch. It is an
// opt-in capability experiment, never part of the production desktop target.
package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_wails_start(void *window, void *webview, const char *remoteURL);
*/
import "C"

import (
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
)

//go:embed assets/*
var assets embed.FS

var failures atomic.Int32
var nativeDone = make(chan struct{})
var nativeOnce sync.Once

//export ottoWailsReport
func ottoWailsReport(name *C.char, passed C.int) {
	n := C.GoString(name)
	if n == "native-complete" {
		nativeOnce.Do(func() { close(nativeDone) })
		return
	}
	if passed == 0 {
		failures.Add(1)
		fmt.Println("FAIL", n)
	} else {
		fmt.Println("PASS", n)
	}
}

type Probe struct {
	app      *application.App
	ready    chan struct{}
	ping     chan struct{}
	ack      chan struct{}
	pingOnce sync.Once
	ackOnce  sync.Once
}

// Ping must be invoked through the real Wails primary window binding.
func (p *Probe) Ping() string {
	select {
	case <-p.ready:
	case <-time.After(5 * time.Second):
		return "startup-timeout"
	}
	p.pingOnce.Do(func() {
		fmt.Println("PASS wails-primary-bound-method")
		close(p.ping)
	})
	p.app.Event.Emit("otto-probe:echo", "primary-owner")
	return "primary-owner"
}

// Ack proves a Wails runtime event was delivered to the primary document.
func (p *Probe) Ack(value string) {
	if value != "primary-owner" {
		return
	}
	p.ackOnce.Do(func() {
		fmt.Println("PASS wails-primary-runtime-event")
		close(p.ack)
	})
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
		fmt.Fprint(w, "<!doctype html><title>unprivileged-loopback-probe</title><p>Isolated remote origin</p>")
	})}
	serverDone := make(chan struct{})
	go func() { defer close(serverDone); _ = server.Serve(listener) }()
	defer server.Close()
	remoteURL := "http://" + listener.Addr().String() + "/remote"
	p := &Probe{ready: make(chan struct{}), ping: make(chan struct{}), ack: make(chan struct{})}
	assetFS, err := fs.Sub(assets, "assets")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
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

			// User-initiated early close must not produce a success result.
			for _, gate := range []<-chan struct{}{nativeDone, p.ping, p.ack} {
				select {
				case <-gate:
				default:
					failures.Add(1)
				}
			}
			fmt.Printf("RESULT failures=%d; scope=Wails-v3.0.0-integration-spike; feature-parity=UNPROVEN\n", failures.Load())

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
				case <-nativeDone:
				default:
					// A user quit before fixture completion still fails its original contract.
					failures.Add(1)
					select {
					case <-nativeDone:
					case <-time.After(30 * time.Second):
						return
					}
				}
				cleanupFailed := false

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
		Name: "Otto", Assets: application.AssetOptions{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" || r.URL.Path == "/index.html" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprint(w, `<!doctype html><html><head><meta charset="utf-8"><title>Otto Wails native probe</title></head><body><h1>Stable Wails native integration probe</h1><p>This temporary window closes after verification.</p><script type="module">import {Call,Events} from '/wails/runtime.js'; Events.On('otto-probe:echo', event => Call.ByName('main.Probe.Ack',event.data)); Call.ByName('main.Probe.Ping').then(value=>{document.body.dataset.binding=value;});</script></body></html>`)
				return
			}
			http.FileServer(http.FS(assetFS)).ServeHTTP(w, r)
		})},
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
		Services: []application.Service{application.NewService(p)},
	})
	primaryWindow = nativeApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: "Otto stable Wails native feasibility probe", URL: "wails://wails/", Width: 640, Height: 480,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			releasePrimary = view.ReleaseClosedPrimary
			defer settleNativeReady()

			url := C.CString(remoteURL)
			defer C.free(unsafe.Pointer(url))
			C.otto_wails_start(view.Window, view.WebView, url)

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

		p.app = nativeApp
		close(p.ready)
		go func() {
			deadline := time.NewTimer(30 * time.Second)
			defer deadline.Stop()
			for _, gate := range []<-chan struct{}{nativeDone, p.ping, p.ack} {
				select {
				case <-gate:
				case <-deadline.C:
					failures.Add(1)
					fmt.Println("FAIL wails-integration-watchdog")
					requestQuit()
					return
				}
			}
			requestQuit()
		}()

	}()
	err = nativeApp.Run()
	if err != nil {
		failures.Add(1)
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
