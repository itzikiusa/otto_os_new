// Package tray owns the native status item and its popover. This rasterizer
// ports frozen tray.rs without a UI asset or platform-dependent tint baked in.
package tray

import (
	"fmt"
	"math"
)

type Glyph uint8

const (
	Idle Glyph = iota
	Running
	NeedsYou
	IconPixels = 36
)

func GlyphFor(running, needsYou uint32) Glyph {
	if needsYou > 0 {
		return NeedsYou
	}
	if running > 0 {
		return Running
	}
	return Idle
}

func Tooltip(running, needsYou uint32) string {
	if running == 0 && needsYou == 0 {
		return "Otto"
	}
	if needsYou == 0 {
		return fmt.Sprintf("Otto — %d running", running)
	}
	suffix := ""
	if needsYou == 1 {
		suffix = "s"
	}
	value := fmt.Sprintf("Otto — %d need%s you", needsYou, suffix)
	if running > 0 {
		value += fmt.Sprintf(" · %d running", running)
	}
	return value
}

func coverage(px, py int, inside func(float64, float64) bool) float64 {
	hits := 0
	for sy := 0; sy < 4; sy++ {
		for sx := 0; sx < 4; sx++ {
			if inside(float64(px)+(float64(sx)+0.5)/4, float64(py)+(float64(sy)+0.5)/4) {
				hits++
			}
		}
	}
	return float64(hits) / 16
}

// Render returns unpremultiplied RGBA pixels. Idle/running are templates;
// NeedsYou is drawn amber by the status item without template tinting.
func Render(glyph Glyph) []byte {
	rp := math.Pow(15, 0.6)
	star := func(x, y float64) bool { return math.Pow(math.Abs(x-16), 0.6)+math.Pow(math.Abs(y-19), 0.6) <= rp }
	circle := func(radius float64) func(float64, float64) bool {
		return func(x, y float64) bool {
			dx, dy := x-29.5, y-6.5
			return dx*dx+dy*dy <= radius*radius
		}
	}
	dot, ring := circle(5), circle(6.5)
	rgb := [3]byte{}
	if glyph == NeedsYou {
		rgb = [3]byte{0xf5, 0xa6, 0x23}
	}
	buf := make([]byte, 0, IconPixels*IconPixels*4)
	for y := 0; y < IconPixels; y++ {
		for x := 0; x < IconPixels; x++ {
			a := coverage(x, y, star)
			if glyph != Idle {
				a *= 1 - coverage(x, y, ring)
				a = math.Max(a, coverage(x, y, dot))
			}
			buf = append(buf, rgb[0], rgb[1], rgb[2], byte(math.Round(a*255)))
		}
	}
	return buf
}
