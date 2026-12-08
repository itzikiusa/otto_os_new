package popouts

import (
	"fmt"
	"os"
	"otto/internal/desktop/windows"
	"path/filepath"
	"testing"
)

func TestSourcePopoutStoreDefaultsAndSerdeRepresentations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "popouts.json")
	if got := loadStore(path); len(got.Frames) != 0 || len(got.Order) != 0 {
		t.Fatal(got)
	}
	for _, raw := range []string{`{}`, `[]`, `[{"home":["",1,2,100,80]},["home"]]`, `{"frames":{"home":{"label":"","x":1,"y":2,"w":100,"h":80,"future":"\ud800"}},"order":["home"]}`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		got := loadStore(path)
		if raw == `{}` || raw == `[]` {
			if len(got.Frames) != 0 || len(got.Order) != 0 {
				t.Fatalf("default store: %+v", got)
			}
			continue
		}
		if len(got.Frames) != 1 || got.Frames["home"].W != 100 || got.Frames["home"].Fullscreen || len(got.Order) != 1 {
			t.Fatalf("source store rejected %s: %+v", raw, got)
		}
	}
	for _, raw := range []string{
		`{"frames":{},"frames":{"home":["",1,2,100,80]}}`,
		`{"frames":{"home":null,"home":["",1,2,100,80]}}`,
		`{"frames":{"home":{"label":"","x":1,"x":2,"y":2,"w":100,"h":80}}}`,
		`{"frames":{"home":["\ud800",1,2,100,80]}}`,
		`{"frames":{"\ud800":["",1,2,100,80]}}`,
		`{"frames":null}`, `{"order":null}`, `{"order":["\ud800"]}`, `{"frames":{},"order":[],"order":[]}`, `[{},[],42]`,
	} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		got := loadStore(path)
		if len(got.Frames) != 0 || len(got.Order) != 0 {
			t.Fatalf("malformed source store accepted %s: %+v", raw, got)
		}
	}
}
func TestRememberUsesSourceRecencyCapAndSiblingRename(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desktop", "popouts.json")
	for n := 0; n < 201; n++ {
		route := fmt.Sprintf("home/%d", n)
		if err := remember(path, route, windows.Frame{Label: "popout-1", X: int32(n), W: 1100, H: 760}); err != nil {
			t.Fatal(err)
		}
	}
	got := loadStore(path)
	if len(got.Frames) != 200 || len(got.Order) != 200 || got.Order[0] != "home/1" {
		t.Fatalf("recency cap %+v", got.Order)
	}
	if _, ok := got.Frames["home/0"]; ok {
		t.Fatal("oldest frame retained")
	}
	if err := remember(path, "home/1", windows.Frame{Label: "popout-9", X: 999, W: 800, H: 600}); err != nil {
		t.Fatal(err)
	}
	got = loadStore(path)
	if len(got.Order) != 200 || got.Order[199] != "home/1" || got.Frames["home/1"].X != 999 {
		t.Fatal("reopened route recency/frame missing")
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("successful sibling rename left temporary file")
	}
}
