//go:build darwin && cgo

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit -framework UniformTypeIdentifiers
int otto_app_prepare_native(void *window,void *view);
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sync"
	"time"

	"otto/internal/desktop/bar"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/browser"
	"otto/internal/desktop/hostops"
	"otto/internal/desktop/menus"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/panes"
	"otto/internal/desktop/popouts"
	"otto/internal/desktop/rooms"
	"otto/internal/desktop/shortcuts"
	"otto/internal/desktop/snip"
	"otto/internal/desktop/tray"
	"otto/internal/desktop/wailsruntime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type nativeShell struct{}

func NewNativeShell() (Shell, error) { return &nativeShell{}, nil }
func NewInstalledNativeShell() (InstalledShell, error) {
	native := &nativeShell{}
	return &installedNativeShell{run: native.run}, nil
}

func (s *nativeShell) Run(ctx context.Context, boot Boot) error {
	return s.run(ctx, boot, nativeRunCapabilities{})
}
func (s *nativeShell) run(ctx context.Context, boot Boot, capabilities nativeRunCapabilities) (observedRunErr error) {
	entryCtx, continuityLease, profileOwner, entryErr := enterContinuityProfile(ctx, boot.Continuity)
	if entryErr != nil {
		return entryErr
	}
	ctx = entryCtx
	defer func() { observedRunErr = finishContinuityProfile(continuityLease, profileOwner, observedRunErr) }()
	if ctx == nil {
		return errors.New("native desktop requires an owning context")
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if boot.AssetHandler == nil || boot.APIOrigin == "" {
		return errors.New("native desktop requires actual assets and an owned daemon origin")
	}
	continuity := nativebridge.NewNoContinuityCoordinator()
	storeIdentifier := ""
	if boot.Continuity != nil {
		if boot.Continuity.Coordinator == nil || boot.Continuity.Profile == nil {
			return bridge.ErrUnavailable
		}
		if err := boot.Continuity.Profile.Validate(); err != nil {
			return err
		}
		continuity = boot.Continuity.Coordinator
		storeIdentifier = boot.Continuity.Profile.Identifier()
	}
	var continuityOwners continuityOwnerSlot
	if err := prepareNativeCrashGuards(boot.Version); err != nil {
		return err
	}
	stopMemoryDiagnostic, err := startGoMemoryDiagnostic(ctx, boot.StateDir)
	if err != nil {
		return err
	}
	defer func() { observedRunErr = errors.Join(observedRunErr, stopMemoryDiagnostic()) }()

	nativePanes, err := panes.NewNative(panes.NativeOptions{})
	if err != nil {
		return err
	}
	paneService := panes.New(nativePanes, nil)
	nativePanes.BindService(paneService)
	boundary := &nativeBoundary{}
	windowSet, err := newWindowSet(ctx, boot.StateDir, boot.WindowState, boundary, nativePanes, paneService)
	if err != nil {
		_ = nativePanes.Close(context.Background())
		return err
	}

	popoutsPath := filepath.Join(boot.StateDir, "popouts.json")
	popoutFrame := popoutFrameSource{Native: windowSet.factory, frame: windowSet.controller.LiveFrame}
	var popoutService *popouts.Service
	if boot.WindowState != nil {
		popoutService = popouts.NewWithPersistence(popoutsPath, boot.WindowState.PopoutsPersistence(popoutsPath), popoutFrame, nil)
	} else {
		popoutService = popouts.New(popoutsPath, popoutFrame)
	}
	roomBackend, err := rooms.NewNative(windowSet.factory, boundary)
	if err != nil {
		popoutService.Stop()
		_ = windowSet.factory.CloseBackend(context.Background())
		_ = nativePanes.Close(context.Background())
		return err
	}
	roomService := rooms.New(roomBackend)
	barBackend, err := bar.NewNative(bar.NativeOptions{Factory: windowSet.factory, CheckPanelLease: windowSet.checkBarLease})
	if err != nil {
		popoutService.Stop()
		roomService.Close()
		_ = windowSet.factory.CloseBackend(context.Background())
		_ = nativePanes.Close(context.Background())
		return err
	}
	var barService *bar.Service
	var trayService *tray.Service
	trayBackend, err := tray.NewNative(tray.NativeOptions{Factory: windowSet.factory, Events: boundary, CheckPanelLease: windowSet.checkTrayLease, Event: guardNativeTrayEvents(nativeCrashLogger(), func(event tray.NativeEvent) {
		if trayService == nil {
			return
		}
		var err error
		switch event.Kind {
		case "left":
			err = trayService.Toggle(ctx, nil)
		case "blur":
			err = trayService.OnBlur(ctx)
		case "menu":
			err = trayService.Menu(ctx, event.MenuID)
		}
		if err != nil {
			log.Printf("native tray %s/%s: %v", event.Kind, event.MenuID, err)
		}
	})})
	if err != nil {
		popoutService.Stop()
		roomService.Close()
		_ = barBackend.Close(context.Background())
		_ = windowSet.factory.CloseBackend(context.Background())
		_ = nativePanes.Close(context.Background())
		return err
	}
	trayService = tray.New(trayBackend, tray.Actions{
		HideBar: func(ctx context.Context) error {
			if barService == nil {
				return bridge.ErrUnavailable
			}
			return barService.BarHide(ctx)
		},
		Ask: func(ctx context.Context) error {
			if barService == nil {
				return bridge.ErrUnavailable
			}
			return barService.BarShow(ctx)
		},
		Open: func(ctx context.Context) error { return popoutService.OpenInOtto(ctx, bridge.OpenInOttoArgs{}) },
		Settings: func(ctx context.Context) error {
			route := "settings/appearance"
			return popoutService.OpenInOtto(ctx, bridge.OpenInOttoArgs{Route: &route})
		},
		Restart: capabilities.restart,
		Quit:    windowSet.Quit,
		Error:   func(err error) { log.Printf("native tray: %v", err) },
	}, nil)
	barService = bar.New(barBackend, boundary, trayService.TrayPopoverHide)
	windowSet.bar = barBackend
	observeNativeBarActions(barBackend, trayBackend, barService)
	windowSet.popouts, windowSet.rooms, windowSet.tray = popoutService, roomService, trayBackend
	observeNativeRoleActions(func(ctx context.Context) error { return trayService.Show(ctx, nil) })
	// Until ownership transfers to the common shutdown path, clean only resources
	// actually constructed; untouched tray cleanup never queries an unbound factory.
	providersOwned := true
	defer func() {
		if providersOwned {
			popoutService.Stop()
			barService.Close()
			trayService.Close()
			roomService.Close()
			_ = barBackend.Close(context.Background())
			_ = trayBackend.Close(context.Background())
		}
	}()

	nativeOps, err := hostops.NewNativeBackend(boundary)
	if err != nil {
		_ = windowSet.factory.CloseBackend(context.Background())
		_ = nativePanes.Close(context.Background())
		return err
	}
	builtinService := hostops.New(nativeOps, boundary, func(err error) { log.Printf("native host operation: %v", err) })
	var shortcutService *shortcuts.Service
	shortcutBackend, err := shortcuts.NewNative(shortcuts.NativeOptions{Event: func(event shortcuts.Event) {
		if shortcutService != nil {
			if err := shortcutService.Dispatch(ctx, event); err != nil {
				log.Printf("native shortcut event: %v", err)
			}
		}
	}})
	if err != nil {
		_ = windowSet.factory.CloseBackend(context.Background())
		_ = nativePanes.Close(context.Background())
		return err
	}
	shortcutService = shortcuts.New(boot.StateDir, shortcutBackend, nativeShortcutActions(barService, windowSet, func(err error) { log.Printf("native shortcut: %v", err) }))
	snipService := snip.New(shortcutService, windowSet.controller)
	shortcutOwned := true
	defer func() {
		if shortcutOwned {
			snipService.Close()
			_ = shortcutService.Close(context.Background())
		}
	}()

	browserBackend, err := browser.NewNative(browser.NativeOptions{Resolver: boundary, Events: boundary})
	if err != nil {
		_ = windowSet.factory.CloseBackend(context.Background())
		_ = nativePanes.Close(context.Background())
		return err
	}
	browserOwned := true
	defer func() {
		if browserOwned {
			_ = browserBackend.Close(context.Background())
		}
	}()
	browserService := observeNativeBrowserService(browserBackend, browser.New(browserBackend))

	// One runtime owner serves the framework and the existing authenticated
	// native-frame command boundary. Public runtime URLs never confer authority.
	frameworkTransport := wailsruntime.New()
	frameworkOptions, services, err := configureNativeFramework(application.Options{
		Assets: application.AssetOptions{Handler: boot.AssetHandler},
	}, capabilities.services(bridge.Services{Continuity: continuity, Panes: paneService, Builtins: builtinService, Windows: windowSet.controller, Badge: bridge.NewNativeBadge(), Popout: popoutService, Rooms: roomService, Tray: trayService, Bar: barService, Shortcuts: shortcutService, Snip: snipService, Browser: browserService}), frameworkTransport)
	if err != nil {
		_ = windowSet.factory.CloseBackend(context.Background())
		_ = nativePanes.Close(context.Background())
		return err
	}
	host, err := nativebridge.NewWithOptions(services, func(event nativebridge.SecurityEvent) {
		log.Printf("native bridge rejected view %d: %s", event.ViewID, event.Reason)
	}, nativebridge.HostOptions{APIOrigin: boot.APIOrigin})
	if err != nil {
		_ = windowSet.factory.CloseBackend(context.Background())
		_ = nativePanes.Close(context.Background())
		return err
	}
	boundary.mu.Lock()
	boundary.host = host
	boundary.mu.Unlock()
	nativePanes.BindBridge(host)
	paneService.SetEvents(host.Events())
	var stateMu sync.Mutex
	var setupErr, cleanupErr error
	setupFailed := make(chan struct{})
	var setupOnce sync.Once
	failSetup := func(err error) {
		stateMu.Lock()
		setupErr = errors.Join(setupErr, err)
		stateMu.Unlock()
		setupOnce.Do(func() { close(setupFailed) })
	}
	finished := make(chan struct{})
	defer close(finished)
	var closeOnce sync.Once
	var telemetryOnce sync.Once
	var desktopApp *application.App
	var primaryWindow *application.WebviewWindow
	cleanup := func() {
		closeOnce.Do(func() {
			continuityOwners.close()
			result := capabilities.closeBeforeNative(context.Background(), func() error {
				// Keep AppKit and the original view alive until every accepted
				// runtime body and native callback has actually returned.
				return drainNativeFramework(context.Background(), frameworkTransport.Close, func() error {
					var telemetryErr error
					if boot.Telemetry != nil {
						telemetryErr = boot.Telemetry.Drain(context.Background())
					}
					windowSet.controller.Stop()
					closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					snipService.Close()
					browserErr := browserBackend.Close(closeCtx)
					shortcutErr := shortcutService.Close(closeCtx)
					result := cleanupRoles(closeCtx, roleCleanupHooks{
						prepare: windowSet.controller.PrepareQuit, stopPopouts: popoutService.Stop, stopBar: barService.Close, stopTray: trayService.Close,
						closeRooms: roomService.Close, closeBar: barBackend.Close, closeTray: trayBackend.Close, closePanes: nativePanes.Close,
						closeBackground: host.ClosePrimaryBackground,
						closeWindows: func(ctx context.Context) error {
							if err := windowSet.primary.Retire(ctx, func() { primaryWindow.Close() }); err != nil {
								return err
							}
							return windowSet.factory.CloseBackend(ctx)
						}, closeBridge: host.Close,
					})
					return errors.Join(telemetryErr, browserErr, shortcutErr, result)
				})
			})
			stateMu.Lock()
			cleanupErr = result
			if result == nil && continuityLease != nil {
				continuityLease.retired.Store(true)
			}
			stateMu.Unlock()
		})
	}
	providersOwned = false
	shortcutOwned = false
	browserOwned = false
	defer cleanup()
	// Event authority and async installed startup are established before Wails
	// constructs/navigates any privileged local view. No daemon readiness wait.
	if err := capabilities.bindNative(host); err != nil {
		return err
	}
	menuRouter := menus.New(windowSet)
	appMenu, err := menus.Build(func(id string) {
		go func() {
			defer nativeCrashLogger().Recover("menu")
			if err := menuRouter.Dispatch(ctx, id); err != nil {
				log.Printf("native menu %q: %v", id, err)
			}
		}()
	})
	if err != nil {
		return err
	}
	if continuityLease != nil {
		continuityLease.started.Store(true)
	}
	nativeSetupDone := make(chan struct{})
	var nativeSetupOnce sync.Once
	settleNativeSetup := func() { nativeSetupOnce.Do(func() { close(nativeSetupDone) }) }
	// ShouldQuit is synchronous on AppKit; the owner it starts is deliberately
	// off-main because the unchanged source cleanup dispatches to native queues.
	quitGate := newNativeQuitGate(continuityOwners.close, func() error {
		// Cancellation may precede native construction. Join the callback (or
		// typed pre-callback failure) before deciding that no view borrowed a lease.
		<-nativeSetupDone
		cleanup()
		stateMu.Lock()
		result := cleanupErr
		stateMu.Unlock()
		if result != nil {
			return result
		}
		if continuityLease != nil {
			// AppKit can terminate without returning App.Run. Release here after
			// actual native retirement/peer joins, never only in a Go defer.
			return continuityLease.release()
		}
		return nil
	}, func() { desktopApp.Quit() })
	desktopApp = application.New(application.Options{
		Name: "Otto", Description: "Otto desktop",
		Assets:     frameworkOptions.Assets,
		Transport:  frameworkOptions.Transport,
		Mac:        application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		ShouldQuit: quitGate.ShouldQuit,
		OnShutdown: func() {
			defer nativeCrashLogger().Recover("run-event")
			if err := quitGate.ShutdownError(); err != nil {
				failSetup(err)
			}
		},
		ErrorHandler: func(err error) {
			var initialization *application.NativeInitializationError
			if errors.As(err, &initialization) {
				settleNativeSetup()
				log.Printf("native initialization failed: %v", err)
				failSetup(err)
				quitGate.ShouldQuit()
				return
			}
			log.Printf("desktop framework: %v", err)
		},
	})
	windowSet.setApplicationQuit(func() { quitGate.ShouldQuit() })
	desktopApp.Menu.SetApplicationMenu(appMenu)
	primaryWindow = desktopApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: "Otto", URL: "wails://wails/",
		Width: 1280, Height: 800, MinWidth: 980, MinHeight: 640,
		// The fork invokes native-ready after framework placement and before
		// navigation. Source physical Restore therefore wins without unit changes.
		InitialPosition: application.WindowCentered,
		BackgroundType:  application.BackgroundTypeTransparent,
		Mac: application.MacWindow{
			WebsiteDataStoreIdentifier: storeIdentifier,
			TitleBar:                   application.MacTitleBarHidden, Backdrop: application.MacBackdropTranslucent,
			OnNativeReady: func(view application.MacNativeView) error {
				defer settleNativeSetup()
				// Capture custody before any fallible preparation can borrow a native object.
				if err := windowSet.primary.Publish(view.ReleaseClosedPrimary); err != nil {
					return err
				}
				if quitGate.Closing() {
					return errors.New("native startup canceled before attachment")
				}
				if C.otto_app_prepare_native(view.Window, view.WebView) == 0 {
					return errors.New("native primary preparation failed")
				}
				if boot.Continuity != nil {
					if view.VerifyWebsiteDataStoreIdentifier == nil || view.WebsiteDataStoreIdentifier != storeIdentifier || !view.VerifyWebsiteDataStoreIdentifier(storeIdentifier) {
						return errors.New("actual selected native profile store unavailable")
					}
					owner := &nativeContinuityStoreOwner{profile: boot.Continuity.Profile, host: host, primary: view.VerifyWebsiteDataStoreIdentifier}
					if !continuityOwners.publish(owner) {
						return errors.New("native state adoption closed during startup")
					}
					if err := host.BindContinuityStore(owner); err != nil {
						return err
					}
				}
				actualView := nativebridge.NativeView{Window: view.Window, WebView: view.WebView}
				if err := attachNativeFrameworkPrimary(func() error {
					// bindPrimary performs the existing single Host.Attach and
					// source role/pane/restore setup; never attach the view twice.
					return windowSet.bindPrimary(actualView)
				}, func() error {
					return frameworkTransport.BindPrimary(host, actualView, primaryWindow)
				}); err != nil {
					return fmt.Errorf("initialize actual window set and framework runtime: %w", err)
				}
				if err := windowSet.bindPrimaryBackground(ctx, host, actualView); err != nil {
					return fmt.Errorf("initialize primary background observer: %w", err)
				}
				// Source initializes the hidden assistant bar before the tray.
				if err := barBackend.EnsurePanel(ctx); err != nil {
					log.Printf("native assistant bar panel: %v", err)
				}
				// Source tray setup is optional, but failures stay visible and
				// tray_info reports the actual status-item state.
				if err := trayBackend.Start(ctx); err != nil {
					log.Printf("native tray start: %v", err)
				}
				if err := trayBackend.EnsurePanel(ctx); err != nil {
					log.Printf("native tray panel: %v", err)
				}
				if err := shortcutBackend.Start(ctx); err != nil {
					log.Printf("native shortcut provider: %v", err)
				}
				if err := shortcutService.Init(ctx); err != nil {
					log.Printf("native shortcut initialization: %v", err)
				}

				return nil
			},
		},
	})
	primaryWindow.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if windowSet.primary.AllowClose() {
			return
		}
		event.Cancel()
		go func() {
			defer nativeCrashLogger().Recover("run-event")
			if err := windowSet.roles.closeRequested(ctx, "main"); err != nil {
				log.Printf("native primary close: %v", err)
			}
		}()
	})
	primaryWindow.OnWindowEvent(events.Mac.WindowWillClose, func(*application.WindowEvent) {
		// If factory attachment succeeded, its synchronous destroyed/revoke
		// callback alone owns release. Otherwise the callback failed before
		// factory binding; public WillClose is the retained partial-init proof.
		application.InvokeSync(windowSet.closedUnboundPrimary)
	})
	primaryWindow.OnWindowEvent(events.Mac.WebViewDidFinishNavigation, func(*application.WindowEvent) {
		if quitGate.Closing() {
			return
		}
		if err := capabilities.nativeDocumentReady(ctx, host); err != nil {
			log.Printf("installed native peer document: %v", err)
		}
		if boot.Telemetry != nil {
			telemetryOnce.Do(func() {
				err := boot.Telemetry.Start(ctx, host, nativebridge.TelemetryDevelopment)
				observeNativeTelemetryStart(boot.Telemetry, host, err)
				if err != nil {
					log.Printf("native telemetry registration: %v", err)
				}
			})
		}
	})
	go func() {
		select {
		case <-ctx.Done():
		case <-setupFailed:
		case <-finished:
			return
		}
		quitGate.ShouldQuit()
	}()
	runErr := desktopApp.Run()
	settleNativeSetup() // Run may fail before native construction was attempted.
	cleanup()
	stateMu.Lock()
	defer stateMu.Unlock()
	return errors.Join(runErr, setupErr, cleanupErr)
}
