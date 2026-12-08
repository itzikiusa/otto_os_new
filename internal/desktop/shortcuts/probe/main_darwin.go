//go:build darwin && cgo && otto_native_shortcuts_probe

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit -framework Carbon -framework ApplicationServices
#include <stdlib.h>
void otto_shortcuts_probe_start(void *window,void *view);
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
	"otto/internal/desktop/shortcuts"
	"otto/internal/desktop/snip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed assets/*
var assets embed.FS
var backend, blocker *shortcuts.Backend
var service *shortcuts.Service
var host *nativebridge.Host
var profile string
var failures atomic.Int32
var callbacksMu sync.Mutex
var callbacks []string
var mediaOutcome, mediaError string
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
func callback(name string) func(context.Context) error {
	return func(context.Context) error {
		callbacksMu.Lock()
		callbacks = append(callbacks, name)
		callbacksMu.Unlock()
		return nil
	}
}
func parse(text string) shortcuts.HotKey {
	key, err := shortcuts.Parse(text)
	if err != nil {
		panic(err)
	}
	return key
}

//export ottoShortcutsProbeReport
func ottoShortcutsProbeReport(name *C.char, passed C.int) {
	if C.GoString(name) == "complete" {
		finishOnce.Do(func() { close(done) })
		return
	}
	report(C.GoString(name), passed != 0)
}

//export ottoShortcutsProbeSnapshot
func ottoShortcutsProbeSnapshot() *C.char {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	state, err := backend.State(ctx)
	rows, listErr := service.ShortcutsList(ctx)
	callbacksMu.Lock()
	events := append([]string{}, callbacks...)
	outcome, mediaFailure := mediaOutcome, mediaError
	callbacksMu.Unlock()
	config, readErr := os.ReadFile(filepath.Join(profile, "shortcuts.json"))
	value := struct {
		State        shortcuts.NativeState
		Rows         []bridge.ShortcutInfo
		Events       []string
		Config       string
		Error        string
		MediaOutcome string
		MediaError   string
	}{State: state, Rows: rows, Events: events, Config: string(config), MediaOutcome: outcome, MediaError: mediaFailure}
	if err != nil {
		value.Error = err.Error()
	} else if listErr != nil {
		value.Error = listErr.Error()
	} else if readErr != nil {
		value.Error = readErr.Error()
	}
	raw, _ := json.Marshal(value)
	return C.CString(string(raw))
}

