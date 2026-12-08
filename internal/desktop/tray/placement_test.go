package tray

import "testing"

func TestSourcePopoverLogicalPlacementAndClamp(t *testing.T) {
	for _, tc := range []struct {
		name         string
		icon, screen Rect
		x, y         float64
	}{
		{"center", Rect{700, 0, 24, 24}, Rect{0, 0, 1512, 982}, 532, 30},
		{"right", Rect{1500, 0, 24, 24}, Rect{0, 0, 1512, 982}, 1144, 30},
		{"second", Rect{1517, 0, 24, 24}, Rect{1512, 0, 1920, 1080}, 1520, 30},
		{"bottom", Rect{700, 960, 24, 24}, Rect{0, 0, 1512, 982}, 532, 454},
		// Source clamps max before min, preserving its narrow-screen behavior.
		{"narrow", Rect{0, 0, 24, 24}, Rect{0, 0, 200, 300}, 8, 0},
	} {
		x, y := PopoverOrigin(tc.icon, tc.screen)
		if x != tc.x || y != tc.y {
			t.Errorf("%s got %v,%v want %v,%v", tc.name, x, y, tc.x, tc.y)
		}
	}
}

func TestSourcePlacementUsesIconScreenScaleNotMainScreen(t *testing.T) {
	monitors := []Monitor{{Rect: Rect{0, 0, 3024, 1964}, Scale: 2}, {Rect: Rect{3024, 0, 1920, 1080}, Scale: 1}}
	x, y, ok := Position(Rect{3030, 0, 24, 24}, false, monitors)
	if !ok || x != 3032 || y != 30 {
		t.Fatalf("wrong icon-monitor scale: %v %v %v", x, y, ok)
	}
	x, y, ok = Position(Rect{1400, 0, 48, 48}, false, monitors)
	if !ok || x != 532 || y != 30 {
		t.Fatalf("retina scale: %v %v %v", x, y, ok)
	}
	if _, _, ok := Position(Rect{}, false, nil); ok {
		t.Fatal("no physical monitor must leave native position unchanged")
	}
	x, y, ok = Position(Rect{100, 50, 24, 24}, true, nil)
	if !ok || x != -68 || y != 80 {
		t.Fatalf("source logical fallback: %v %v %v", x, y, ok)
	}
}
