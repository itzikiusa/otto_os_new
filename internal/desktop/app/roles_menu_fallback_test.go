package app

import (
	"context"
	"errors"
	"testing"

	"otto/internal/desktop/windows"
)

// Pinned main.rs's default on_menu_event branch filters auxiliary focus and
// falls back to windows::primary_window; File Close Window deliberately does
// not share that fallback. No native objects/processes are fabricated here.
func TestSourceCustomMenuFallsBackToActualPrimaryWindow(t *testing.T) {
	for _, tc := range []struct {
		name  string
		live  []windows.Window
		pane  string
		want  string
		calls int
	}{
		{name: "tray-focused-main-exists", live: []windows.Window{{Frame: windows.Frame{Label: "otto-tray"}, Focused: true}, {Frame: windows.Frame{Label: "main"}}}, want: "main"},
		{name: "bar-focused-main-exists", live: []windows.Window{{Frame: windows.Frame{Label: "otto-bar"}, Focused: true}, {Frame: windows.Frame{Label: "main"}}}, want: "main"},
		{name: "guest-focused-main-exists", live: []windows.Window{{Frame: windows.Frame{Label: "room-1"}, Focused: true}, {Frame: windows.Frame{Label: "main"}}}, want: "main"},
		{name: "hosted-room-focused-main-exists", live: []windows.Window{{Frame: windows.Frame{Label: "host-room-1"}, Focused: true}, {Frame: windows.Frame{Label: "main"}}}, want: "main"},
		{name: "no-focused-main-exists", live: []windows.Window{{Frame: windows.Frame{Label: "main"}}}, want: "main", calls: 1},
		{name: "no-main-registry-beats-popout", live: []windows.Window{{Frame: windows.Frame{Label: "popout-1"}}, {Frame: windows.Frame{Label: "w8"}}}, want: "w8", calls: 1},
		{name: "only-popout-remains", live: []windows.Window{{Frame: windows.Frame{Label: "popout-1"}}}, want: "popout-1", calls: 1},
		{name: "only-panel-no-target", live: []windows.Window{{Frame: windows.Frame{Label: "otto-tray"}, Focused: true}}},
		{name: "actual-pane-focus-still-wins", live: []windows.Window{{Frame: windows.Frame{Label: "main"}}}, pane: "otto-pane-window-main", want: "otto-pane-window-main", calls: 1},
		{name: "focused-popout-still-wins-over-main", live: []windows.Window{{Frame: windows.Frame{Label: "main"}}, {Frame: windows.Frame{Label: "popout-1"}, Focused: true}}, want: "popout-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got, err := focusedRoleMenu(context.Background(), tc.live, func(context.Context) (string, error) { calls++; return tc.pane, nil })
			if err != nil || got != tc.want || calls != tc.calls {
				t.Fatalf("got %q/%v pane calls%d; want %q/%d", got, err, calls, tc.want, tc.calls)
			}
		})
	}
}
func TestSourceCustomMenuFallbackWithoutPaneProviderAndCanceledNoEffect(t *testing.T) {
	live := []windows.Window{{Frame: windows.Frame{Label: "popout-1"}}, {Frame: windows.Frame{Label: "w8"}}}
	got, err := focusedRoleMenu(context.Background(), live, nil)
	if err != nil || got != "w8" {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err = focusedRoleMenu(ctx, live, func(context.Context) (string, error) { t.Fatal("canceled menu touched pane provider"); return "", nil })
	if got != "" || !errors.Is(err, context.Canceled) {
		t.Fatal(got, err)
	}
}
