package menus

import (
	"context"
	"reflect"
	"testing"
)

func TestSourceSevenNativeMenuGroupsAndAllRemainingItems(t *testing.T) {
	all := Catalog()
	titles := make([]string, len(all))
	for i, m := range all {
		titles[i] = m.Title
	}
	if !reflect.DeepEqual(titles, []string{"Otto", "File", "Edit", "View", "Session", "Window", "Help"}) {
		t.Fatalf("source groups %v", titles)
	}
	want := []Menu{
		{Title: "Edit", Items: []Item{{ID: "undo", Label: "Undo", Role: "undo", Accelerator: "Cmd+Z"}, {ID: "redo", Label: "Redo", Role: "redo", Accelerator: "Cmd+Shift+Z"}, {Separator: true}, {ID: "cut", Label: "Cut", Role: "cut", Accelerator: "Cmd+X"}, {ID: "copy", Label: "Copy", Role: "copy", Accelerator: "Cmd+C"}, {ID: "paste", Label: "Paste", Role: "paste", Accelerator: "Cmd+V"}, {ID: "select-all", Label: "Select All", Accelerator: "Cmd+A"}}},
		{Title: "View", Items: []Item{{ID: "toggle-rail", Label: "Toggle Navigator", Accelerator: "Cmd+1"}, {ID: "toggle-panel", Label: "Toggle Right Panel", Accelerator: "Cmd+J"}, {Separator: true}, {ID: "zoom-in", Label: "Zoom In", Accelerator: "Cmd+="}, {ID: "zoom-out", Label: "Zoom Out", Accelerator: "Cmd+-"}, {ID: "zoom-reset", Label: "Actual Size", Accelerator: "Cmd+0"}, {Separator: true}, {ID: "fullscreen", Label: "Toggle Full Screen", Role: "fullscreen", Accelerator: "Cmd+Ctrl+F"}}},
		{Title: "Session", Items: []Item{{ID: "session-restart", Label: "Restart Session"}, {ID: "session-kill", Label: "End Session…"}}},
		{Title: "Window", Items: []Item{{ID: "minimize", Label: "Minimize", Role: "minimize", Accelerator: "Cmd+M"}, {ID: "maximize", Label: "Zoom", Role: "maximize"}}},
		{Title: "Help", Items: []Item{{ID: "walkthroughs", Label: "Otto Help"}}},
	}
	if !reflect.DeepEqual(all[2:], want) {
		t.Fatalf("remaining source item drift: %#v", all[2:])
	}
	all[2].Items[0].Label = "mutated"
	if Catalog()[2].Items[0].Label != "Undo" {
		t.Fatal("shared catalog state")
	}
}

func TestSourceNativeRolesAndFocusedModelEventsRemainSeparate(t *testing.T) {
	h := &testHost{}
	r := New(h)
	roles := []string{"undo", "redo", "cut", "copy", "paste", "fullscreen", "minimize", "maximize"}
	for _, id := range roles {
		if e := r.Dispatch(context.Background(), id); e != nil {
			t.Fatal(e)
		}
	}
	focused := []string{"select-all", "toggle-rail", "toggle-panel", "zoom-in", "zoom-out", "zoom-reset", "session-restart", "session-kill", "walkthroughs"}
	for _, id := range focused {
		if e := r.Dispatch(context.Background(), id); e != nil {
			t.Fatal(e)
		}
	}
	var want []string
	for _, id := range roles {
		want = append(want, "native-role:"+id)
	}
	for _, id := range focused {
		want = append(want, "focused-event:"+id)
	}
	if !reflect.DeepEqual(h.calls, want) {
		t.Fatalf("source role/event routing %v", h.calls)
	}
}

func TestSourceCompleteStableWailsMenuKeepsModelAwareSelectAll(t *testing.T) {
	var got []string
	b, e := Build(func(id string) { got = append(got, id) })
	if e != nil {
		t.Fatal(e)
	}
	groupCount := 0
	for b.ItemAt(groupCount) != nil {
		groupCount++
	}
	if groupCount != 7 {
		t.Fatalf("Wails sourcegroups %d", groupCount)
	}
	selectAll := b.ItemAt(2).GetSubmenu().ItemAt(6)
	if selectAll == nil {
		t.Fatal("source ordered Select All item missing")
	}
	callback := reflect.ValueOf(selectAll).Elem().FieldByName("callback")
	hasCallback := callback.IsValid() && callback.Kind() == reflect.Func && !callback.IsNil()
	if selectAll.Label() != "Select All" || reflect.ValueOf(selectAll).Elem().FieldByName("role").Uint() != 0 || !hasCallback || selectAll.GetAccelerator() == "" || !selectAll.Enabled() {
		t.Fatal("native DOM SelectAll replaced source model event", selectAll)
	}
	registeredCallback(t, selectAll)(nil)
	if !reflect.DeepEqual(got, []string{"select-all"}) {
		t.Fatal(got)
	}
	for groupIndex := 0; groupIndex < groupCount; groupIndex++ {
		submenu := b.ItemAt(groupIndex).GetSubmenu()
		if submenu == nil {
			t.Fatal("source native group has no submenu", groupIndex)
		}
		for itemIndex := 0; submenu.ItemAt(itemIndex) != nil; itemIndex++ {
			item := submenu.ItemAt(itemIndex)
			if !item.IsSeparator() && !item.Enabled() {
				t.Fatal("source enabled item disabled", item.Label())
			}
		}
	}
}
