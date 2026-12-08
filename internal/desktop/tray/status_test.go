package tray

import "testing"

func TestSourceGlyphShapeAndColors(t *testing.T) {
	alpha := func(buf []byte, x, y int) byte { return buf[(y*36+x)*4+3] }
	for _, glyph := range []Glyph{Idle, Running, NeedsYou} {
		buf := Render(glyph)
		if len(buf) != 36*36*4 {
			t.Fatalf("glyph %v byte count %d", glyph, len(buf))
		}
		if alpha(buf, 16, 19) != 255 || alpha(buf, 1, 34) != 0 {
			t.Fatalf("glyph %v star shape changed", glyph)
		}
		wantDot := byte(255)
		if glyph == Idle {
			wantDot = 0
		}
		if alpha(buf, 30, 6) != wantDot {
			t.Fatalf("glyph %v dot changed", glyph)
		}
		i := (19*36 + 16) * 4
		want := [3]byte{}
		if glyph == NeedsYou {
			want = [3]byte{0xf5, 0xa6, 0x23}
		}
		if [3]byte(buf[i:i+3]) != want {
			t.Fatalf("glyph %v color changed", glyph)
		}
	}
}

func TestSourceGlyphPrecedenceAndExactTooltips(t *testing.T) {
	for _, tc := range []struct {
		running, needs uint32
		glyph          Glyph
		tooltip        string
	}{
		{0, 0, Idle, "Otto"}, {3, 0, Running, "Otto — 3 running"},
		{0, 1, NeedsYou, "Otto — 1 needs you"}, {0, 2, NeedsYou, "Otto — 2 need you"},
		{2, 1, NeedsYou, "Otto — 1 needs you · 2 running"}, {2, 3, NeedsYou, "Otto — 3 need you · 2 running"},
	} {
		if got := GlyphFor(tc.running, tc.needs); got != tc.glyph {
			t.Errorf("counts %d/%d glyph %v", tc.running, tc.needs, got)
		}
		if got := Tooltip(tc.running, tc.needs); got != tc.tooltip {
			t.Errorf("counts %d/%d tooltip %q", tc.running, tc.needs, got)
		}
	}
}
