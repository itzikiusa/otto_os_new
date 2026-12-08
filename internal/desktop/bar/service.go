// Package bar owns the source assistant panel's geometry, state and events.
// Business logic stays in the daemon/SPA; this package never holds a bearer.
package bar

import (
	"context"
	"errors"
	"math"
	"otto/internal/desktop/bridge"
	"sync/atomic"
)

const Label = "otto-bar"
const DefaultWidth = 680.0
const PillHeight = 56.0

// Anchor uses logical top-left desktop points, matching source bar.rs.
type Anchor struct{ CenterX, Bottom, Top, Left, Right float64 }
type Frame struct{ X, Y, Width, Height float64 }

func Fit(a Anchor, w, h float64) Frame {
	w = math.Min(math.Max(360, math.Min(720, w)), math.Max(360, a.Right-a.Left-16))
	h = math.Min(math.Max(40, math.Min(560, h)), math.Max(40, a.Bottom-a.Top-24))
	x := math.Min(math.Max(a.CenterX-w/2, a.Left+8), a.Right-8-w)
	return Frame{X: x, Y: a.Bottom - h, Width: w, Height: h}
}

type Native interface {
	EnsurePanel(context.Context) error
	Exists(context.Context) (bool, error)
	Visible(context.Context) (bool, error)
	CursorAnchor(context.Context) (*Anchor, error)
	Place(context.Context, Frame) error
	Glass(context.Context, float64) error
	ShowPanel(context.Context) error
	HidePanel(context.Context) error
}
type Events interface {
	BarShown(context.Context, float64, float64) error
	BarHidden(context.Context) error
	AssistantVoice(context.Context, bool) error
}
type Service struct {
	native                Native
	events                Events
	hideTray              func(context.Context) error
	action                chan struct{}
	closed                atomic.Bool
	anchor                *Anchor
	width, height, radius float64
}

var _ bridge.BarService = (*Service)(nil)

func New(native Native, events Events, hideTray func(context.Context) error) *Service {
	return &Service{native: native, events: events, hideTray: hideTray, action: make(chan struct{}, 1), width: DefaultWidth, height: PillHeight, radius: PillHeight / 2}
}
func (s *Service) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed.Load() || s.native == nil || s.events == nil {
		return bridge.ErrUnavailable
	}
	return nil
}
func (s *Service) acquire(ctx context.Context) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	select {
	case s.action <- struct{}{}:
		if err := s.ready(ctx); err != nil {
			<-s.action
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) release() { <-s.action }
func (s *Service) show(ctx context.Context) error {
	if s.hideTray == nil {
		return bridge.ErrUnavailable
	}
	if err := s.native.EnsurePanel(ctx); err != nil {
		return err
	}
	a, err := s.native.CursorAnchor(ctx)
	if err != nil {
		return err
	}
	if a != nil {
		s.anchor = a
		if err = s.native.Place(ctx, Fit(*a, s.width, s.height)); err != nil {
			return err
		}
	}
	if err = s.ready(ctx); err != nil {
		return err
	}
	if err = s.native.ShowPanel(ctx); err != nil {
		return err
	}
	// Source sends stored requested size even when Show's new screen fit caps it.
	if err = s.events.BarShown(ctx, s.width, s.height); err != nil {
		return err
	}
	return s.hideTray(ctx)
}
func (s *Service) hide(ctx context.Context) error {
	visible, err := s.native.Visible(ctx)
	if err != nil || !visible {
		return err
	}
	if err = s.native.HidePanel(ctx); err != nil {
		return err
	}
	return s.events.BarHidden(ctx)
}
func (s *Service) BarShow(ctx context.Context) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	return s.show(ctx)
}
func (s *Service) BarHide(ctx context.Context) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	return s.hide(ctx)
}
func (s *Service) BarToggle(ctx context.Context) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	visible, err := s.native.Visible(ctx)
	if err != nil {
		return err
	}
	if visible {
		return s.hide(ctx)
	}
	return s.show(ctx)
}
func (s *Service) Voice(ctx context.Context, pressed bool) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	if pressed {
		visible, err := s.native.Visible(ctx)
		if err != nil {
			return err
		}
		if !visible {
			if err = s.show(ctx); err != nil {
				return err
			}
		}
	}
	return s.events.AssistantVoice(ctx, pressed)
}
func finite(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }
func (s *Service) BarResize(ctx context.Context, args bridge.BarResizeArgs) (bridge.BarFrame, error) {
	if err := s.acquire(ctx); err != nil {
		return bridge.BarFrame{}, err
	}
	defer s.release()
	if !finite(args.Height) || (args.Width != nil && !finite(*args.Width)) {
		return bridge.BarFrame{}, errors.New("bar size must be finite")
	}
	exists, err := s.native.Exists(ctx)
	if err != nil {
		return bridge.BarFrame{}, err
	}
	if !exists {
		return bridge.BarFrame{}, errors.New("assistant bar window is not available")
	}
	a := s.anchor
	if a == nil {
		a, err = s.native.CursorAnchor(ctx)
		if err != nil {
			return bridge.BarFrame{}, err
		}
	}
	if a == nil {
		return bridge.BarFrame{}, errors.New("no screen to place the bar on")
	}
	w := s.width
	if args.Width != nil {
		w = *args.Width
	}
	frame := Fit(*a, w, args.Height)
	r := 18.0
	if frame.Height <= PillHeight+0.5 {
		r = frame.Height / 2
	}
	if args.Radius != nil && finite(*args.Radius) {
		r = math.Max(0, math.Min(frame.Height/2, *args.Radius))
	}
	previous := s.radius
	s.anchor = a
	s.width = frame.Width
	s.height = frame.Height
	s.radius = r
	if err = s.native.Place(ctx, frame); err != nil {
		return bridge.BarFrame{}, err
	}
	if math.Abs(r-previous) > 0.5 {
		if err = s.native.Glass(ctx, r); err != nil {
			return bridge.BarFrame{}, err
		}
	}
	return bridge.BarFrame{Width: frame.Width, Height: frame.Height, Radius: r}, nil
}

// Close prevents queued callbacks from causing later effects. The native owner
// separately revokes and destroys its panel before factory/bridge shutdown.
func (s *Service) Close() { s.closed.Store(true) }
