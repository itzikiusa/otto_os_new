//go:build darwin && cgo

package app

import (
	"context"
	"errors"
	"log"
	"math"
	"path/filepath"
	"sync"

	"otto/internal/desktop/bar"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/panes"
	"otto/internal/desktop/popouts"
	"otto/internal/desktop/rooms"
	"otto/internal/desktop/tray"
	"otto/internal/desktop/windowcompat"
	"otto/internal/desktop/windows"
)

// windowSet owns real host objects and their persisted projection. No window
// identity is chosen by page data; secondary Attach runs inside the native
// factory before load and receives explicit borrowed handles on AppKit main.
type windowSet struct {
	controller          *windows.Controller
	factory             *windows.Factory
	panes               *panes.Backend
	boundary            *nativeBoundary
	ctx                 context.Context
	mu                  sync.Mutex
	targets             map[string]uint64
	applicationQuit     func()
	registryPath        string
	primary             *nativePrimaryRetirement
	primaryFactoryBound bool
	roles               roleLifecycle
	popouts             *popouts.Service
	rooms               *rooms.Service
	tray                *tray.Backend
	bar                 *bar.Backend
}

func newWindowSet(ctx context.Context, stateDir string, windowState *InstalledWindowState, boundary *nativeBoundary, backend *panes.Backend, service *panes.Service) (*windowSet, error) {
	if stateDir == "" {
		return nil, errors.New("native window registry requires its owned state directory")
	}
	set := &windowSet{panes: backend, boundary: boundary, ctx: ctx, targets: map[string]uint64{}, primary: newNativePrimaryRetirement()}
	set.roles = roleLifecycle{hooks: roleHooks{
		attach: set.attachNative, bindPane: backend.BindHost, revoke: set.revoke,
		windowClose:    func(ctx context.Context, label string) error { return set.controller.CloseRequested(ctx, label) },
		windowGeometry: func(ctx context.Context) { set.controller.ScheduleSnapshot(ctx) },
		popoutClose: func(ctx context.Context, label string) {
			if set.popouts != nil {
				set.popouts.CloseRequested(ctx, label)
			}
		},
		popoutGeometry: func(ctx context.Context, label string) {
			if set.popouts != nil {
				set.popouts.ScheduleSave(ctx, label)
			}
		},
		popoutDestroyed: func(label string) {
			if set.popouts != nil {
				set.popouts.Destroyed(label)
			}
		},
		roomDestroyed: func(label string) {
			if set.rooms != nil {
				set.rooms.Destroyed(label)
			}
		},
	}}
	factory, err := windows.NewNative(windows.NativeOptions{Attach: func(label string, view nativebridge.NativeView) error {
		if err := set.attach(label, view); err != nil {
			return err
		}
		if windows.IsRegistry(label) {
			observeNativeSecondary(label, view)
		}
		return nil
	}, Created: func(label string, role windows.ViewRole, view nativebridge.NativeView) {
		if role == windows.RoleTray && set.tray != nil {
			if err := set.tray.BindPanel(label, view); err != nil {
				log.Printf("native tray panel binding: %v", err)
			}
		}
		if role == windows.RoleBar && set.bar != nil {
			if err := set.bar.BindPanel(label, view); err != nil {
				log.Printf("native assistant bar binding: %v", err)
			}
		}
		observeNativeRole(label, role, view)
	}, Destroyed: func(label string) { defer nativeCrashLogger().Recover("run-event"); set.destroyed(label) }, Event: func(label string, kind windows.EventKind) {
		defer nativeCrashLogger().Recover("run-event")
		switch kind {
		case windows.EventCloseRequested:
			go func() {
				defer nativeCrashLogger().Recover("run-event")
				if err := set.roles.closeRequested(set.ctx, label); err != nil {
					log.Printf("native window close: %v", err)
				}
			}()
		case windows.EventGeometry:
			set.roles.geometry(set.ctx, label)
		case windows.EventPrimaryClosed:
			set.primary.Closed()

		}
	}, Quit: func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		set.mu.Lock()
		quit := set.applicationQuit
		set.mu.Unlock()
		if quit == nil {
			return errors.New("native application startup is not ready for quit")
		}
		quit()
		return nil
	}})
	if err != nil {
		return nil, err
	}
	set.factory = factory
	set.registryPath = filepath.Join(stateDir, "windows.json")
	originalFrame := func(label string) (windows.Frame, bool) {
		saved, ok := service.OriginalFrame(label)
		if !ok {
			return windows.Frame{}, false
		}
		scale := saved.Scale
		return windows.Frame{Label: label, X: int32(math.Round(saved.Frame.X * scale)), Y: int32(math.Round(saved.Frame.Y * scale)), W: uint32(math.Round(saved.Frame.Width * scale)), H: uint32(math.Round(saved.Frame.Height * scale)), Fullscreen: saved.Fullscreen}, true
	}
	if windowState != nil {
		set.controller = windows.NewWithPersistence(set.registryPath, windowState.WindowsPersistence(set.registryPath), factory, originalFrame, backend.MarkQuitting)
	} else {
		set.controller = windows.New(set.registryPath, factory, originalFrame, backend.MarkQuitting)
	}
	return set, nil
}
func (s *windowSet) attach(label string, view nativebridge.NativeView) error {
	return s.roles.attach(label, view)
}
func (s *windowSet) attachNative(label string, view nativebridge.NativeView) error {
	host, err := s.boundary.get()
	if err != nil {
		return err
	}
	target, err := host.Attach(label, "wails://wails", view)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.targets[label] = target.ViewID
	s.mu.Unlock()
	return nil
}
func (s *windowSet) bindPrimary(view nativebridge.NativeView) error {
	// Install the window-set layer below the pane layer: pane interception is
	// always consulted before a source host close reaches registry bookkeeping.
	if err := s.factory.BindPrimary(view); err != nil {
		return err
	}
	s.mu.Lock()
	s.primaryFactoryBound = true
	s.mu.Unlock()
	if err := s.attach("main", view); err != nil {
		return err
	}
	observeNativeReady(view)
	observeWindowRegistryBeforeRestore(s.registryPath)
	if err := s.controller.Restore(s.ctx); err != nil {
		var partial *windowcompat.PartialMirrorError
		if errors.As(err, &partial) && partial.PrimarySaved {
			// Rename #1 (primary desktop/windows.json) succeeded; Rename #2
			// (separate rollback mirror) failed and is already surfaced via
			// InstalledWindowState + .window-state-authority.json. Do not block
			// native primary window readiness on mirror-only failure.
			log.Printf("native window restore saved primary state with unsynced rollback mirror: %v", err)
			return nil
		}
		return err
	}
	return nil
}
func (s *windowSet) destroyed(label string) {
	if err := s.roles.destroyed(label); err != nil {
		log.Printf("native destroyed view: %v", err)
	}
}
func (s *windowSet) revoke(label string) error {
	s.mu.Lock()
	id := s.targets[label]
	delete(s.targets, label)
	s.mu.Unlock()
	host, err := s.boundary.get()
	if id == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	target, err := host.CurrentTarget(id)
	if err != nil {
		target = bridge.EventTarget{ViewID: id}
	}
	if err := host.Detach(target); errors.Is(err, nativebridge.ErrNativeCallbackPending) {
		// The actual destruction callback runs on AppKit. Host retains its
		// original driver/view until this off-main observer/delivery join.
		go func() {
			defer nativeCrashLogger().Recover("run-event")
			if err := host.Detach(target); err != nil {
				log.Printf("native primary background detach: %v", err)
			}
		}()
		return nil
	} else {
		return err
	}
}
func (s *windowSet) setApplicationQuit(quit func()) {
	s.mu.Lock()
	s.applicationQuit = quit
	s.mu.Unlock()
}
func (s *windowSet) closedUnboundPrimary() {
	s.mu.Lock()
	bound := s.primaryFactoryBound
	s.mu.Unlock()
	if !bound {
		s.primary.Closed()
	}
}
func (s *windowSet) NewWindow(ctx context.Context) error {
	_, err := s.controller.NewWindow(ctx)
	return err
}

