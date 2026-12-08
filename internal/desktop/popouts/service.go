package popouts

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/windows"
	"otto/internal/rustdebug"
)

// Native effects resolve actual factory records on AppKit; labels in this
// interface are issued by this Go service, never supplied as caller identity.
type Native interface {
	Windows(context.Context) ([]windows.Window, error)
	Monitors(context.Context) ([]windows.Monitor, error)
	CreateView(context.Context, windows.ViewSpec) error
	Focus(context.Context, string) error
	Hide(context.Context, string) error
	SetRoute(context.Context, string, string) error
}
type Service struct {
	mu          sync.RWMutex
	storeMu     sync.Mutex
	path        string
	store       Persistence
	onSaveError func(error)
	native      Native
	open        map[string]string
	nextID      uint32
	action      chan struct{}
	stopped     atomic.Bool
	timerMu     sync.Mutex
	timer       *time.Timer
	generation  uint64
}

var _ bridge.PopoutService = (*Service)(nil)

func New(path string, native Native) *Service {
	return NewWithPersistence(path, nil, native, nil)
}

func NewWithPersistence(path string, store Persistence, native Native, onSaveError func(error)) *Service {
	return &Service{path: path, store: store, onSaveError: onSaveError, native: native, open: map[string]string{}, nextID: 1, action: make(chan struct{}, 1)}
}
func (s *Service) acquire(ctx context.Context) error {
	if s.native == nil {
		return bridge.ErrUnavailable
	}
	if s.stopped.Load() {
		return errors.New("native popout service is closed")
	}
	select {
	case s.action <- struct{}{}:
		if s.stopped.Load() {
			<-s.action
			return errors.New("native popout service is closed")
		}
		if err := ctx.Err(); err != nil {
			<-s.action
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) release() { <-s.action }
func (s *Service) Stop() {
	s.timerMu.Lock()
	s.stopped.Store(true)
	s.generation++
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timerMu.Unlock()
}

// Source uses one global generation for all popouts, saving only the final
// moved/resized label after 400ms, not one timer or full snapshot per route.
func (s *Service) ScheduleSave(ctx context.Context, label string) {
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	if s.stopped.Load() {
		return
	}
	s.generation++
	generation := s.generation
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(400*time.Millisecond, func() {
		s.timerMu.Lock()
		current := !s.stopped.Load() && s.generation == generation
		s.timerMu.Unlock()
		if current && ctx.Err() == nil {
			s.saveFrame(ctx, label)
		}
	})
}
func (s *Service) initialFrame(ctx context.Context, route string, live []windows.Window) windows.Frame {
	s.storeMu.Lock()
	var saved windows.Frame
	var ok bool
	if s.store != nil {
		saved, ok = s.store.LoadFrame(route)
	} else {
		saved, ok = loadStore(s.path).Frames[route]
	}
	s.storeMu.Unlock()
	if !ok {
		var base *windows.Frame
		for _, view := range live {
			if windows.IsApp(view.Label) && view.Focused {
				copy := view.Frame
				base = &copy
				break
			}
		}
		if base == nil {
			for _, view := range live {
				if view.Label == "main" {
					copy := view.Frame
					base = &copy
					break
				}
			}
		}
		if base != nil {
			saved = windows.Frame{X: base.X + 48, Y: base.Y + 48, W: min(1100, base.W), H: min(760, base.H)}
		} else {
			saved = windows.Frame{X: 160, Y: 120, W: 1100, H: 760}
		}
	}
	saved.Fullscreen = false
	monitors, _ := s.native.Monitors(ctx)
	windows.Clamp(&saved, monitors)
	windows.Fit(&saved, monitors)
	return saved
}
func (s *Service) OpenPopout(ctx context.Context, args bridge.PopoutArgs) (string, error) {
	route := normalizeRoute(args.Route)
	if !routeOK(route) {
		return "", fmt.Errorf("route %s can't open in its own window", rustdebug.Quote(route))
	}
	if err := s.acquire(ctx); err != nil {
		return "", err
	}
	defer s.release()
	live, err := s.native.Windows(ctx)
	if err != nil {
		return "", err
	}
	s.mu.RLock()
	existing := ""
	for label, openRoute := range s.open {
		if openRoute == route {
			existing = label
			break
		}
	}
	s.mu.RUnlock()
	if existing != "" {
		for _, view := range live {
			if view.Label == existing {
				_ = s.native.Focus(ctx, existing)
				return existing, nil
			}
		}
		s.Destroyed(existing)
	}
	frame := s.initialFrame(ctx, route, live)
	s.mu.Lock()
	label := fmt.Sprintf("popout-%d", s.nextID)
	s.nextID++
	s.open[label] = route
	s.mu.Unlock()
	frame.Label = label
	spec, err := windows.NewViewSpec(windows.RolePopout, label, "wails://wails/index.html?popout=1#/"+route, cleanTitle(args.Title))
	spec.Frame = &frame
	if err == nil {
		err = s.native.CreateView(ctx, spec)
	}
	if err != nil {
		s.Destroyed(label)
		return "", fmt.Errorf("could not open window: %w", err)
	}
	_ = s.native.Focus(ctx, label)
	return label, nil
}
func (s *Service) OpenInOtto(ctx context.Context, args bridge.OpenInOttoArgs) error {
	route := ""
	if args.Route != nil {
		route = normalizeRoute(*args.Route)
		if route != "" && !routeOK(route) {
			return fmt.Errorf("route %s is not navigable", rustdebug.Quote(route))
		}
	}
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	_ = s.native.Hide(ctx, "otto-bar")
	_ = s.native.Hide(ctx, "otto-tray")
	live, err := s.native.Windows(ctx)
	if err != nil {
		return err
	}
	label := windows.PrimaryLabel(live)
	if label == "" {
		return errors.New("no Otto window to open")
	}
	// Source deliberately ignores native show/focus/eval errors after finding
	// the primary; these are attempted real effects, not substitute providers.
	_ = s.native.Focus(ctx, label)
	if route != "" {
		_ = s.native.SetRoute(ctx, label, route)
	}
	return nil
}
func (s *Service) saveFrame(ctx context.Context, label string) {
	s.mu.RLock()
	route, ok := s.open[label]
	s.mu.RUnlock()
	if !ok || s.native == nil {
		return
	}
	live, err := s.native.Windows(ctx)
	if err != nil {
		return
	}
	for _, view := range live {
		if view.Label == label && !view.Fullscreen {
			s.storeMu.Lock()
			var err error
			if s.store != nil {
				err = s.store.Remember(route, view.Frame)
			} else {
				err = remember(s.path, route, view.Frame)
			}
			s.storeMu.Unlock()
			if err != nil {
				log.Printf("save native popout frame: %v", err)
				if s.onSaveError != nil {
					s.onSaveError(err)
				}
			}
			return
		}
	}
}

// CloseRequested runs only after earlier native close guards allowed the close.
// A fullscreen snapshot must never replace its previously remembered normal frame.
func (s *Service) CloseRequested(ctx context.Context, label string) {
	s.saveFrame(ctx, label)
	s.Destroyed(label)
}
func (s *Service) Destroyed(label string) { s.mu.Lock(); delete(s.open, label); s.mu.Unlock() }
