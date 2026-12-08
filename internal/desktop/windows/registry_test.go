package windows

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSourceRegistryRoundTripAndCorruptFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "windows.json")
	want := Registry{NextID: 4, Windows: []Frame{{Label: "main", X: 10, Y: 20, W: 1280, H: 800}, {Label: "w2", X: 40, Y: 60, W: 1000, H: 700, Fullscreen: true}}}
	if got := Load(path); !reflect.DeepEqual(got, Registry{}) {
		t.Fatalf("missing: %#v", got)
	}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	if got := Load(path); !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip %#v", got)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("atomic temp left behind: %v", err)
	}
	if err := os.WriteFile(path, []byte("{bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := Load(path); !reflect.DeepEqual(got, Registry{}) {
		t.Fatalf("corrupt %#v", got)
	}
}
func TestSourceMonitorClampAndFit(t *testing.T) {
	original := Frame{Label: "w2", X: 100, Y: 100, W: 1280, H: 800}
	visible := original
	Clamp(&visible, []Monitor{{W: 2560, H: 1440}})
	if visible != original {
		t.Fatal(visible)
	}
	lost := original
	lost.X = 5000
	Clamp(&lost, []Monitor{{W: 2560, H: 1440}})
	if lost.X != 640 || lost.Y != 320 {
		t.Fatal(lost)
	}
	untouched := original
	Clamp(&untouched, nil)
	Fit(&untouched, nil)
	if untouched != original {
		t.Fatal(untouched)
	}
	oversized := Frame{X: 24, Y: 24, W: 2560, H: 1410}
	Fit(&oversized, []Monitor{{W: 1512, H: 982}})
	if oversized.X != 0 || oversized.Y != 0 || oversized.W != 1512 || oversized.H != 982 {
		t.Fatal(oversized)
	}
	cascade := Frame{X: 1752, Y: 54, W: 2560, H: 1410}
	Fit(&cascade, []Monitor{{X: 1728, Y: 30, W: 2560, H: 1440}})
	if cascade.X != 1728 || cascade.Y != 54 || cascade.W != 2560 || cascade.H != 1410 {
		t.Fatal(cascade)
	}
	overlap := Frame{X: 1600, Y: 400, W: 2560, H: 1410}
	Fit(&overlap, []Monitor{{W: 1512, H: 982}, {X: 1512, W: 2560, H: 1440}})
	if overlap.X != 1512 || overlap.Y != 30 {
		t.Fatal(overlap)
	}
}
func TestSourceWindowRoleClassification(t *testing.T) {
	for _, label := range []string{"main", "w2"} {
		if !IsRegistry(label) || !IsApp(label) || !KeepsAlive(label) {
			t.Fatal(label)
		}
	}
	if !IsApp("popout-1") || IsRegistry("popout-1") || !KeepsAlive("host-room-1") {
		t.Fatal("source ephemeral roles changed")
	}
	for _, label := range []string{"otto-pane-window-main", "otto-pane-main", "room-1", "host-room-1", "otto-browser-1", "otto-bar", "otto-tray"} {
		if IsRegistry(label) || IsApp(label) {
			t.Fatal(label)
		}
	}
	for _, label := range []string{"room-1", "otto-bar", "otto-tray", "otto-pane-main"} {
		if KeepsAlive(label) {
			t.Fatal(label)
		}
	}
}

func TestSourceSerdeRegistryRequiredDefaultsDuplicatesAndSequences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	cases := []struct {
		raw   string
		valid bool
	}{
		{`{"next_id":2,"windows":[{"label":"main","x":0,"y":0,"w":1280,"h":800}]}`, true},
		{`[2,[["main",0,0,1280,800]]]`, true},
		{`{"next_id":2,"next_id":3,"windows":[]}`, false},
		{`{"next_id":2,"windows":[{"label":"main","x":0,"y":0,"w":1280,"h":800,"fullscreen":null}]}`, false},
		{`{"next_id":2,"windows":[{"label":"main","x":0,"y":0,"w":1280,"h":800,"future":"\ud800"}]}`, true},
		{`{"next_id":2,"windows":[{"label":"\ud800","x":0,"y":0,"w":1280,"h":800}]}`, false},
	}
	for _, tc := range cases {
		if err := os.WriteFile(path, []byte(tc.raw), 0600); err != nil {
			t.Fatal(err)
		}
		got := Load(path)
		valid := got.NextID == 2
		if valid != tc.valid || (!tc.valid && !reflect.DeepEqual(got, Registry{})) {
			t.Fatalf("source serde mismatch %s: %#v", tc.raw, got)
		}
	}
}