//export ottoShortcutsProbeAction
func ottoShortcutsProbeAction(action C.int) C.int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var err error
	switch action {
	case 0:
		// Controlled nondefault chords only. Source defaults remain disabled in
		// this private fixture, including when another app owns a system chord.
		for _, item := range []struct{ id, accel string }{{"snip", "Cmd+Ctrl+Alt+Shift+F19"}, {"assistant", "Cmd+Ctrl+Alt+Shift+F18"}, {"assistant.voice", "Cmd+Ctrl+Alt+Shift+F20"}} {
			if err = service.Set(ctx, item.id, item.accel); err != nil {
				break
			}
		}
	case 1:
		if err = blocker.Register(ctx, parse("Cmd+Ctrl+Alt+Shift+F17")); err != nil {
			break
		}
		before, readErr := os.ReadFile(filepath.Join(profile, "shortcuts.json"))
		if readErr != nil {
			return 0
		}
		rejected := service.Set(ctx, "assistant", "Cmd+Ctrl+Alt+Shift+F17")
		after, afterErr := os.ReadFile(filepath.Join(profile, "shortcuts.json"))
		rows, listErr := service.ShortcutsList(ctx)
		if rejected != nil && afterErr == nil && listErr == nil && string(before) == string(after) && rows[1].Active && rows[1].Accel == "Cmd+Ctrl+Alt+Shift+F18" && rows[1].Error != nil {
			return 1
		}
		return 0
	case 2:
		err = service.Set(ctx, "assistant", "")
	case 3:
		err = service.Set(ctx, "assistant", "Cmd+Ctrl+Alt+Shift+F18")
	case 4:
		err = blocker.Close(ctx)
	case 5:
		err = service.Close(ctx)
	case 7:
		before, readErr := os.ReadFile(filepath.Join(profile, "shortcuts.json"))
		if readErr != nil {
			return 0
		}
		mediaErr := service.Set(ctx, "assistant.voice", "Cmd+Ctrl+Alt+Shift+MediaPlayPause")
		state, stateErr := backend.State(ctx)
		rows, listErr := service.ShortcutsList(ctx)
		callbacksMu.Lock()
		if mediaErr == nil && stateErr == nil && listErr == nil && state.MediaTap && state.MediaSource && rows[2].Active && rows[2].Accel == "Cmd+Ctrl+Alt+Shift+MediaPlayPause" {
			mediaOutcome = "registered"
			mediaError = ""
			callbacksMu.Unlock()
			return 1
		}
		if mediaErr != nil {
			mediaError = mediaErr.Error()
		}
		callbacksMu.Unlock()
		after, afterErr := os.ReadFile(filepath.Join(profile, "shortcuts.json"))
		if mediaErr != nil && mediaErr.Error() == `could not register "Cmd+Ctrl+Alt+Shift+MediaPlayPause": Failed to watch media key event` && stateErr == nil && !state.MediaTap && !state.MediaSource && listErr == nil && rows[2].Active && rows[2].Accel == "Cmd+Ctrl+Alt+Shift+F20" && rows[2].Error != nil && afterErr == nil && string(before) == string(after) {
			callbacksMu.Lock()
			mediaOutcome = "permission-unavailable"
			callbacksMu.Unlock()
			return 1
		}
		return 0
	case 9:
		err = service.Set(ctx, "assistant.voice", "Cmd+Ctrl+Alt+Shift+F20")
	case 10:
		duplicate := backend.Register(ctx, parse("Cmd+Ctrl+Alt+Shift+MediaPlayPause"))
		expected := fmt.Sprintf("HotKey already registered: HotKey { mods: Modifiers(ALT | CONTROL | SHIFT | SUPER), key: MediaPlayPause, id: %d }", uint32(0x2209)<<16|131)
		if duplicate != nil && duplicate.Error() == expected {
			return 1
		}
		if duplicate != nil {
			fmt.Fprintln(os.Stderr, "media duplicate:", duplicate)
		}
		return 0
	case 8:
		if err = backend.Unregister(ctx, parse("Cmd+Ctrl+Alt+Shift+MediaPlayPause")); err == nil {
			err = service.Set(ctx, "assistant.voice", "Cmd+Ctrl+Alt+Shift+F20")
		}
	case 6:
		callbacksMu.Lock()
		before := len(callbacks)
		callbacksMu.Unlock()
		state, stateErr := backend.State(ctx)
		callbacksMu.Lock()
		unchanged := len(callbacks) == before
		callbacksMu.Unlock()
		if errors.Is(stateErr, bridge.ErrUnavailable) && !state.Handler && unchanged {
			return 1
		}
		return 0
	default:
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "shortcut probe action:", err)
		return 0
	}
	return 1
}
func main() {
	var err error
	profile, err = os.MkdirTemp("", "otto-native-shortcuts-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(profile)
	if err = os.WriteFile(filepath.Join(profile, "shortcuts.json"), []byte(`{"shortcuts":{"snip":"","assistant":"","assistant.voice":""}}`), 0600); err != nil {
		panic(err)
	}
	backend, err = shortcuts.NewNative(shortcuts.NativeOptions{Event: func(event shortcuts.Event) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := service.Dispatch(ctx, event); err != nil {
			report("native-shortcut-feature-dispatch", false)
		}
	}})
	if err != nil {
		panic(err)
	}
	blocker, err = shortcuts.NewNative(shortcuts.NativeOptions{Event: func(shortcuts.Event) { report("blocker-native-callback-not-expected", false) }})
	if err != nil {
		panic(err)
	}
	service = shortcuts.New(profile, backend, shortcuts.Actions{Snip: callback("snip"), Assistant: callback("assistant"), Voice: func(ctx context.Context, pressed bool) error {
		if pressed {
			return callback("voice-pressed")(ctx)
		}
		return callback("voice-released")(ctx)
	}})
	host, err = nativebridge.New(bridge.Services{Shortcuts: service, Snip: snip.New(service, nil)}, nil)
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
				report("native-shortcuts-completed", false)
			}
			fmt.Printf("RESULT failures=%d; scope=actual-native-shortcut-provider; physical-key-recognition=UNPROVEN; app-integration=UNPROVEN\n", failures.Load())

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

				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				cleanupReport("shortcut-probe-registry-owned-cleanup", service.Close(ctx) == nil)
				cleanupReport("shortcut-probe-blocker-owned-cleanup", blocker.Close(ctx) == nil)
				cleanupReport("shortcut-probe-host-owned-cleanup", host.Close(ctx) == nil)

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
		Name: "main", Title: "Otto owned global shortcuts", URL: "wails://wails/", Width: 800, Height: 600,
		Mac: application.MacWindow{OnNativeReady: func(view application.MacNativeView) error {
			defer settleNativeReady()
			releasePrimary = view.ReleaseClosedPrimary

			_, attachErr := host.Attach("main", "wails://wails", nativebridge.NativeView{Window: view.Window, WebView: view.WebView})
			report("shortcut-probe-real-native-bridge-attached", attachErr == nil)
			report("shortcut-probe-main-Carbon-owner-started", backend.Start(context.Background()) == nil)
			report("shortcut-probe-blocker-Carbon-owner-started", blocker.Start(context.Background()) == nil)
			report("shortcut-probe-source-defaults-disabled-in-private-config", service.Init(context.Background()) == nil)
			C.otto_shortcuts_probe_start(view.Window, view.WebView)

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
			report("native-shortcuts-owned-watchdog", false)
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
