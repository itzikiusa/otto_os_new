//go:build darwin && cgo && otto_native_roles_probe

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_windows_roles_probe_start(void *window,void *view);
void otto_windows_roles_probe_created(const char *label,const char *role,void *window,void *view);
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
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

//go:embed assets/*
var assets embed.FS
var factory *windows.Factory
var host *nativebridge.Host
var targets sync.Map
var failures atomic.Int32
var downloadRequests atomic.Int32
var downloadMode atomic.Bool
var done = make(chan struct{})
var once sync.Once
var remoteURL string

func report(name string, passed bool) {
	if passed {
		fmt.Println("PASS", name)
	} else {
		fmt.Println("FAIL", name)
		failures.Add(1)
	}
}

//export ottoWindowsRolesProbeReport
func ottoWindowsRolesProbeReport(name *C.char, passed C.int) {
	label := C.GoString(name)
	if label == "complete" {
		once.Do(func() { close(done) })
		return
	}
	report(label, passed != 0)
}

//export ottoWindowsRolesProbeCreate
func ottoWindowsRolesProbeCreate() C.int {
	for _, item := range []struct {
		role       windows.ViewRole
		label, url string
	}{
		{windows.RolePopout, "popout-1", "wails://wails/index.html?popout=1#/home"},
		{windows.RoleHostedRoom, "host-room-1", "wails://wails/index.html#/room-host/room_1"},
		{windows.RoleInvitation, "room-1", remoteURL},
		{windows.RoleTray, "otto-tray", "wails://wails/index.html#/tray"},
	} {
		spec, err := windows.NewViewSpec(item.role, item.label, item.url, "Owned role fixture")
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err = factory.CreateView(ctx, spec)
			cancel()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "native role creation:", err)
			return 0
		}
	}
	return 1
}

//export ottoWindowsRolesProbeAction
func ottoWindowsRolesProbeAction(operation, label, destination *C.char) C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var err error
	switch C.GoString(operation) {
	case "navigate":
		err = factory.Navigate(ctx, C.GoString(label), C.GoString(destination))
	case "close":
		err = factory.Close(ctx, C.GoString(label))
	default:
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "native role action:", err)
		return 0
	}
	return 1
}

//export ottoWindowsRolesProbeInventory
func ottoWindowsRolesProbeInventory() C.int {
	live, err := factory.Windows(context.Background())
	if err != nil || len(live) != 5 {
		return 0
	}
	found := map[string]bool{}
	for _, view := range live {
		found[view.Label] = true
	}
	for _, label := range []string{"main", "popout-1", "host-room-1", "room-1", "otto-tray"} {
		if !found[label] {
			return 0
		}
	}
	if !windows.KeepsAlive("host-room-1") || !windows.KeepsAlive("popout-1") || windows.KeepsAlive("room-1") || windows.KeepsAlive("otto-tray") || windows.IsRegistry("popout-1") {
		return 0
	}
	if _, ok := targets.Load("room-1"); ok {
		return 0
	}
	return 1
}

//export ottoWindowsRolesProbeDownloadMode
func ottoWindowsRolesProbeDownloadMode() { downloadMode.Store(true) }

//export ottoWindowsRolesProbeDownloadRequests
func ottoWindowsRolesProbeDownloadRequests() C.int { return C.int(downloadRequests.Load()) }

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	remoteURL = "http://" + listener.Addr().String() + "/#/room/room_1/0123456789abcdef"
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if downloadMode.Load() || r.Header.Get("X-Otto-Probe-Download") == "true" {
			downloadRequests.Add(1)
			w.Header().Set("Content-Disposition", "attachment; filename=fixture.txt")
		}
		fmt.Fprint(w, "<!doctype html><title>Unprivileged room</title><body>remote owned room</body>")
	})}
	go server.Serve(listener)
	defer server.Close()
	assetFS, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err)
	}
	host, err = nativebridge.New(bridge.Services{}, nil)
	if err != nil {
		panic(err)
	}
	factory, err = windows.NewNative(windows.NativeOptions{Attach: func(label string, view nativebridge.NativeView) error {
		target, err := host.Attach(label, "wails://wails", view)
		if err == nil {
			targets.Store(label, target)
		}
		return err
	}, Created: func(label string, role windows.ViewRole, view nativebridge.NativeView) {
		name, kind := C.CString(label), C.CString(string(role))
		defer C.free(unsafe.Pointer(name))
		defer C.free(unsafe.Pointer(kind))
		C.otto_windows_roles_probe_created(name, kind, view.Window, view.WebView)
	}, Destroyed: func(label string) {
		if value, ok := targets.LoadAndDelete(label); ok {
			target := value.(bridge.EventTarget)
			current, err := host.CurrentTarget(target.ViewID)
			if err != nil {
				current = bridge.EventTarget{ViewID: target.ViewID}
			}
			_ = host.Detach(current)
		}
	}})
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
				report("native-role-fixture-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=actual-native-role-factory; full-feature-parity=UNPROVEN\n", failures.Load())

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
					case <-time.After(60 * time.Second):
						return
					}
				}
				cleanupFailed := false

				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if err := factory.CloseBackend(ctx); err != nil {
					report("role-factory-shutdown", false)
					cleanupFailed = true
				}
				if err := host.Close(ctx); err != nil {
					report("role-bridge-shutdown", false)
					cleanupFailed = true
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
		Name: "main", Title: "Otto isolated native roles", URL: "wails://wails/", Width: 1000, Height: 760,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			releasePrimary = view.ReleaseClosedPrimary
			defer settleNativeReady()

			native := nativebridge.NativeView{Window: view.Window, WebView: view.WebView}
			target, attachErr := host.Attach("main", "wails://wails", native)
			if attachErr == nil {
				targets.Store("main", target)
			}
			bindErr := factory.BindPrimary(native)
			report("actual-wails-role-primary-bound", attachErr == nil && bindErr == nil)
			if attachErr != nil || bindErr != nil {
				once.Do(func() { close(done) })
				return nil
			}
			C.otto_windows_roles_probe_start(view.Window, view.WebView)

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
			case <-time.After(60 * time.Second):
				report("native-roles-watchdog", false)
			}
			requestQuit()
		}()

	}()
	err = nativeApp.Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		report("wails-run", false)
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
