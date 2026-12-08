package tray

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"otto/internal/desktop/bridge"
)

const (
	PopoverLabel = "otto-tray"
	MenuOpen     = "tray-open"
	MenuAsk      = "tray-ask"
	MenuSettings = "tray-settings"
	MenuRestart  = "tray-restart-daemon"
	MenuQuit     = "quit"
)

type Point struct{ X, Y float64 }
type Status struct {
	Glyph    Glyph
	RGBA     []byte
	Template bool
	Tooltip  string
}

// Native owns an actual status item and the local tray NSPanel. ShowPanel uses
// orderFrontRegardless/makeKeyWindow without activating NSApp. EmitShown must
// target the actual tray view lease, never broadcast a page-supplied label.
type Native interface {
	HasTray(context.Context) (bool, error)
	UpdateStatus(context.Context, Status) error
	EnsurePanel(context.Context) error
	PanelVisible(context.Context) (bool, error)
	IconRect(context.Context) (*Rect, error)
	Monitors(context.Context) ([]Monitor, error)
	ShowPanel(context.Context, *Point) error
	HidePanel(context.Context) error
	EmitShown(context.Context) error
	NextTurn(func())
}

// Actions are concrete host services. Missing assistant/supervisor operations
// remain unavailable; this package never synthesizes successful replacements.
type Actions struct {
	HideBar  func(context.Context) error
	Open     func(context.Context) error
	Ask      func(context.Context) error
	Settings func(context.Context) error
	Restart  func(context.Context) error
	Quit     func(context.Context) error
	Error    func(error)
}
type Service struct {
	native   Native
	actions  Actions
	now      func() time.Time
	lastBlur atomic.Uint64
	closed   atomic.Bool
}

var _ bridge.TrayService = (*Service)(nil)

func New(native Native, actions Actions, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{native: native, actions: actions, now: now}
}
func (s *Service) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed.Load() || s.native == nil {
		return bridge.ErrUnavailable
	}
	return nil
}
func (s *Service) TrayInfo(ctx context.Context) (bridge.TrayInfo, error) {
	if err := s.ready(ctx); err != nil {
		return bridge.TrayInfo{}, err
	}
	has, err := s.native.HasTray(ctx)
	return bridge.TrayInfo{HasTray: has}, err
}
func (s *Service) TraySetStatus(ctx context.Context, args bridge.TrayStatusArgs) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	has, err := s.native.HasTray(ctx)
	if err != nil {
		return err
	}
	if !has {
		return nil
	}
	glyph := GlyphFor(args.Running, args.NeedsYou)
	return s.native.UpdateStatus(ctx, Status{Glyph: glyph, RGBA: Render(glyph), Template: glyph != NeedsYou, Tooltip: Tooltip(args.Running, args.NeedsYou)})
}
func (s *Service) TrayPopoverHide(ctx context.Context) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	visible, err := s.native.PanelVisible(ctx)
	if err != nil {
		return err
	}
	if !visible {
		return nil
	}
	return s.native.HidePanel(ctx)
}
func (s *Service) Show(ctx context.Context, icon *Rect) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	if err := s.native.EnsurePanel(ctx); err != nil {
		return err
	}
	if s.actions.HideBar == nil {
		return bridge.ErrUnavailable
	}
	if icon == nil {
		var err error
		icon, err = s.native.IconRect(ctx)
		if err != nil {
			return err
		}
	}
	var position *Point
	if icon != nil {
		monitors, err := s.native.Monitors(ctx)
		if err != nil {
			return err
		}
		if x, y, ok := Position(*icon, true, monitors); ok {
			position = &Point{x, y}
		}
	}
	if err := s.actions.HideBar(ctx); err != nil {
		return err
	}
	if err := s.ready(ctx); err != nil {
		return err
	}
	if err := s.native.ShowPanel(ctx, position); err != nil {
		return err
	}
	return s.native.EmitShown(ctx)
}
func (s *Service) milliseconds() uint64 {
	value := s.now().UnixMilli()
	if value < 0 {
		return 0
	}
	return uint64(value)
}
func (s *Service) Toggle(ctx context.Context, icon *Rect) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	visible, err := s.native.PanelVisible(ctx)
	if err != nil {
		return err
	}
	if visible {
		return s.TrayPopoverHide(ctx)
	}
	now, last := s.milliseconds(), s.lastBlur.Load()
	elapsed := uint64(0)
	if now >= last {
		elapsed = now - last
	}
	if elapsed < 300 {
		return nil
	}
	return s.Show(ctx, icon)
}
func (s *Service) OnBlur(ctx context.Context) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	visible, err := s.native.PanelVisible(ctx)
	if err != nil {
		return err
	}
	if !visible {
		return nil
	}
	s.lastBlur.Store(s.milliseconds())
	s.native.NextTurn(func() {
		if err := s.TrayPopoverHide(context.Background()); err != nil && !s.closed.Load() && s.actions.Error != nil {
			s.actions.Error(err)
		}
	})
	return nil
}
func (s *Service) Menu(ctx context.Context, id string) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	var action func(context.Context) error
	switch id {
	case MenuOpen:
		action = s.actions.Open
	case MenuAsk:
		action = s.actions.Ask
	case MenuSettings:
		action = s.actions.Settings
	case MenuRestart:
		action = s.actions.Restart
	case MenuQuit:
		action = s.actions.Quit
	default:
		return errors.New("unknown tray menu action")
	}
	if action == nil {
		return bridge.ErrUnavailable
	}
	if id == MenuAsk {
		if err := s.TrayPopoverHide(ctx); err != nil {
			return err
		}
	}
	return action(ctx)
}

// Close revokes queued service callbacks. The native owner separately removes
// its status item, event observers and panel after this method returns.
func (s *Service) Close() { s.closed.Store(true) }
