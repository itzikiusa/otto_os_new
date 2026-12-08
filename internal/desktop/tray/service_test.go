package tray

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
)

type recordingNative struct {
	has, visible bool
	calls        []string
	status       Status
	icon         *Rect
	position     *Point
	queued       func()
	updateErr    error
}

func (n *recordingNative) HasTray(context.Context) (bool, error) { return n.has, nil }
func (n *recordingNative) UpdateStatus(_ context.Context, s Status) error {
	n.calls = append(n.calls, "status")
	n.status = s
	return n.updateErr
}
func (n *recordingNative) EnsurePanel(context.Context) error {
	n.calls = append(n.calls, "ensure")
	return nil
}
func (n *recordingNative) PanelVisible(context.Context) (bool, error) { return n.visible, nil }
func (n *recordingNative) IconRect(context.Context) (*Rect, error)    { return n.icon, nil }
func (n *recordingNative) Monitors(context.Context) ([]Monitor, error) {
	return []Monitor{{Rect: Rect{0, 0, 1512, 982}, Scale: 1}}, nil
}
func (n *recordingNative) ShowPanel(_ context.Context, p *Point) error {
	n.calls = append(n.calls, "show")
	n.visible = true
	n.position = p
	return nil
}
func (n *recordingNative) HidePanel(context.Context) error {
	n.calls = append(n.calls, "hide")
	n.visible = false
	return nil
}
func (n *recordingNative) EmitShown(context.Context) error {
	n.calls = append(n.calls, "shown-event")
	return nil
}
func (n *recordingNative) NextTurn(fn func()) { n.calls = append(n.calls, "next-turn"); n.queued = fn }

func TestSourceStatusCommandsUseActualStatusItemAndPreserveFailure(t *testing.T) {
	n := &recordingNative{}
	s := New(n, Actions{}, nil)
	ctx := context.Background()
	info, err := s.TrayInfo(ctx)
	if err != nil || info.HasTray {
		t.Fatalf("intent must not claim tray: %+v %v", info, err)
	}
	if err := s.TraySetStatus(ctx, bridge.TrayStatusArgs{Running: 2, NeedsYou: 1}); err != nil || len(n.calls) != 0 {
		t.Fatal("absent native tray must not update")
	}
	n.has = true
	if err := s.TraySetStatus(ctx, bridge.TrayStatusArgs{Running: 2, NeedsYou: 1}); err != nil {
		t.Fatal(err)
	}
	if n.status.Glyph != NeedsYou || n.status.Template || n.status.Tooltip != "Otto — 1 needs you · 2 running" || len(n.status.RGBA) != 5184 {
		t.Fatalf("status %+v", n.status)
	}
	failure := errors.New("native image update failed")
	n.updateErr = failure
	if !errors.Is(s.TraySetStatus(ctx, bridge.TrayStatusArgs{}), failure) {
		t.Fatal("native failure hidden")
	}
}

func TestSourcePopoverShowOrderingTargetEventAndBlurGuard(t *testing.T) {
	now := time.UnixMilli(10000)
	n := &recordingNative{has: true, icon: &Rect{700, 0, 24, 24}}
	s := New(n, Actions{HideBar: func(context.Context) error { n.calls = append(n.calls, "hide-bar"); return nil }}, func() time.Time { return now })
	ctx := context.Background()
	if err := s.Toggle(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(n.calls, []string{"ensure", "hide-bar", "show", "shown-event"}) || n.position == nil || *n.position != (Point{532, 30}) {
		t.Fatalf("show effects %v position%v", n.calls, n.position)
	}
	n.calls = nil
	if err := s.OnBlur(ctx); err != nil {
		t.Fatal(err)
	}
	if !n.visible || n.queued == nil || !reflect.DeepEqual(n.calls, []string{"next-turn"}) {
		t.Fatal("blur must defer native hide outside event callback")
	}
	n.queued()
	if n.visible {
		t.Fatal("next-turn hide did not run")
	}
	n.calls = nil
	now = now.Add(299 * time.Millisecond)
	if err := s.Toggle(ctx, nil); err != nil || len(n.calls) != 0 {
		t.Fatal("same click reopened panel")
	}
	now = now.Add(time.Millisecond)
	if err := s.Toggle(ctx, nil); err != nil || !n.visible {
		t.Fatal("300ms exact boundary must show")
	}
	n.calls = nil
	if err := s.Toggle(ctx, nil); err != nil || n.visible || !reflect.DeepEqual(n.calls, []string{"hide"}) {
		t.Fatal("visible toggle must hide")
	}
}

func TestTrayDependenciesAreExplicitAndCanceledCallsHaveNoEffects(t *testing.T) {
	n := &recordingNative{has: true}
	s := New(n, Actions{}, nil)
	if !errors.Is(s.Menu(context.Background(), MenuAsk), bridge.ErrUnavailable) {
		t.Fatal("no fake assistant bar success")
	}
	if !errors.Is(s.Menu(context.Background(), MenuRestart), bridge.ErrUnavailable) {
		t.Fatal("no fake supervisor restart")
	}
	if !errors.Is(s.Show(context.Background(), nil), bridge.ErrUnavailable) || len(n.calls) != 1 {
		t.Fatalf("bar-hide dependency must be explicit: %v", n.calls)
	}
	n.calls = nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(s.TraySetStatus(ctx, bridge.TrayStatusArgs{}), context.Canceled) || len(n.calls) != 0 {
		t.Fatal("canceled status changed native state")
	}
}