// A global shortcut can arrive while Otto has no focused application window.
// Resolve the target from actual native snapshots, then use the same owned
// event router as menus; no page-provided window identity enters this path.
func (s *windowSet) EmitSnip(ctx context.Context) error {
	live, err := s.factory.Windows(ctx)
	if err != nil {
		return err
	}
	focused, err := s.panes.FocusedWindow(ctx)
	if err != nil {
		return err
	}
	target := snipTarget(live, focused)
	if target == "" {
		return nil
	}
	host, err := s.boundary.get()
	if err != nil {
		return err
	}
	return host.Events().Menu(ctx, target, "snip")
}
func (s *windowSet) CloseFocused(ctx context.Context) error {
	live, err := s.factory.Windows(ctx)
	if err != nil {
		return err
	}
	for _, window := range live {
		if window.Focused && windows.IsApp(window.Label) {
			return s.factory.RequestClose(ctx, window.Label)
		}
	}
	return nil // Source native Close Window has no target when only a panel owns focus.
}
func (s *windowSet) Quit(ctx context.Context) error { return s.controller.Quit(ctx) }
func (s *windowSet) EmitFocused(ctx context.Context, id string) error {
	live, err := s.factory.Windows(ctx)
	if err != nil {
		return err
	}
	focused, err := focusedRoleMenu(ctx, live, s.panes.FocusedWindow)
	if err != nil {
		return err
	}
	if focused == "" {
		return nil
	}
	host, err := s.boundary.get()
	if err != nil {
		return err
	}
	return host.Events().Menu(ctx, focused, id)
}
func (s *windowSet) Role(ctx context.Context, role string) error { return s.factory.Role(ctx, role) }
func (s *windowSet) SetWebviewZoom(ctx context.Context, c bridge.Caller, factor float64) error {
	return s.factory.SetZoom(ctx, c.WindowLabel(), factor)
}

func (s *windowSet) checkTrayLease(ctx context.Context) error {
	return s.checkPanelLease(ctx, tray.PopoverLabel)
}
func (s *windowSet) checkBarLease(ctx context.Context) error {
	return s.checkPanelLease(ctx, bar.Label)
}
func (s *windowSet) checkPanelLease(ctx context.Context, label string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	id := s.targets[label]
	s.mu.Unlock()
	if id == 0 {
		return bridge.ErrUnavailable
	}
	host, err := s.boundary.get()
	if err != nil {
		return err
	}
	_, err = host.CurrentTarget(id)
	return err
}
