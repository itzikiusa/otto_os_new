//go:build darwin && cgo && otto_native_popouts_probe

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void otto_popouts_probe_start(void *window,void *view);
void otto_popouts_probe_created(const char *label,void *window,void *view);
int otto_popouts_probe_show_panels(void);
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
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/popouts"
	"otto/internal/desktop/windows"
)

//go:embed assets/*
var assets embed.FS
var factory *windows.Factory
var host *nativebridge.Host
var service *popouts.Service
var targets sync.Map
var failures atomic.Int32
var done = make(chan struct{})
var once sync.Once
var storePath string
var savedFrame windows.Frame

func report(name string, passed bool) {
	if passed {
		fmt.Println("PASS", name)
	} else {
		fmt.Println("FAIL", name)
		failures.Add(1)
	}
}

//export ottoPopoutsProbeReport
func ottoPopoutsProbeReport(name *C.char, passed C.int) {
	if C.GoString(name) == "complete" {
		once.Do(func() { close(done) })
		return
	}
	report(C.GoString(name), passed != 0)
}

//export ottoPopoutsProbePanels
func ottoPopoutsProbePanels() C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, item := range []struct {
		role         windows.ViewRole
		label, route string
	}{{windows.RoleTray, "otto-tray", "tray"}, {windows.RoleBar, "otto-bar", "bar"}} {
		spec, err := windows.NewViewSpec(item.role, item.label, "wails://wails/index.html#/"+item.route, "Native fixture panel")
		if err != nil || factory.CreateView(ctx, spec) != nil {
			return 0
		}
	}
	return C.otto_popouts_probe_show_panels()
}

//export ottoPopoutsProbeNonminiFocusHide
func ottoPopoutsProbeNonminiFocusHide() C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if factory.Focus(ctx, "popout-2") != nil {
		return 0
	}
	return boolInt(factory.Hide(ctx, "popout-2") == nil)
}

//export ottoPopoutsProbeFrameAndClose
func ottoPopoutsProbeFrameAndClose() C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	frame := windows.Frame{Label: "popout-1", X: 96, Y: 120, W: 900, H: 700}
	if err := factory.Apply(ctx, frame); err != nil {
		return 0
	}
	live, err := factory.Windows(ctx)
	if err != nil {
		return 0
	}
	for _, view := range live {
		if view.Label == "popout-1" {
			savedFrame = view.Frame
		}
	}
	if savedFrame.Label == "" {
		return 0
	}
	service.CloseRequested(ctx, "popout-1")
	return boolInt(factory.Close(ctx, "popout-1") == nil)
}

func boolInt(passed bool) C.int {
	if passed {
		return 1
	}
	return 0
}

//export ottoPopoutsProbeRemembered
func ottoPopoutsProbeRemembered() C.int {
	data, err := os.ReadFile(storePath)
	if err != nil {
		return 0
	}
	var store struct {
		Frames map[string]windows.Frame `json:"frames"`
		Order  []string                 `json:"order"`
	}
	if json.Unmarshal(data, &store) != nil {
		return 0
	}
	frame, ok := store.Frames["home"]
	return boolInt(ok && frame.X == savedFrame.X && frame.Y == savedFrame.Y && frame.W == savedFrame.W && frame.H == savedFrame.H && !frame.Fullscreen && len(store.Order) > 0 && store.Order[len(store.Order)-1] == "home")
}

//export ottoPopoutsProbeRecreatedFrame
func ottoPopoutsProbeRecreatedFrame() C.int {
	live, err := factory.Windows(context.Background())
	if err != nil {
		return 0
	}
	for _, view := range live {
		if view.Label == "popout-3" {
			f := view.Frame
			return boolInt(f.X == savedFrame.X && f.Y == savedFrame.Y && f.W == savedFrame.W && f.H == savedFrame.H && !f.Fullscreen)
		}
	}
	return 0
}

//export ottoPopoutsProbeClose
func ottoPopoutsProbeClose(label *C.char) C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	name := C.GoString(label)
	if windows.IsApp(name) && !windows.IsRegistry(name) {
		service.CloseRequested(ctx, name)
	}
	return boolInt(factory.Close(ctx, name) == nil)
}

func main() {
	profile, err := os.MkdirTemp("", "otto-native-popouts-")
	if err != nil {
		panic(err)
	}
	storePath = filepath.Join(profile, "popouts.json")
	fmt.Println("FIXTURE_PROFILE", profile)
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
			C.otto_popouts_probe_created(name, view.Window, view.WebView)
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
		Event: func(label string, event windows.EventKind) {
			if event == windows.EventGeometry && windows.IsApp(label) && !windows.IsRegistry(label) {
				service.ScheduleSave(context.Background(), label)
			}
		},
	})
	if err != nil {
		panic(err)
	}
	service = popouts.New(storePath, factory)
	host, err = nativebridge.New(bridge.Services{Popout: service}, nil)
	if err != nil {
		panic(err)
	}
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
			case <-done:
			default:
				report("native-popouts-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=actual-popout-command-provider; full-feature-parity=UNPROVEN\n", failures.Load())
		})
	}
	requestQuit := func() { go app.Quit() }
	app = application.New(application.Options{
		Name:   "Otto isolated popout providers",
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
						case <-time.After(65 * time.Second):
							return
						}
					}
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					service.Stop()
					factoryErr := factory.CloseBackend(ctx)
					report("native-popout-factory-shutdown", factoryErr == nil)
					hostErr := host.Close(ctx)
					report("native-popout-host-shutdown", hostErr == nil)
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
		Name: "main", Title: "Otto isolated popout providers", URL: "wails://wails/", Width: 1100, Height: 800,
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
			var bindErr error
			if attachErr == nil {
				bindErr = factory.BindPrimary(native)
			}
			report("real-popout-primary-bridge-and-factory-bound", attachErr == nil && bindErr == nil)
			if attachErr != nil || bindErr != nil {
				return errors.Join(attachErr, bindErr)
			}
			C.otto_popouts_probe_start(view.Window, view.WebView)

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
			report("native-popouts-watchdog", false)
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
