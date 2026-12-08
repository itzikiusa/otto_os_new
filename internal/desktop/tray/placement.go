package tray

import "math"

const PopoverWidth, PopoverHeight = 360.0, 520.0

type Rect struct{ X, Y, W, H float64 }
type Monitor struct {
	Rect  Rect
	Scale float64
}

// PopoverOrigin uses the source's top-left logical coordinate convention.
func PopoverOrigin(icon, screen Rect) (float64, float64) {
	x := math.Max(math.Min(icon.X+icon.W/2-PopoverWidth/2, screen.X+screen.W-PopoverWidth-8), screen.X+8)
	y := math.Max(math.Min(icon.Y+icon.H+6, screen.Y+screen.H-PopoverHeight-8), screen.Y)
	return x, y
}
func contains(rect Rect, x, y float64) bool {
	return x >= rect.X && x < rect.X+rect.W && y >= rect.Y && y < rect.Y+rect.H
}
func logical(m Monitor) Rect {
	return Rect{m.Rect.X / m.Scale, m.Rect.Y / m.Scale, m.Rect.W / m.Scale, m.Rect.H / m.Scale}
}

// Position preserves source tray.rs monitor selection. Physical icons use the
// holding monitor's scale, falling back to the first monitor, never the primary
// screen's scale unconditionally. No physical monitor means no native move.
func Position(icon Rect, isLogical bool, monitors []Monitor) (x, y float64, ok bool) {
	if isLogical {
		screen := Rect{icon.X - PopoverWidth, icon.Y, PopoverWidth * 3, PopoverHeight * 2}
		for _, m := range monitors {
			candidate := logical(m)
			if contains(candidate, icon.X, icon.Y) {
				screen = candidate
				break
			}
		}
		x, y = PopoverOrigin(icon, screen)
		return x, y, true
	}
	if len(monitors) == 0 {
		return 0, 0, false
	}
	selected := monitors[0]
	for _, m := range monitors {
		if contains(m.Rect, icon.X, icon.Y) {
			selected = m
			break
		}
	}
	scale := selected.Scale
	x, y = PopoverOrigin(Rect{icon.X / scale, icon.Y / scale, icon.W / scale, icon.H / scale}, logical(selected))
	return x, y, true
}
