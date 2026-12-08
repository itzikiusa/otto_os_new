package bar

import (
	"context"
	"errors"
	"math"
	"otto/internal/desktop/bridge"
	"reflect"
	"testing"
)

func ptr(v float64) *float64 { return &v }
func TestSourceFitKeepsBottomAndClampsWorkArea(t *testing.T) {
	a := Anchor{CenterX: 756, Bottom: 848, Top: 0, Left: 0, Right: 1512}
	for _, tt := range []struct {
		w, h float64
		want Frame
	}{{680, 56, Frame{X: 416, Y: 792, Width: 680, Height: 56}}, {5000, 5000, Frame{X: 396, Y: 288, Width: 720, Height: 560}}, {10, 1, Frame{X: 576, Y: 808, Width: 360, Height: 40}}} {
		got := Fit(a, tt.w, tt.h)
		if got != tt.want {
			t.Fatalf("fit(%v,%v)=%+v want %+v", tt.w, tt.h, got, tt.want)
		}
	}
	short := Fit(Anchor{CenterX: 400, Bottom: 304, Top: 0, Left: 0, Right: 800}, 680, 560)
	if short.Y != 24 || short.Y+short.Height != 304 {
		t.Fatalf("short %+v", short)
	}
	narrow := Fit(Anchor{CenterX: 200, Bottom: 600, Right: 400}, 680, 56)
	if narrow.X < 0 || narrow.X+narrow.Width > 400 {
		t.Fatalf("narrow %+v", narrow)
	}
}

type recordingNative struct {
	calls           []string
	anchor          *Anchor
	visible, exists bool
	frame           Frame
	radius          float64
	fail            error
}

func (n *recordingNative) EnsurePanel(context.Context) error {
	n.calls = append(n.calls, "ensure")
	n.exists = true
	return n.fail
}
func (n *recordingNative) Exists(context.Context) (bool, error)  { return n.exists, n.fail }
func (n *recordingNative) Visible(context.Context) (bool, error) { return n.visible, n.fail }
func (n *recordingNative) CursorAnchor(context.Context) (*Anchor, error) {
	n.calls = append(n.calls, "anchor")
	return n.anchor, n.fail
}
func (n *recordingNative) Place(_ context.Context, f Frame) error {
	n.calls = append(n.calls, "place")
	n.frame = f
	return n.fail
}
func (n *recordingNative) Glass(_ context.Context, r float64) error {
	n.calls = append(n.calls, "glass")
	n.radius = r
	return n.fail
}
func (n *recordingNative) ShowPanel(context.Context) error {
	n.calls = append(n.calls, "show")
	n.visible = true
	return n.fail
}
func (n *recordingNative) HidePanel(context.Context) error {
	n.calls = append(n.calls, "hide")
	n.visible = false
	return n.fail
}

type recordingEvents struct {
	calls *[]string
	sizes [][2]float64
	voice []bool
}

