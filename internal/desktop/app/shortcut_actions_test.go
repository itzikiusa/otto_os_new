package app

import (
	"context"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/windows"
	"reflect"
	"testing"
)

type shortcutBarRecorder struct{ events *[]string }

func (b shortcutBarRecorder) BarToggle(context.Context) error {
	*b.events = append(*b.events, "bar-toggle")
	return nil
}
func (b shortcutBarRecorder) Voice(_ context.Context, pressed bool) error {
	if pressed {
		*b.events = append(*b.events, "voice-pressed")
	} else {
		*b.events = append(*b.events, "voice-released")
	}
	return nil
}

type shortcutSnipRecorder struct{ events *[]string }

func (s shortcutSnipRecorder) EmitSnip(context.Context) error {
	*s.events = append(*s.events, "snip")
	return nil
}
func TestShortcutCallbacksDelegateActualFeatureInterfaces(t *testing.T) {
	var events []string
	actions := nativeShortcutActions(shortcutBarRecorder{&events}, shortcutSnipRecorder{&events}, nil)
	ctx := context.Background()
	if err := actions.Snip(ctx); err != nil {
		t.Fatal(err)
	}
	if err := actions.Assistant(ctx); err != nil {
		t.Fatal(err)
	}
	if err := actions.Voice(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := actions.Voice(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []string{"snip", "bar-toggle", "voice-pressed", "voice-released"}) {
		t.Fatal(events)
	}
	missing := nativeShortcutActions(nil, nil, nil)
	if !errors.Is(missing.Assistant(ctx), bridge.ErrUnavailable) || !errors.Is(missing.Voice(ctx, true), bridge.ErrUnavailable) || !errors.Is(missing.Snip(ctx), bridge.ErrUnavailable) {
		t.Fatal("missing feature reported success")
	}
}
func TestSnipTargetPreservesGlobalUnfocusedFallbackAndRoleExclusions(t *testing.T) {
	cases := []struct {
		name, pane, want string
		live             []windows.Window
	}{
		{name: "focused-popout", want: "popout-2", live: []windows.Window{{Frame: windows.Frame{Label: "main"}}, {Frame: windows.Frame{Label: "popout-2"}, Focused: true}}},
		{name: "focused-companion", pane: "otto-pane-window-main", want: "otto-pane-window-main", live: []windows.Window{{Frame: windows.Frame{Label: "main"}}}},
		{name: "focused-child", pane: "otto-pane-main", want: "otto-pane-main", live: []windows.Window{{Frame: windows.Frame{Label: "main"}, Focused: true}}},
		{name: "unrelated-app-frontmost", want: "main", live: []windows.Window{{Frame: windows.Frame{Label: "w2"}}, {Frame: windows.Frame{Label: "main"}}}},
		{name: "tray-foreground-falls-back", want: "main", live: []windows.Window{{Frame: windows.Frame{Label: "otto-tray"}, Focused: true}, {Frame: windows.Frame{Label: "main"}}}},
		{name: "no-main-real-app-fallback", want: "w7", live: []windows.Window{{Frame: windows.Frame{Label: "room-1"}}, {Frame: windows.Frame{Label: "w7"}}}},
		{name: "no-eligible-host", want: "", live: []windows.Window{{Frame: windows.Frame{Label: "otto-tray"}}, {Frame: windows.Frame{Label: "host-room-1"}}, {Frame: windows.Frame{Label: "room-1"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := snipTarget(tc.live, tc.pane); got != tc.want {
				t.Fatal(got, tc.want)
			}
		})
	}
}
