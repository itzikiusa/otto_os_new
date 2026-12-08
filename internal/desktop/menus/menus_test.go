package menus

import (
	"context"
	"errors"
	"github.com/wailsapp/wails/v3/pkg/application"
	"reflect"
	"testing"
	"unsafe"
)

func TestSourceAppAndFileMenusExact(t *testing.T) {
	got := Catalog()
	want := []Menu{{Title: "Otto", Items: []Item{{ID: "about", Label: "About Otto", Role: "about"}, {Separator: true}, {ID: "settings", Label: "Settings…", Accelerator: "Cmd+,"}, {Separator: true}, {ID: "hide", Label: "Hide Otto", Role: "hide", Accelerator: "Cmd+H"}, {ID: "quit", Label: "Quit Otto", Accelerator: "Cmd+Q"}}}, {Title: "File", Items: []Item{{ID: "new-window", Label: "New Window", Accelerator: "Cmd+Shift+N"}, {Separator: true}, {ID: "new-session", Label: "New Session", Accelerator: "Cmd+T"}, {ID: "new-workspace", Label: "New Workspace…"}, {Separator: true}, {ID: "snip", Label: "Take Snip"}, {Separator: true}, {ID: "close-tab", Label: "Close Tab", Accelerator: "Cmd+W"}, {ID: "close-window", Label: "Close Window", Accelerator: "Cmd+Shift+W"}}}}
	if len(got) != 7 || !reflect.DeepEqual(got[:2], want) {
		t.Fatalf("source menu drift: %#v", got)
	}
	got[0].Items[0].Label = "modified"
	if Catalog()[0].Items[0].Label != "About Otto" {
		t.Fatal("caller mutated global menu")
	}
}

type testHost struct {
	calls []string
	err   error
}

func (h *testHost) NewWindow(context.Context) error {
	h.calls = append(h.calls, "create-actual-window")
	return h.err
}
func (h *testHost) CloseFocused(context.Context) error {
	h.calls = append(h.calls, "close-focused-app-window")
	return h.err
}
func (h *testHost) Quit(context.Context) error {
	h.calls = append(h.calls, "mark-snapshot-quit")
	return h.err
}
func (h *testHost) EmitFocused(_ context.Context, id string) error {
	h.calls = append(h.calls, "focused-event:"+id)
	return h.err
}
func (h *testHost) Role(_ context.Context, role string) error {
	h.calls = append(h.calls, "native-role:"+role)
	return h.err
}
func TestNativeLifecycleIDsNeverBroadcastToSPA(t *testing.T) {
	host := &testHost{}
	router := New(host)
	for _, id := range []string{"new-window", "close-window", "quit", "close-tab", "settings", "snip", "about", "hide"} {
		if err := router.Dispatch(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"create-actual-window", "close-focused-app-window", "mark-snapshot-quit", "focused-event:close-tab", "focused-event:settings", "focused-event:snip", "native-role:about", "native-role:hide"}
	if !reflect.DeepEqual(host.calls, want) {
		t.Fatalf("wrong routing %v", host.calls)
	}
	sentinel := errors.New("native creation refused")
	host.err = sentinel
	if err := router.Dispatch(context.Background(), "new-window"); !errors.Is(err, sentinel) {
		t.Fatal("fake NewWindow success", err)
	}
}
func TestCanceledOrUnsupportedMenuHasNoEffect(t *testing.T) {
	host := &testHost{}
	router := New(host)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := router.Dispatch(ctx, "new-window"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := router.Dispatch(context.Background(), "unregistered-menu"); err == nil {
		t.Fatal("unknown menu silently accepted")
	}
	if len(host.calls) != 0 {
		t.Fatal(host.calls)
	}
	if err := New(nil).Dispatch(context.Background(), "new-window"); err == nil {
		t.Fatal("absent native host fake success")
	}
}

// v3 intentionally keeps role/callback private. These test-only observations
// inspect the actual registered tree and callback, without another production
// dispatcher or a framework API added solely to make old tests compile.
func registeredCallback(t *testing.T, item *application.MenuItem) func(*application.Context) {
	t.Helper()
	field := reflect.ValueOf(item).Elem().FieldByName("callback")
	if !field.IsValid() || field.Kind() != reflect.Func || field.IsNil() {
		t.Fatal("actual registered callback missing")
	}
	return reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Interface().(func(*application.Context))
}

func TestStableWailsMenuBuildPreservesSourceIDsAndCustomQuit(t *testing.T) {
	var got []string
	built, err := Build(func(id string) { got = append(got, id) })
	if err != nil {
		t.Fatal(err)
	}
	if built.ItemAt(6) == nil || built.ItemAt(7) != nil || built.ItemAt(0).Label() != "Otto" || built.ItemAt(1).Label() != "File" {
		t.Fatalf("wrong actual Wails menu tree %#v", built)
	}
	quit := built.ItemAt(0).GetSubmenu().ItemAt(5)
	create := built.ItemAt(1).GetSubmenu().ItemAt(0)
	closeTab := built.ItemAt(1).GetSubmenu().ItemAt(7)
	if reflect.ValueOf(quit).Elem().FieldByName("role").Uint() != 0 || quit.GetAccelerator() == "" || create.GetAccelerator() == "" || closeTab.GetAccelerator() == "" {
		t.Fatal("native role stole custom quit or missing source accelerator")
	}
	// v3 parses accelerator modifiers into a map before producing its slice.
	// Inspect the exact set (including duplicate/extra refusal), not map order.
	for _, check := range []struct {
		name string
		item *application.MenuItem
		want map[int64]int
	}{
		{"quit", quit, map[int64]int{int64(application.CmdOrCtrlKey): 1}},
		{"new-window", create, map[int64]int{int64(application.CmdOrCtrlKey): 1, int64(application.ShiftKey): 1}},
	} {
		modifiers := reflect.ValueOf(check.item).Elem().FieldByName("accelerator").Elem().FieldByName("Modifiers")
		got := make(map[int64]int)
		for index := 0; index < modifiers.Len(); index++ {
			got[modifiers.Index(index).Int()]++
		}
		if !reflect.DeepEqual(got, check.want) {
			t.Fatalf("%s source modifiers changed: got %v want %v", check.name, got, check.want)
		}
	}
	registeredCallback(t, quit)(nil)
	registeredCallback(t, create)(nil)
	registeredCallback(t, closeTab)(nil)
	if !reflect.DeepEqual(got, []string{"quit", "new-window", "close-tab"}) {
		t.Fatalf("callbacks changed source IDs: %v", got)
	}
	if _, err := Build(nil); err == nil {
		t.Fatal("native menu accepted absent host dispatcher")
	}
}