func (e *recordingEvents) BarShown(_ context.Context, w, h float64) error {
	*e.calls = append(*e.calls, "shown")
	e.sizes = append(e.sizes, [2]float64{w, h})
	return nil
}
func (e *recordingEvents) BarHidden(context.Context) error {
	*e.calls = append(*e.calls, "hidden")
	return nil
}
func (e *recordingEvents) AssistantVoice(_ context.Context, p bool) error {
	*e.calls = append(*e.calls, "voice")
	e.voice = append(e.voice, p)
	return nil
}
func setup(n *recordingNative) (*Service, *recordingEvents) {
	e := &recordingEvents{calls: &n.calls}
	return New(n, e, func(context.Context) error { n.calls = append(n.calls, "hide-tray"); return nil }), e
}
func TestSourceShowResizeHideAndVoice(t *testing.T) {
	ctx := context.Background()
	n := &recordingNative{anchor: &Anchor{CenterX: 400, Bottom: 304, Right: 800}}
	s, e := setup(n)
	if err := s.BarShow(ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(n.calls, []string{"ensure", "anchor", "place", "show", "shown", "hide-tray"}) {
		t.Fatal(n.calls)
	}
	if e.sizes[0] != [2]float64{680, 56} {
		t.Fatal(e.sizes)
	}
	got, err := s.BarResize(ctx, bridge.BarResizeArgs{Height: 5000, Width: ptr(5000)})
	if err != nil || got.Width != 720 || got.Height != 280 || got.Radius != 18 || n.frame.Y != 24 {
		t.Fatalf("resize %+v %v frame%+v", got, err, n.frame)
	}
	// Source threshold skips reapplying glass for <=0.5 difference.
	n.calls = nil
	_, err = s.BarResize(ctx, bridge.BarResizeArgs{Height: 280, Radius: ptr(18.5)})
	if err != nil || !reflect.DeepEqual(n.calls, []string{"place"}) {
		t.Fatal(n.calls, err)
	}
	if err = s.BarHide(ctx); err != nil {
		t.Fatal(err)
	}
	before := len(n.calls)
	if err = s.BarHide(ctx); err != nil || len(n.calls) != before {
		t.Fatal("hidden bar emitted twice", n.calls, err)
	}
	n.calls = nil
	if err = s.Voice(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = s.Voice(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(e.voice, []bool{true, false}) {
		t.Fatal(e.voice)
	}
	if e.sizes[1] != [2]float64{720, 280} {
		t.Fatal("show lost stored clamped size", e.sizes)
	}
}
func TestResizeSourceErrorsRadiusFallbackAndClosedEffects(t *testing.T) {
	ctx := context.Background()
	n := &recordingNative{}
	s, _ := setup(n)
	for _, a := range []bridge.BarResizeArgs{{Height: math.NaN()}, {Height: 1, Width: ptr(math.Inf(1))}} {
		if _, err := s.BarResize(ctx, a); err == nil || err.Error() != "bar size must be finite" {
			t.Fatal(err)
		}
	}
	if _, err := s.BarResize(ctx, bridge.BarResizeArgs{Height: 100}); err == nil || err.Error() != "assistant bar window is not available" {
		t.Fatal(err)
	}
	n.exists = true
	if _, err := s.BarResize(ctx, bridge.BarResizeArgs{Height: 100}); err == nil || err.Error() != "no screen to place the bar on" {
		t.Fatal(err)
	}
	n.anchor = &Anchor{CenterX: 500, Bottom: 900, Right: 1000}
	got, err := s.BarResize(ctx, bridge.BarResizeArgs{Height: 56, Radius: ptr(math.NaN())})
	if err != nil || got.Radius != 28 {
		t.Fatal(got, err)
	}
	got, err = s.BarResize(ctx, bridge.BarResizeArgs{Height: 100, Radius: ptr(1000)})
	if err != nil || got.Radius != 50 {
		t.Fatal(got, err)
	}
	s.Close()
	n.calls = nil
	if err = s.BarToggle(ctx); !errors.Is(err, bridge.ErrUnavailable) || len(n.calls) != 0 {
		t.Fatal(err, n.calls)
	}
}
func TestCancelledShowHasNoNativeEffect(t *testing.T) {
	n := &recordingNative{}
	s, _ := setup(n)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(s.BarShow(ctx), context.Canceled) || len(n.calls) != 0 {
		t.Fatal(n.calls)
	}
}

func TestShowWithoutCurrentScreenKeepsStoredAnchorButDoesNotMove(t *testing.T) {
	n := &recordingNative{anchor: &Anchor{CenterX: 400, Bottom: 304, Right: 800}}
	s, _ := setup(n)
	ctx := context.Background()
	if err := s.BarShow(ctx); err != nil {
		t.Fatal(err)
	}
	n.anchor = nil
	n.calls = nil
	if err := s.BarShow(ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(n.calls, []string{"ensure", "anchor", "show", "shown", "hide-tray"}) {
		t.Fatal(n.calls)
	}
	// Resize uses the prior anchor even while no current monitor is available.
	got, err := s.BarResize(ctx, bridge.BarResizeArgs{Height: 400})
	if err != nil || got.Height != 280 || n.frame.Y != 24 {
		t.Fatal(got, err, n.frame)
	}
}
